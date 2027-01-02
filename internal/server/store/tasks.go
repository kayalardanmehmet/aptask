package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"aptask/internal/protocol"
)

// DefaultMaxConsecutiveInterrupts caps automatic re-queuing of repeatedly interrupted tasks
// to prevent infinite crash loops (e.g. OOM or deterministic worker crash).
const DefaultMaxConsecutiveInterrupts = 3

// ReconcileResult reports tasks re-queued or failed while reconciling orphaned in_progress runs.
type ReconcileResult struct {
	Requeued []protocol.Task
	Failed   []protocol.Task
}

type CreateTaskInput struct {
	ProjectID        string
	ComponentID      string
	Title            string
	Description      string
	Status           protocol.TaskStatus
	Priority         protocol.TaskPriority
	ModelTier        protocol.ModelTier
	DependsOnTaskID  *string
	DependencyMode   protocol.DependencyMode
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
	ModelTier        *protocol.ModelTier
	DependsOnTaskID  *string
	ClearDependency  bool
	DependencyMode   *protocol.DependencyMode
	AssignedWorkerID *string
	ClearAssignee    bool
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func validateTaskDependency(ctx context.Context, q rowQuerier, taskID, projectID, componentID, parentID string) error {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	if taskID != "" && parentID == taskID {
		return fmt.Errorf("%w: a task cannot depend on itself", ErrInvalidDependency)
	}

	var pProjectID, pComponentID string
	var nextParent sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT project_id, component_id, depends_on_task_id
		FROM tasks
		WHERE id = ?
	`, parentID).Scan(&pProjectID, &pComponentID, &nextParent)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if pProjectID != projectID || pComponentID != componentID {
		return fmt.Errorf("%w: dependency must belong to the same project and component", ErrInvalidDependency)
	}

	// Walk ancestor chain to prevent dependency cycles.
	seen := map[string]struct{}{parentID: {}}
	if taskID != "" {
		seen[taskID] = struct{}{}
	}
	cur := nextParent
	for hops := 0; cur.Valid && strings.TrimSpace(cur.String) != ""; hops++ {
		if hops >= 64 {
			return fmt.Errorf("%w: dependency chain is too deep", ErrInvalidDependency)
		}
		anc := strings.TrimSpace(cur.String)
		if _, dup := seen[anc]; dup {
			return fmt.Errorf("%w: dependency cycle detected", ErrInvalidDependency)
		}
		seen[anc] = struct{}{}
		cur = sql.NullString{}
		err := q.QueryRowContext(ctx, `SELECT depends_on_task_id FROM tasks WHERE id = ?`, anc).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateTask(ctx context.Context, in CreateTaskInput) (protocol.Task, error) {
	if in.Status == "" {
		in.Status = protocol.TaskStatusBacklog
	}
	if in.Priority == "" {
		in.Priority = protocol.PriorityNormal
	}
	if in.ModelTier == "" {
		in.ModelTier = protocol.ModelTierDefault
	}
	if in.DependencyMode == "" {
		in.DependencyMode = protocol.DependencyModeWaitMerge
	}
	if !in.DependencyMode.IsValid() {
		return protocol.Task{}, fmt.Errorf("%w: invalid dependency_mode", ErrInvalidDependency)
	}
	if in.DependsOnTaskID != nil {
		trimmed := strings.TrimSpace(*in.DependsOnTaskID)
		if trimmed == "" {
			in.DependsOnTaskID = nil
		} else {
			in.DependsOnTaskID = &trimmed
		}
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

	if in.DependsOnTaskID != nil {
		if err := validateTaskDependency(ctx, tx, "", in.ProjectID, in.ComponentID, *in.DependsOnTaskID); err != nil {
			return protocol.Task{}, err
		}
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
		ModelTier:        in.ModelTier,
		DependsOnTaskID:  in.DependsOnTaskID,
		DependencyMode:   in.DependencyMode,
		CreatedBy:        in.CreatedBy,
		AssignedWorkerID: in.AssignedWorkerID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO tasks (
			id, seq_num, project_id, component_id, title, description,
			status, priority, model_tier, depends_on_task_id, dependency_mode, base_branch,
			created_by, assigned_worker_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		task.ID, task.SeqNum, task.ProjectID, task.ComponentID, task.Title, task.Description,
		string(task.Status), string(task.Priority), string(task.ModelTier), task.DependsOnTaskID, string(task.DependencyMode), task.BaseBranch,
		task.CreatedBy, task.AssignedWorkerID, task.CreatedAt, task.UpdatedAt,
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
	var status, priority, modelTier, depMode string
	var dependsOn, assignedWorker, claimedWorker sql.NullString
	var startedAt, completedAt sql.NullTime
	err := row.Scan(
		&t.ID, &t.SeqNum, &t.ProjectID, &t.ComponentID, &t.Title, &t.Description,
		&status, &priority, &modelTier, &dependsOn, &depMode, &t.BaseBranch,
		&t.CreatedBy, &assignedWorker, &claimedWorker,
		&t.BranchName, &t.PRURL, &t.AISessionID, &t.RunnerType, &t.ResultSummary, &t.PendingQuestion,
		&t.CreatedAt, &t.UpdatedAt, &startedAt, &completedAt,
	)
	if err != nil {
		return protocol.Task{}, err
	}
	t.Status = protocol.TaskStatus(status)
	t.Priority = protocol.TaskPriority(priority)
	t.ModelTier = protocol.ModelTier(modelTier)
	if !t.ModelTier.IsValid() {
		t.ModelTier = protocol.ModelTierDefault
	}
	if dependsOn.Valid && strings.TrimSpace(dependsOn.String) != "" {
		v := strings.TrimSpace(dependsOn.String)
		t.DependsOnTaskID = &v
	}
	t.DependencyMode = protocol.DependencyMode(depMode)
	if !t.DependencyMode.IsValid() {
		t.DependencyMode = protocol.DependencyModeWaitMerge
	}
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
	status, priority, model_tier, depends_on_task_id, dependency_mode, base_branch,
	created_by, assigned_worker_id, claimed_by_worker_id,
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
	if in.ModelTier != nil {
		t.ModelTier = *in.ModelTier
	}
	if in.ClearDependency {
		t.DependsOnTaskID = nil
	} else if in.DependsOnTaskID != nil {
		trimmed := strings.TrimSpace(*in.DependsOnTaskID)
		if trimmed == "" {
			t.DependsOnTaskID = nil
		} else {
			t.DependsOnTaskID = &trimmed
		}
	}
	if in.DependencyMode != nil {
		if !in.DependencyMode.IsValid() {
			return protocol.Task{}, fmt.Errorf("%w: invalid dependency_mode", ErrInvalidDependency)
		}
		t.DependencyMode = *in.DependencyMode
	}
	if t.DependencyMode == "" {
		t.DependencyMode = protocol.DependencyModeWaitMerge
	}
	if t.DependsOnTaskID != nil {
		if err := validateTaskDependency(ctx, s.db, t.ID, t.ProjectID, t.ComponentID, *t.DependsOnTaskID); err != nil {
			return protocol.Task{}, err
		}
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
			title = ?, description = ?, component_id = ?, status = ?, priority = ?, model_tier = ?,
			depends_on_task_id = ?, dependency_mode = ?,
			assigned_worker_id = ?, pending_question = ?, updated_at = ?, completed_at = ?
		WHERE id = ?
	`,
		t.Title, t.Description, t.ComponentID, string(t.Status), string(t.Priority), string(t.ModelTier),
		t.DependsOnTaskID, string(t.DependencyMode),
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
	comment, task, _, err := s.CreateTaskCommentWithAttachments(ctx, taskID, authorType, authorID, body, triggersResume, nil)
	return comment, task, err
}

func (s *Store) CreateTaskCommentWithAttachments(ctx context.Context, taskID string, authorType protocol.CommentAuthorType, authorID *string, body string, triggersResume bool, attachmentIDs []string) (protocol.TaskComment, protocol.Task, []protocol.TaskAttachment, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.TaskComment{}, protocol.Task{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	task, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE id = ?", taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.TaskComment{}, protocol.Task{}, nil, ErrNotFound
	}
	if err != nil {
		return protocol.TaskComment{}, protocol.Task{}, nil, err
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
		return protocol.TaskComment{}, protocol.Task{}, nil, err
	}

	if authorID != nil {
		_ = tx.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, *authorID).Scan(&comment.AuthorName)
	}

	linkedAttachments := make([]protocol.TaskAttachment, 0, len(attachmentIDs))
	seenAtt := make(map[string]struct{}, len(attachmentIDs))
	for _, rawID := range attachmentIDs {
		attID := strings.TrimSpace(rawID)
		if attID == "" {
			continue
		}
		if _, dup := seenAtt[attID]; dup {
			continue
		}
		seenAtt[attID] = struct{}{}

		res, err := tx.ExecContext(ctx, `
			UPDATE task_attachments
			SET comment_id = ?
			WHERE id = ? AND task_id = ? AND comment_id IS NULL
		`, comment.ID, attID, taskID)
		if err != nil {
			return protocol.TaskComment{}, protocol.Task{}, nil, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return protocol.TaskComment{}, protocol.Task{}, nil, err
		}
		if affected > 0 {
			var a protocol.TaskAttachment
			var cid sql.NullString
			if err := tx.QueryRowContext(ctx, `
				SELECT id, task_id, comment_id, file_name, mime_type, size_bytes, storage_key, created_at
				FROM task_attachments WHERE id = ?
			`, attID).Scan(&a.ID, &a.TaskID, &cid, &a.FileName, &a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt); err == nil {
				if cid.Valid {
					v := cid.String
					a.CommentID = &v
				}
				a.CreatedAt = a.CreatedAt.UTC()
				linkedAttachments = append(linkedAttachments, a)
			}
		}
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
			return protocol.TaskComment{}, protocol.Task{}, nil, err
		}
	} else {
		task.UpdatedAt = now
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET updated_at = ? WHERE id = ?`, task.UpdatedAt, task.ID)
		if err != nil {
			return protocol.TaskComment{}, protocol.Task{}, nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return protocol.TaskComment{}, protocol.Task{}, nil, err
	}
	return comment, task, linkedAttachments, nil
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
		SELECT id, task_id, worker_id, runner_type, model_tier, model, effort, ai_session_id, status, exit_code, started_at, finished_at
		FROM task_runs WHERE task_id = ? ORDER BY started_at DESC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	runs := make([]protocol.TaskRun, 0)
	for rows.Next() {
		var r protocol.TaskRun
		var rt, mt string
		var exitCode sql.NullInt64
		var finishedAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.TaskID, &r.WorkerID, &rt, &mt, &r.Model, &r.Effort, &r.AISessionID, &r.Status, &exitCode, &r.StartedAt, &finishedAt); err != nil {
			return nil, err
		}
		r.RunnerType = protocol.RunnerType(rt)
		r.ModelTier = protocol.ModelTier(mt)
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

// ClaimNextTask atomically claims the highest-priority eligible 'ready' task for workerID.
// If componentIDs is non-empty, only tasks belonging to those components (and bound to the worker) are eligible.
func (s *Store) ClaimNextTask(ctx context.Context, workerID string, componentIDs []string) (*protocol.ClaimTaskResponse, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	query := `
		SELECT
			t.id, t.seq_num, t.project_id, t.component_id, t.title, t.description,
			t.status, t.priority, t.model_tier, t.depends_on_task_id, t.dependency_mode, t.base_branch,
			t.created_by, t.assigned_worker_id, t.claimed_by_worker_id,
			t.branch_name, t.pr_url, t.ai_session_id, t.runner_type, t.result_summary, t.pending_question,
			t.created_at, t.updated_at, t.started_at, t.completed_at,
			wb.runner_type,
			c.id, c.project_id, c.name, c.slug, c.repo_url, c.default_branch, c.created_at,
			COALESCE(p.status, ''), COALESCE(p.branch_name, '')
		FROM tasks t
		JOIN worker_bindings wb ON wb.component_id = t.component_id AND wb.worker_id = ?
		JOIN components c ON c.id = t.component_id
		LEFT JOIN tasks p ON p.id = t.depends_on_task_id
		WHERE t.status = 'ready'
		  AND (
		      t.depends_on_task_id IS NULL
		      OR p.status = 'done'
		      OR (
		          t.dependency_mode = 'stack_branch'
		          AND p.status = 'in_review'
		      )
		  )
		  AND (t.assigned_worker_id IS NULL OR t.assigned_worker_id = ?)
		  AND (
		      t.assigned_worker_id = ?
		      OR t.claimed_by_worker_id IS NULL
		      OR t.claimed_by_worker_id = ?
		      OR t.ai_session_id = ''
		  )
	`
	args := []any{workerID, workerID, workerID, workerID}

	if len(componentIDs) > 0 {
		placeholders := make([]string, len(componentIDs))
		for i, cid := range componentIDs {
			placeholders[i] = "?"
			args = append(args, cid)
		}
		query += " AND t.component_id IN (" + strings.Join(placeholders, ",") + ")"
	}

	query += `
		ORDER BY
			CASE t.priority
				WHEN 'urgent' THEN 1
				WHEN 'high'   THEN 2
				WHEN 'normal' THEN 3
				ELSE 4
			END ASC,
			t.created_at ASC
		LIMIT 1
	`

	var t protocol.Task
	var status, priority, modelTier, depMode string
	var dependsOn, assignedWorker, claimedWorker sql.NullString
	var startedAt, completedAt sql.NullTime
	var boundRunner string
	var comp protocol.Component
	var parentStatus, parentBranch string

	err = tx.QueryRowContext(ctx, query, args...).Scan(
		&t.ID, &t.SeqNum, &t.ProjectID, &t.ComponentID, &t.Title, &t.Description,
		&status, &priority, &modelTier, &dependsOn, &depMode, &t.BaseBranch,
		&t.CreatedBy, &assignedWorker, &claimedWorker,
		&t.BranchName, &t.PRURL, &t.AISessionID, &t.RunnerType, &t.ResultSummary, &t.PendingQuestion,
		&t.CreatedAt, &t.UpdatedAt, &startedAt, &completedAt,
		&boundRunner,
		&comp.ID, &comp.ProjectID, &comp.Name, &comp.Slug, &comp.RepoURL, &comp.DefaultBranch, &comp.CreatedAt,
		&parentStatus, &parentBranch,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return &protocol.ClaimTaskResponse{Claimed: false}, nil
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	t.Priority = protocol.TaskPriority(priority)
	t.ModelTier = protocol.ModelTier(modelTier)
	if !t.ModelTier.IsValid() {
		t.ModelTier = protocol.ModelTierDefault
	}
	if dependsOn.Valid && strings.TrimSpace(dependsOn.String) != "" {
		v := strings.TrimSpace(dependsOn.String)
		t.DependsOnTaskID = &v
	}
	t.DependencyMode = protocol.DependencyMode(depMode)
	if !t.DependencyMode.IsValid() {
		t.DependencyMode = protocol.DependencyModeWaitMerge
	}
	if assignedWorker.Valid {
		v := assignedWorker.String
		t.AssignedWorkerID = &v
	}
	// Resolve and snapshot the effective base branch on first claim so resumes and PR creation stay consistent.
	if strings.TrimSpace(t.BaseBranch) == "" {
		if t.DependsOnTaskID != nil &&
			t.DependencyMode == protocol.DependencyModeStackBranch &&
			protocol.TaskStatus(parentStatus) == protocol.TaskStatusInReview &&
			strings.TrimSpace(parentBranch) != "" {
			t.BaseBranch = strings.TrimSpace(parentBranch)
		} else {
			t.BaseBranch = strings.TrimSpace(comp.DefaultBranch)
			if t.BaseBranch == "" {
				t.BaseBranch = "main"
			}
		}
	}
	t.Status = protocol.TaskStatusInProgress
	wID := workerID
	t.ClaimedByWorkerID = &wID
	t.RunnerType = boundRunner
	t.CreatedAt = t.CreatedAt.UTC()
	t.UpdatedAt = now
	if startedAt.Valid {
		st := startedAt.Time.UTC()
		t.StartedAt = &st
	} else {
		t.StartedAt = &now
	}
	t.CompletedAt = parseNullTime(completedAt)
	comp.CreatedAt = comp.CreatedAt.UTC()

	res, err := tx.ExecContext(ctx, `
		UPDATE tasks
		SET status = 'in_progress',
		    claimed_by_worker_id = ?,
		    runner_type = ?,
		    base_branch = ?,
		    started_at = COALESCE(started_at, ?),
		    updated_at = ?
		WHERE id = ? AND status = 'ready'
	`, workerID, boundRunner, t.BaseBranch, now, now, t.ID)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return &protocol.ClaimTaskResponse{Claimed: false}, nil
	}

	wsSettings, err := loadWorkspaceSettings(ctx, tx)
	if err != nil {
		return nil, err
	}
	effectiveTier, spec := wsSettings.Resolve(protocol.RunnerType(boundRunner), t.ModelTier)

	var prevRunStatus string
	var prevRunStartedAt sql.NullTime
	_ = tx.QueryRowContext(ctx, `
		SELECT status, started_at FROM task_runs
		WHERE task_id = ?
		ORDER BY started_at DESC, rowid DESC
		LIMIT 1
	`, t.ID).Scan(&prevRunStatus, &prevRunStartedAt)
	prevInterrupted := prevRunStatus == "interrupted"
	prevRunStarted := parseNullTime(prevRunStartedAt)

	run := protocol.TaskRun{
		ID:          NewID("run"),
		TaskID:      t.ID,
		WorkerID:    workerID,
		RunnerType:  protocol.RunnerType(boundRunner),
		ModelTier:   effectiveTier,
		Model:       spec.Model,
		Effort:      spec.Effort,
		AISessionID: t.AISessionID,
		Status:      "running",
		StartedAt:   now,
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO task_runs (id, task_id, worker_id, runner_type, model_tier, model, effort, ai_session_id, status, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, run.ID, run.TaskID, run.WorkerID, string(run.RunnerType), string(run.ModelTier), run.Model, run.Effort, run.AISessionID, run.Status, run.StartedAt)
	if err != nil {
		return nil, err
	}

	_, err = tx.ExecContext(ctx, `UPDATE workers SET status = 'busy', last_seen_at = ? WHERE id = ?`, now, workerID)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	comments, err := s.ListTaskComments(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	attachments, err := s.ListTaskAttachments(ctx, t.ID)
	if err != nil {
		return nil, err
	}

	return &protocol.ClaimTaskResponse{
		Claimed:                true,
		Task:                   &t,
		Component:              &comp,
		Run:                    &run,
		Comments:               comments,
		Attachments:            attachments,
		EffectiveModelTier:     effectiveTier,
		Model:                  spec.Model,
		Effort:                 spec.Effort,
		BaseBranch:             t.BaseBranch,
		PreviousRunInterrupted: prevInterrupted,
		PreviousRunStartedAt:   prevRunStarted,
	}, nil
}

// IsTaskDependencySatisfied reports whether a task has no dependency or its parent satisfies dependency_mode.
func (s *Store) IsTaskDependencySatisfied(ctx context.Context, task protocol.Task) (bool, error) {
	if task.DependsOnTaskID == nil || strings.TrimSpace(*task.DependsOnTaskID) == "" {
		return true, nil
	}
	var parentStatus string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id = ?`, *task.DependsOnTaskID).Scan(&parentStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	st := protocol.TaskStatus(parentStatus)
	if st == protocol.TaskStatusDone {
		return true, nil
	}
	if task.DependencyMode == protocol.DependencyModeStackBranch && st == protocol.TaskStatusInReview {
		return true, nil
	}
	return false, nil
}

// ListDependentTasks returns all tasks that directly depend on parentTaskID.
func (s *Store) ListDependentTasks(ctx context.Context, parentTaskID string) ([]protocol.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE depends_on_task_id = ?", parentTaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]protocol.Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListUnblockedReadyDependents returns ready child tasks of parentTaskID whose dependency is now satisfied.
func (s *Store) ListUnblockedReadyDependents(ctx context.Context, parentTaskID string) ([]protocol.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			t.id, t.seq_num, t.project_id, t.component_id, t.title, t.description,
			t.status, t.priority, t.model_tier, t.depends_on_task_id, t.dependency_mode, t.base_branch,
			t.created_by, t.assigned_worker_id, t.claimed_by_worker_id,
			t.branch_name, t.pr_url, t.ai_session_id, t.runner_type, t.result_summary, t.pending_question,
			t.created_at, t.updated_at, t.started_at, t.completed_at
		FROM tasks t
		JOIN tasks p ON p.id = t.depends_on_task_id
		WHERE t.depends_on_task_id = ?
		  AND t.status = 'ready'
		  AND (
		      p.status = 'done'
		      OR (t.dependency_mode = 'stack_branch' AND p.status = 'in_review')
		  )
	`, parentTaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]protocol.Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTaskByWorker lets the claiming worker record branch/session/status/run results
// and optionally append an AI comment (with linked attachments) atomically. It also returns the task's prior status.
func (s *Store) UpdateTaskByWorker(ctx context.Context, workerID, taskID string, req protocol.WorkerTaskUpdateRequest) (protocol.Task, protocol.TaskStatus, *protocol.TaskComment, []protocol.TaskAttachment, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.Task{}, "", nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE id = ?", taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Task{}, "", nil, nil, ErrNotFound
	}
	if err != nil {
		return protocol.Task{}, "", nil, nil, err
	}
	if t.ClaimedByWorkerID == nil || *t.ClaimedByWorkerID != workerID {
		return protocol.Task{}, "", nil, nil, ErrConflict
	}

	prevStatus := t.Status
	now := time.Now().UTC()
	if req.BranchName != nil {
		t.BranchName = strings.TrimSpace(*req.BranchName)
	}
	if req.PRURL != nil {
		t.PRURL = strings.TrimSpace(*req.PRURL)
	}
	if req.AISessionID != nil {
		t.AISessionID = strings.TrimSpace(*req.AISessionID)
	}
	if req.ResultSummary != nil {
		t.ResultSummary = strings.TrimSpace(*req.ResultSummary)
	}
	if req.PendingQuestion != nil {
		t.PendingQuestion = strings.TrimSpace(*req.PendingQuestion)
	}
	if req.Status != nil {
		t.Status = *req.Status
		if t.Status == protocol.TaskStatusDone || t.Status == protocol.TaskStatusCancelled {
			t.CompletedAt = &now
		}
	}

	// If a user queued a follow-up comment (triggers_resume=1) while this run was in_progress,
	// automatically re-queue the task to 'ready' instead of stopping in in_review / needs_input.
	if req.RunID != "" && (t.Status == protocol.TaskStatusInReview || t.Status == protocol.TaskStatusNeedsInput) {
		var runStartedAt sql.NullTime
		if scanErr := tx.QueryRowContext(ctx, `
			SELECT started_at FROM task_runs WHERE id = ? AND task_id = ?
		`, req.RunID, t.ID).Scan(&runStartedAt); scanErr == nil && runStartedAt.Valid {
			runStart := runStartedAt.Time.UTC()
			if cRows, qErr := tx.QueryContext(ctx, `
				SELECT created_at FROM task_comments
				WHERE task_id = ? AND author_type = 'user' AND triggers_resume = 1
			`, t.ID); qErr == nil {
				hasQueuedFollowUp := false
				for cRows.Next() {
					var cAt time.Time
					if cRows.Scan(&cAt) == nil && cAt.UTC().After(runStart) {
						hasQueuedFollowUp = true
						break
					}
				}
				_ = cRows.Close()
				if hasQueuedFollowUp {
					t.Status = protocol.TaskStatusReady
					t.PendingQuestion = ""
				}
			}
		}
	}

	t.UpdatedAt = now

	_, err = tx.ExecContext(ctx, `
		UPDATE tasks SET
			branch_name = ?, pr_url = ?, ai_session_id = ?, status = ?,
			result_summary = ?, pending_question = ?, updated_at = ?, completed_at = ?
		WHERE id = ?
	`, t.BranchName, t.PRURL, t.AISessionID, string(t.Status), t.ResultSummary, t.PendingQuestion, t.UpdatedAt, t.CompletedAt, t.ID)
	if err != nil {
		return protocol.Task{}, "", nil, nil, err
	}

	var aiComment *protocol.TaskComment
	var linkedAttachments []protocol.TaskAttachment
	if req.AIComment != nil && strings.TrimSpace(*req.AIComment) != "" {
		c := protocol.TaskComment{
			ID:         NewID("cmt"),
			TaskID:     t.ID,
			AuthorType: protocol.CommentAuthorAI,
			Body:       strings.TrimSpace(*req.AIComment),
			CreatedAt:  now,
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO task_comments (id, task_id, author_type, author_id, body, triggers_resume, created_at)
			VALUES (?, ?, ?, NULL, ?, 0, ?)
		`, c.ID, c.TaskID, string(c.AuthorType), c.Body, c.CreatedAt)
		if err != nil {
			return protocol.Task{}, "", nil, nil, err
		}
		aiComment = &c

		seenAtt := make(map[string]struct{}, len(req.AttachmentIDs))
		for _, rawID := range req.AttachmentIDs {
			attID := strings.TrimSpace(rawID)
			if attID == "" {
				continue
			}
			if _, dup := seenAtt[attID]; dup {
				continue
			}
			seenAtt[attID] = struct{}{}

			res, linkErr := tx.ExecContext(ctx, `
				UPDATE task_attachments
				SET comment_id = ?
				WHERE id = ? AND task_id = ? AND comment_id IS NULL
			`, c.ID, attID, t.ID)
			if linkErr != nil {
				return protocol.Task{}, "", nil, nil, linkErr
			}
			if n, _ := res.RowsAffected(); n > 0 {
				var a protocol.TaskAttachment
				var cid sql.NullString
				if scanErr := tx.QueryRowContext(ctx, `
					SELECT id, task_id, comment_id, file_name, mime_type, size_bytes, storage_key, created_at
					FROM task_attachments
					WHERE id = ?
				`, attID).Scan(&a.ID, &a.TaskID, &cid, &a.FileName, &a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt); scanErr == nil {
					if cid.Valid {
						v := cid.String
						a.CommentID = &v
					}
					a.CreatedAt = a.CreatedAt.UTC()
					linkedAttachments = append(linkedAttachments, a)
				}
			}
		}
	}

	if req.RunID != "" {
		runStatus := strings.TrimSpace(req.RunStatus)
		if runStatus == "" && req.Status != nil {
			switch *req.Status {
			case protocol.TaskStatusInReview, protocol.TaskStatusDone:
				runStatus = "completed"
			case protocol.TaskStatusNeedsInput:
				runStatus = "needs_input"
			case protocol.TaskStatusFailed:
				runStatus = "failed"
			case protocol.TaskStatusCancelled:
				runStatus = "cancelled"
			}
		}
		var finishedAt *time.Time
		if runStatus != "" && runStatus != "running" {
			finishedAt = &now
		}
		var runModelTier, runModel, runEffort string
		if req.ModelTier != nil && req.ModelTier.IsConcrete() {
			runModelTier = string(*req.ModelTier)
		}
		if req.Model != nil {
			runModel = strings.TrimSpace(*req.Model)
		}
		if req.Effort != nil && protocol.IsValidEffort(*req.Effort) {
			runEffort = strings.ToLower(strings.TrimSpace(*req.Effort))
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE task_runs
			SET ai_session_id = CASE WHEN ? != '' THEN ? ELSE ai_session_id END,
			    model_tier = CASE WHEN ? != '' THEN ? ELSE model_tier END,
			    model = CASE WHEN ? != '' THEN ? ELSE model END,
			    effort = CASE WHEN ? != '' THEN ? ELSE effort END,
			    status = CASE WHEN ? != '' THEN ? ELSE status END,
			    exit_code = COALESCE(?, exit_code),
			    finished_at = COALESCE(?, finished_at)
			WHERE id = ? AND task_id = ? AND worker_id = ?
		`, t.AISessionID, t.AISessionID, runModelTier, runModelTier, runModel, runModel, runEffort, runEffort, runStatus, runStatus, req.ExitCode, finishedAt, req.RunID, t.ID, workerID)
		if err != nil {
			return protocol.Task{}, "", nil, nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return protocol.Task{}, "", nil, nil, err
	}
	return t, prevStatus, aiComment, linkedAttachments, nil
}

// StopInProgressTask transitions an actively running task to 'failed' (preserving worktree/session)
// and marks any running task_runs row as 'cancelled'.
func (s *Store) StopInProgressTask(ctx context.Context, taskID string) (protocol.Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.Task{}, err
	}
	defer func() { _ = tx.Rollback() }()

	t, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE id = ?", taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Task{}, ErrNotFound
	}
	if err != nil {
		return protocol.Task{}, err
	}
	if t.Status != protocol.TaskStatusInProgress {
		return protocol.Task{}, ErrConflict
	}

	now := time.Now().UTC()
	t.Status = protocol.TaskStatusFailed
	t.UpdatedAt = now

	_, err = tx.ExecContext(ctx, `UPDATE tasks SET status = 'failed', updated_at = ? WHERE id = ?`, now, taskID)
	if err != nil {
		return protocol.Task{}, err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE task_runs SET status = 'cancelled', finished_at = ?
		WHERE task_id = ? AND status = 'running'
	`, now, taskID)
	if err != nil {
		return protocol.Task{}, err
	}

	if err := tx.Commit(); err != nil {
		return protocol.Task{}, err
	}
	return t, nil
}

// ReconcileWorkerActiveTasks reconciles any DB tasks currently marked in_progress for workerID
// that are NOT present in activeTaskIDs (reported via worker.hello after a restart/reboot).
// Tasks still listed in activeTaskIDs are left untouched so brief network blips never disrupt live runs.
func (s *Store) ReconcileWorkerActiveTasks(ctx context.Context, workerID string, activeTaskIDs []string, maxInterrupts int) (ReconcileResult, error) {
	if maxInterrupts <= 0 {
		maxInterrupts = DefaultMaxConsecutiveInterrupts
	}
	activeSet := make(map[string]struct{}, len(activeTaskIDs))
	for _, id := range activeTaskIDs {
		if id = strings.TrimSpace(id); id != "" {
			activeSet[id] = struct{}{}
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReconcileResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE claimed_by_worker_id = ? AND status = 'in_progress'", workerID)
	if err != nil {
		return ReconcileResult{}, err
	}
	var orphans []protocol.Task
	for rows.Next() {
		t, scanErr := scanTask(rows)
		if scanErr != nil {
			_ = rows.Close()
			return ReconcileResult{}, scanErr
		}
		if _, alive := activeSet[t.ID]; alive {
			continue
		}
		orphans = append(orphans, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return ReconcileResult{}, err
	}
	_ = rows.Close()

	if len(orphans) == 0 {
		return ReconcileResult{}, nil
	}

	res, err := reconcileOrphanTasksTx(ctx, tx, orphans, "worker reconnected without an active run (restart or reboot)", maxInterrupts)
	if err != nil {
		return ReconcileResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReconcileResult{}, err
	}
	return res, nil
}

// ReconcileOfflineWorkerTasks reconciles in_progress tasks whose claiming worker has been offline
// since before offlineBefore (grace period expired after host power-off or prolonged outage).
func (s *Store) ReconcileOfflineWorkerTasks(ctx context.Context, offlineBefore time.Time, maxInterrupts int) (ReconcileResult, error) {
	if maxInterrupts <= 0 {
		maxInterrupts = DefaultMaxConsecutiveInterrupts
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReconcileResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT
			t.id, t.seq_num, t.project_id, t.component_id, t.title, t.description,
			t.status, t.priority, t.model_tier, t.depends_on_task_id, t.dependency_mode, t.base_branch,
			t.created_by, t.assigned_worker_id, t.claimed_by_worker_id,
			t.branch_name, t.pr_url, t.ai_session_id, t.runner_type, t.result_summary, t.pending_question,
			t.created_at, t.updated_at, t.started_at, t.completed_at
		FROM tasks t
		JOIN workers w ON w.id = t.claimed_by_worker_id
		WHERE t.status = 'in_progress'
		  AND w.status = 'offline'
		  AND (w.last_seen_at IS NULL OR w.last_seen_at < ?)
	`, offlineBefore.UTC())
	if err != nil {
		return ReconcileResult{}, err
	}
	var orphans []protocol.Task
	for rows.Next() {
		t, scanErr := scanTask(rows)
		if scanErr != nil {
			_ = rows.Close()
			return ReconcileResult{}, scanErr
		}
		orphans = append(orphans, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return ReconcileResult{}, err
	}
	_ = rows.Close()

	if len(orphans) == 0 {
		return ReconcileResult{}, nil
	}

	res, err := reconcileOrphanTasksTx(ctx, tx, orphans, "worker remained offline past grace period", maxInterrupts)
	if err != nil {
		return ReconcileResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReconcileResult{}, err
	}
	return res, nil
}

func reconcileOrphanTasksTx(ctx context.Context, tx *sql.Tx, orphans []protocol.Task, reason string, maxInterrupts int) (ReconcileResult, error) {
	now := time.Now().UTC()
	var res ReconcileResult

	for _, t := range orphans {
		// Find latest running run ID (for appending a clear system log entry).
		var lastRunID string
		_ = tx.QueryRowContext(ctx, `
			SELECT id FROM task_runs
			WHERE task_id = ? AND status = 'running'
			ORDER BY started_at DESC, rowid DESC
			LIMIT 1
		`, t.ID).Scan(&lastRunID)

		if _, err := tx.ExecContext(ctx, `
			UPDATE task_runs
			SET status = 'interrupted', finished_at = COALESCE(finished_at, ?)
			WHERE task_id = ? AND status = 'running'
		`, now, t.ID); err != nil {
			return ReconcileResult{}, err
		}

		// Count consecutive trailing 'interrupted' runs to guard against crash loops.
		runRows, err := tx.QueryContext(ctx, `
			SELECT status FROM task_runs
			WHERE task_id = ?
			ORDER BY started_at DESC, rowid DESC
			LIMIT ?
		`, t.ID, maxInterrupts)
		if err != nil {
			return ReconcileResult{}, err
		}
		consecutiveInterrupts := 0
		for runRows.Next() {
			var st string
			if scanErr := runRows.Scan(&st); scanErr != nil {
				_ = runRows.Close()
				return ReconcileResult{}, scanErr
			}
			if st == "interrupted" {
				consecutiveInterrupts++
			} else {
				break
			}
		}
		_ = runRows.Close()

		t.UpdatedAt = now
		if consecutiveInterrupts >= maxInterrupts {
			t.Status = protocol.TaskStatusFailed
			t.ResultSummary = fmt.Sprintf(
				"Task was interrupted %d consecutive times (%s). Local worktree and AI session are preserved — inspect logs or retry manually.",
				consecutiveInterrupts, reason,
			)
			if _, err := tx.ExecContext(ctx, `
				UPDATE tasks SET status = 'failed', result_summary = ?, updated_at = ?
				WHERE id = ? AND status = 'in_progress'
			`, t.ResultSummary, now, t.ID); err != nil {
				return ReconcileResult{}, err
			}
			if lastRunID != "" {
				_, _ = tx.ExecContext(ctx, `
					INSERT INTO task_logs (run_id, task_id, stream, content, created_at)
					VALUES (?, ?, 'system', ?, ?)
				`, lastRunID, t.ID, fmt.Sprintf("Run interrupted (%s). Auto-recovery limit reached (%d/%d); task marked failed.", reason, consecutiveInterrupts, maxInterrupts), now)
			}
			res.Failed = append(res.Failed, t)
		} else {
			t.Status = protocol.TaskStatusReady
			if _, err := tx.ExecContext(ctx, `
				UPDATE tasks SET status = 'ready', updated_at = ?
				WHERE id = ? AND status = 'in_progress'
			`, now, t.ID); err != nil {
				return ReconcileResult{}, err
			}
			if lastRunID != "" {
				_, _ = tx.ExecContext(ctx, `
					INSERT INTO task_logs (run_id, task_id, stream, content, created_at)
					VALUES (?, ?, 'system', ?, ?)
				`, lastRunID, t.ID, fmt.Sprintf("Run interrupted (%s). Re-queued automatically for recovery (attempt %d/%d).", reason, consecutiveInterrupts, maxInterrupts), now)
			}
			res.Requeued = append(res.Requeued, t)
		}
	}
	return res, nil
}

// AppendTaskLogs persists a batch of streamed log lines for a task run.
func (s *Store) AppendTaskLogs(ctx context.Context, runID, taskID string, entries []protocol.TaskLogEntry) ([]protocol.TaskLog, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	logs := make([]protocol.TaskLog, 0, len(entries))
	for _, e := range entries {
		stream := strings.TrimSpace(e.Stream)
		if stream == "" {
			stream = "step"
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO task_logs (run_id, task_id, stream, content, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, runID, taskID, stream, e.Content, now)
		if err != nil {
			if isForeignKeyErr(err) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		logs = append(logs, protocol.TaskLog{
			ID:        id,
			RunID:     runID,
			TaskID:    taskID,
			Stream:    stream,
			Content:   e.Content,
			CreatedAt: now,
		})
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return logs, nil
}

// ListTaskLogs returns stored log entries for a task ordered ascending by ID.
func (s *Store) ListTaskLogs(ctx context.Context, taskID string, afterID int64, limit int) ([]protocol.TaskLog, error) {
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, task_id, stream, content, created_at
		FROM task_logs
		WHERE task_id = ? AND id > ?
		ORDER BY id ASC
		LIMIT ?
	`, taskID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	logs := make([]protocol.TaskLog, 0)
	for rows.Next() {
		var l protocol.TaskLog
		if err := rows.Scan(&l.ID, &l.RunID, &l.TaskID, &l.Stream, &l.Content, &l.CreatedAt); err != nil {
			return nil, err
		}
		l.CreatedAt = l.CreatedAt.UTC()
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

// ListWorkerCleanupTasks returns done/cancelled tasks previously claimed by workerID
// so the worker can prune local git worktrees even if it was offline during completion.
func (s *Store) ListWorkerCleanupTasks(ctx context.Context, workerID string) ([]protocol.CleanupTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, component_id, branch_name, status
		FROM tasks
		WHERE claimed_by_worker_id = ?
		  AND status IN ('done', 'cancelled')
		ORDER BY updated_at DESC
	`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]protocol.CleanupTaskItem, 0)
	for rows.Next() {
		var item protocol.CleanupTaskItem
		var st string
		if err := rows.Scan(&item.TaskID, &item.ComponentID, &item.BranchName, &st); err != nil {
			return nil, err
		}
		item.Status = protocol.TaskStatus(st)
		items = append(items, item)
	}
	return items, rows.Err()
}

// ResolveTaskForWorker resolves a task by exact ID or unambiguous sequence number (e.g. "42" or "#42"),
// returning both the task and its component for CLI operations such as `aptask attach`.
func (s *Store) ResolveTaskForWorker(ctx context.Context, workerID, ref string) (protocol.Task, protocol.Component, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return protocol.Task{}, protocol.Component{}, ErrNotFound
	}

	if task, err := s.GetTask(ctx, ref); err == nil {
		comp, err := s.GetComponent(ctx, task.ComponentID)
		if err != nil {
			return protocol.Task{}, protocol.Component{}, err
		}
		return task, comp, nil
	} else if !errors.Is(err, ErrNotFound) {
		return protocol.Task{}, protocol.Component{}, err
	}

	trimmed := strings.TrimPrefix(ref, "#")
	seqNum, err := strconv.Atoi(trimmed)
	if err != nil || seqNum <= 0 {
		return protocol.Task{}, protocol.Component{}, ErrNotFound
	}

	rows, err := s.db.QueryContext(ctx, "SELECT "+taskSelectColumns+" FROM tasks WHERE seq_num = ? ORDER BY updated_at DESC", seqNum)
	if err != nil {
		return protocol.Task{}, protocol.Component{}, err
	}
	defer rows.Close()

	var matches []protocol.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return protocol.Task{}, protocol.Component{}, err
		}
		matches = append(matches, t)
	}
	if err := rows.Err(); err != nil {
		return protocol.Task{}, protocol.Component{}, err
	}
	if len(matches) == 0 {
		return protocol.Task{}, protocol.Component{}, ErrNotFound
	}

	chosen := matches[0]
	if len(matches) > 1 {
		// Narrow to tasks claimed by this worker if unambiguous.
		var owned []protocol.Task
		for _, m := range matches {
			if m.ClaimedByWorkerID != nil && *m.ClaimedByWorkerID == workerID {
				owned = append(owned, m)
			}
		}
		if len(owned) == 1 {
			chosen = owned[0]
		} else {
			return protocol.Task{}, protocol.Component{}, ErrConflict
		}
	}

	comp, err := s.GetComponent(ctx, chosen.ComponentID)
	if err != nil {
		return protocol.Task{}, protocol.Component{}, err
	}
	return chosen, comp, nil
}
