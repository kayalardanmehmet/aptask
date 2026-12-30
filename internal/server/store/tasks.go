package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"aptask/internal/protocol"
)

type CreateTaskInput struct {
	ProjectID        string
	ComponentID      string
	Title            string
	Description      string
	Status           protocol.TaskStatus
	Priority         protocol.TaskPriority
	CreatedBy        string
	AssignedWorkerID *string
}

type TaskFilter struct {
	ProjectID        string
	ComponentID      string
	Status           string
	AssignedWorkerID string
}

type UpdateTaskInput struct {
	Title            *string
	Description      *string
	ComponentID      *string
	Status           *protocol.TaskStatus
	Priority         *protocol.TaskPriority
	AssignedWorkerID *string
	ClearAssignee    bool
}

func (s *Store) CreateTask(ctx context.Context, in CreateTaskInput) (protocol.Task, error) {
	if in.Status == "" {
		in.Status = protocol.TaskStatusBacklog
	}
	if in.Priority == "" {
		in.Priority = protocol.PriorityNormal
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.Task{}, err
	}
	defer func() { _ = tx.Rollback() }()

	// Verify component belongs to project.
	var compProjectID string
	err = tx.QueryRowContext(ctx, `SELECT project_id FROM components WHERE id = ?`, in.ComponentID).Scan(&compProjectID)
	if errors.Is(err, sql.ErrNoRows) || compProjectID != in.ProjectID {
		return protocol.Task{}, ErrNotFound
	}
	if err != nil {
		return protocol.Task{}, err
	}

	// Atomically allocate next seq_num for this project.
	var maxSeq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq_num), 0) FROM tasks WHERE project_id = ?`, in.ProjectID).Scan(&maxSeq); err != nil {
		return protocol.Task{}, err
	}

	now := time.Now().UTC()
	task := protocol.Task{
		ID:               NewID("tsk"),
		SeqNum:           maxSeq + 1,
		ProjectID:        in.ProjectID,
		ComponentID:      in.ComponentID,
		Title:            strings.TrimSpace(in.Title),
		Description:      strings.TrimSpace(in.Description),
		Status:           in.Status,
		Priority:         in.Priority,
		CreatedBy:        in.CreatedBy,
		AssignedWorkerID: in.AssignedWorkerID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO tasks (
			id, seq_num, project_id, component_id, title, description,
			status, priority, created_by, assigned_worker_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		task.ID, task.SeqNum, task.ProjectID, task.ComponentID, task.Title, task.Description,
		string(task.Status), string(task.Priority), task.CreatedBy, task.AssignedWorkerID, task.CreatedAt, task.UpdatedAt,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return protocol.Task{}, ErrNotFound
		}
		return protocol.Task{}, err
	}

	if err := tx.Commit(); err != nil {
		return protocol.Task{}, err
	}
	return task, nil
}

func scanTask(row interface{ Scan(...any) error }) (protocol.Task, error) {
	var t protocol.Task
	var status, priority string
	var assignedWorker, claimedWorker sql.NullString
	var startedAt, completedAt sql.NullTime
	err := row.Scan(
		&t.ID, &t.SeqNum, &t.ProjectID, &t.ComponentID, &t.Title, &t.Description,
		&status, &priority, &t.CreatedBy, &assignedWorker, &claimedWorker,
		&t.BranchName, &t.PRURL, &t.AISessionID, &t.RunnerType, &t.ResultSummary, &t.PendingQuestion,
		&t.CreatedAt, &t.UpdatedAt, &startedAt, &completedAt,
	)
	if err != nil {
		return protocol.Task{}, err
	}
	t.Status = protocol.TaskStatus(status)
	t.Priority = protocol.TaskPriority(priority)
	if assignedWorker.Valid {
		v := assignedWorker.String
		t.AssignedWorkerID = &v
	}
	if claimedWorker.Valid {
		v := claimedWorker.String
		t.ClaimedByWorkerID = &v
	}
	t.CreatedAt = t.CreatedAt.UTC()
	t.UpdatedAt = t.UpdatedAt.UTC()
	t.StartedAt = parseNullTime(startedAt)
	t.CompletedAt = parseNullTime(completedAt)
	return t, nil
}

const taskSelectColumns = `
	id, seq_num, project_id, component_id, title, description,
	status, priority, created_by, assigned_worker_id, claimed_by_worker_id,
	branch_name, pr_url, ai_session_id, runner_type, result_summary, pending_question,
	created_at, updated_at, started_at, completed_at
`

func (s *Store) ListTasks(ctx context.Context, filter TaskFilter) ([]protocol.Task, error) {
	var clauses []string
	var args []any

	if filter.ProjectID != "" {
		clauses = append(clauses, "project_id = ?")
		args = append(args, filter.ProjectID)
	}
	if filter.ComponentID != "" {
		clauses = append(clauses, "component_id = ?")
		args = append(args, filter.ComponentID)
	}
	if filter.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, filter.Status)
	}
	if filter.AssignedWorkerID != "" {
		clauses = append(clauses, "assigned_worker_id = ?")
		args = append(args, filter.AssignedWorkerID)
	}

	query := "SELECT " + taskSelectColumns + " FROM tasks"
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY updated_at DESC, seq_num DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tasks := make([]protocol.Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (s *Store) GetTask(ctx context.Context, id string) (protocol.Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Task{}, ErrNotFound
	}
	return t, err
}

func (s *Store) GetTaskDetail(ctx context.Context, id string) (protocol.TaskDetail, error) {
	t, err := s.GetTask(ctx, id)
	if err != nil {
		return protocol.TaskDetail{}, err
	}
	comments, err := s.ListTaskComments(ctx, id)
	if err != nil {
		return protocol.TaskDetail{}, err
	}
	attachments, err := s.ListTaskAttachments(ctx, id)
	if err != nil {
		return protocol.TaskDetail{}, err
	}
	runs, err := s.ListTaskRuns(ctx, id)
	if err != nil {
		return protocol.TaskDetail{}, err
	}
	return protocol.TaskDetail{
		Task:        t,
		Comments:    comments,
		Attachments: attachments,
		Runs:        runs,
	}, nil
}

func (s *Store) UpdateTask(ctx context.Context, id string, in UpdateTaskInput) (protocol.Task, error) {
	t, err := s.GetTask(ctx, id)
	if err != nil {
		return protocol.Task{}, err
	}

	if in.Title != nil {
		t.Title = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		t.Description = strings.TrimSpace(*in.Description)
	}
	if in.ComponentID != nil && *in.ComponentID != t.ComponentID {
		comp, err := s.GetComponent(ctx, *in.ComponentID)
		if err != nil || comp.ProjectID != t.ProjectID {
			return protocol.Task{}, ErrNotFound
		}
		t.ComponentID = comp.ID
	}
	if in.Priority != nil {
		t.Priority = *in.Priority
	}
	if in.ClearAssignee {
		t.AssignedWorkerID = nil
	} else if in.AssignedWorkerID != nil {
		t.AssignedWorkerID = in.AssignedWorkerID
	}

	now := time.Now().UTC()
	if in.Status != nil {
		t.Status = *in.Status
		if t.Status == protocol.TaskStatusDone || t.Status == protocol.TaskStatusCancelled {
			t.CompletedAt = &now
		} else if t.Status == protocol.TaskStatusReady || t.Status == protocol.TaskStatusBacklog {
			t.CompletedAt = nil
			t.PendingQuestion = ""
		}
	}
	t.UpdatedAt = now

	_, err = s.db.ExecContext(ctx, `
		UPDATE tasks SET
			title = ?, description = ?, component_id = ?, status = ?, priority = ?,
			assigned_worker_id = ?, pending_question = ?, updated_at = ?, completed_at = ?
		WHERE id = ?
	`,
		t.Title, t.Description, t.ComponentID, string(t.Status), string(t.Priority),
		t.AssignedWorkerID, t.PendingQuestion, t.UpdatedAt, t.CompletedAt, t.ID,
	)
	if err != nil {
		if isForeignKeyErr(err) {
			return protocol.Task{}, ErrNotFound
		}
		return protocol.Task{}, err
	}
	return t, nil
}

func (s *Store) DeleteTask(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// Comments, Attachments & Runs

func (s *Store) CreateTaskComment(ctx context.Context, taskID string, authorType protocol.CommentAuthorType, authorID *string, body string, triggersResume bool) (protocol.TaskComment, protocol.Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.TaskComment{}, protocol.Task{}, err
	}
	defer func() { _ = tx.Rollback() }()

	task, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE id = ?", taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.TaskComment{}, protocol.Task{}, ErrNotFound
	}
	if err != nil {
		return protocol.TaskComment{}, protocol.Task{}, err
	}

	now := time.Now().UTC()
	comment := protocol.TaskComment{
		ID:             NewID("cmt"),
		TaskID:         taskID,
		AuthorType:     authorType,
		AuthorID:       authorID,
		Body:           strings.TrimSpace(body),
		TriggersResume: triggersResume,
		CreatedAt:      now,
	}

	resumeInt := 0
	if triggersResume {
		resumeInt = 1
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO task_comments (id, task_id, author_type, author_id, body, triggers_resume, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, comment.ID, comment.TaskID, string(comment.AuthorType), comment.AuthorID, comment.Body, resumeInt, comment.CreatedAt)
	if err != nil {
		return protocol.TaskComment{}, protocol.Task{}, err
	}

	if authorID != nil {
		_ = tx.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, *authorID).Scan(&comment.AuthorName)
	}

	// If a user posts a resume/revision reply while task awaits input, review, or recovery, re-queue it atomically.
	if triggersResume && (task.Status == protocol.TaskStatusNeedsInput || task.Status == protocol.TaskStatusInReview || task.Status == protocol.TaskStatusFailed) {
		task.Status = protocol.TaskStatusReady
		task.PendingQuestion = ""
		task.UpdatedAt = now
		_, err = tx.ExecContext(ctx, `
			UPDATE tasks SET status = ?, pending_question = '', updated_at = ? WHERE id = ?
		`, string(task.Status), task.UpdatedAt, task.ID)
		if err != nil {
			return protocol.TaskComment{}, protocol.Task{}, err
		}
	} else {
		task.UpdatedAt = now
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET updated_at = ? WHERE id = ?`, task.UpdatedAt, task.ID)
		if err != nil {
			return protocol.TaskComment{}, protocol.Task{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return protocol.TaskComment{}, protocol.Task{}, err
	}
	return comment, task, nil
}

func (s *Store) ListTaskComments(ctx context.Context, taskID string) ([]protocol.TaskComment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.task_id, c.author_type, c.author_id, COALESCE(u.name, ''), c.body, c.triggers_resume, c.created_at
		FROM task_comments c
		LEFT JOIN users u ON u.id = c.author_id
		WHERE c.task_id = ?
		ORDER BY c.created_at ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	comments := make([]protocol.TaskComment, 0)
	for rows.Next() {
		var c protocol.TaskComment
		var authorType string
		var authorID sql.NullString
		var triggers int
		if err := rows.Scan(&c.ID, &c.TaskID, &authorType, &authorID, &c.AuthorName, &c.Body, &triggers, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.AuthorType = protocol.CommentAuthorType(authorType)
		if authorID.Valid {
			v := authorID.String
			c.AuthorID = &v
		}
		c.TriggersResume = triggers == 1
		c.CreatedAt = c.CreatedAt.UTC()
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

func (s *Store) ListTaskAttachments(ctx context.Context, taskID string) ([]protocol.TaskAttachment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, comment_id, file_name, mime_type, size_bytes, storage_key, created_at
		FROM task_attachments WHERE task_id = ? ORDER BY created_at ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	attachments := make([]protocol.TaskAttachment, 0)
	for rows.Next() {
		var a protocol.TaskAttachment
		var commentID sql.NullString
		if err := rows.Scan(&a.ID, &a.TaskID, &commentID, &a.FileName, &a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt); err != nil {
			return nil, err
		}
		if commentID.Valid {
			v := commentID.String
			a.CommentID = &v
		}
		a.CreatedAt = a.CreatedAt.UTC()
		attachments = append(attachments, a)
	}
	return attachments, rows.Err()
}

func (s *Store) ListTaskRuns(ctx context.Context, taskID string) ([]protocol.TaskRun, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, worker_id, runner_type, ai_session_id, status, exit_code, started_at, finished_at
		FROM task_runs WHERE task_id = ? ORDER BY started_at DESC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	runs := make([]protocol.TaskRun, 0)
	for rows.Next() {
		var r protocol.TaskRun
		var rt string
		var exitCode sql.NullInt64
		var finishedAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.TaskID, &r.WorkerID, &rt, &r.AISessionID, &r.Status, &exitCode, &r.StartedAt, &finishedAt); err != nil {
			return nil, err
		}
		r.RunnerType = protocol.RunnerType(rt)
		if exitCode.Valid {
			v := int(exitCode.Int64)
			r.ExitCode = &v
		}
		r.StartedAt = r.StartedAt.UTC()
		r.FinishedAt = parseNullTime(finishedAt)
		runs = append(runs, r)
	}
	return runs, rows.Err()
}
