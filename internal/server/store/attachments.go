package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"aptask/internal/protocol"
)

type CreateAttachmentInput struct {
	ID         string
	TaskID     string
	CommentID  *string
	FileName   string
	MimeType   string
	SizeBytes  int64
	StorageKey string
}

func (s *Store) CreateTaskAttachment(ctx context.Context, in CreateAttachmentInput) (protocol.TaskAttachment, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	defer func() { _ = tx.Rollback() }()

	// Verify task exists.
	var taskExists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM tasks WHERE id = ?`, in.TaskID).Scan(&taskExists); err != nil {
		return protocol.TaskAttachment{}, err
	}
	if taskExists == 0 {
		return protocol.TaskAttachment{}, ErrNotFound
	}

	// If comment_id is provided, verify it belongs to the same task.
	var commentID *string
	if in.CommentID != nil && strings.TrimSpace(*in.CommentID) != "" {
		cid := strings.TrimSpace(*in.CommentID)
		var commentTaskID string
		err := tx.QueryRowContext(ctx, `SELECT task_id FROM task_comments WHERE id = ?`, cid).Scan(&commentTaskID)
		if errors.Is(err, sql.ErrNoRows) || commentTaskID != in.TaskID {
			return protocol.TaskAttachment{}, ErrNotFound
		}
		if err != nil {
			return protocol.TaskAttachment{}, err
		}
		commentID = &cid
	}

	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = NewID("att")
	}
	now := time.Now().UTC()
	att := protocol.TaskAttachment{
		ID:         id,
		TaskID:     in.TaskID,
		CommentID:  commentID,
		FileName:   strings.TrimSpace(in.FileName),
		MimeType:   strings.TrimSpace(in.MimeType),
		SizeBytes:  in.SizeBytes,
		StorageKey: strings.TrimSpace(in.StorageKey),
		CreatedAt:  now,
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO task_attachments (id, task_id, comment_id, file_name, mime_type, size_bytes, storage_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, att.ID, att.TaskID, att.CommentID, att.FileName, att.MimeType, att.SizeBytes, att.StorageKey, att.CreatedAt)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return protocol.TaskAttachment{}, ErrConflict
		}
		if isForeignKeyErr(err) {
			return protocol.TaskAttachment{}, ErrNotFound
		}
		return protocol.TaskAttachment{}, err
	}

	if err := tx.Commit(); err != nil {
		return protocol.TaskAttachment{}, err
	}
	return att, nil
}

func (s *Store) GetTaskAttachment(ctx context.Context, id string) (protocol.TaskAttachment, error) {
	var a protocol.TaskAttachment
	var commentID sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, task_id, comment_id, file_name, mime_type, size_bytes, storage_key, created_at
		FROM task_attachments
		WHERE id = ?
	`, id).Scan(&a.ID, &a.TaskID, &commentID, &a.FileName, &a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.TaskAttachment{}, ErrNotFound
	}
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	if commentID.Valid {
		v := commentID.String
		a.CommentID = &v
	}
	a.CreatedAt = a.CreatedAt.UTC()
	return a, nil
}

// DeleteTaskAttachment deletes an attachment row and returns the deleted metadata so callers can delete the stored object.
func (s *Store) DeleteTaskAttachment(ctx context.Context, id string) (protocol.TaskAttachment, error) {
	att, err := s.GetTaskAttachment(ctx, id)
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM task_attachments WHERE id = ?`, id)
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	if affected == 0 {
		return protocol.TaskAttachment{}, ErrNotFound
	}
	return att, nil
}

// WorkerCanAccessAttachment returns the attachment if workerID either claimed the task,
// is assigned to the task, or is bound to the task's component.
func (s *Store) WorkerCanAccessAttachment(ctx context.Context, workerID, attachmentID string) (protocol.TaskAttachment, error) {
	var a protocol.TaskAttachment
	var commentID sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT a.id, a.task_id, a.comment_id, a.file_name, a.mime_type, a.size_bytes, a.storage_key, a.created_at
		FROM task_attachments a
		JOIN tasks t ON t.id = a.task_id
		WHERE a.id = ?
		  AND (
		      t.claimed_by_worker_id = ?
		      OR t.assigned_worker_id = ?
		      OR EXISTS (
		          SELECT 1 FROM worker_bindings wb
		          WHERE wb.worker_id = ? AND wb.component_id = t.component_id
		      )
		  )
	`, attachmentID, workerID, workerID, workerID).Scan(
		&a.ID, &a.TaskID, &commentID, &a.FileName, &a.MimeType, &a.SizeBytes, &a.StorageKey, &a.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.TaskAttachment{}, ErrNotFound
	}
	if err != nil {
		return protocol.TaskAttachment{}, err
	}
	if commentID.Valid {
		v := commentID.String
		a.CommentID = &v
	}
	a.CreatedAt = a.CreatedAt.UTC()
	return a, nil
}

func (s *Store) ListAttachmentKeysByTask(ctx context.Context, taskID string) ([]string, error) {
	return s.listStringColumn(ctx, `SELECT storage_key FROM task_attachments WHERE task_id = ?`, taskID)
}

func (s *Store) ListAttachmentKeysByComponent(ctx context.Context, componentID string) ([]string, error) {
	return s.listStringColumn(ctx, `
		SELECT a.storage_key
		FROM task_attachments a
		JOIN tasks t ON t.id = a.task_id
		WHERE t.component_id = ?
	`, componentID)
}

func (s *Store) ListAttachmentKeysByProject(ctx context.Context, projectID string) ([]string, error) {
	return s.listStringColumn(ctx, `
		SELECT a.storage_key
		FROM task_attachments a
		JOIN tasks t ON t.id = a.task_id
		WHERE t.project_id = ?
	`, projectID)
}

func (s *Store) listStringColumn(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	keys := make([]string, 0)
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		if k != "" {
			keys = append(keys, k)
		}
	}
	return keys, rows.Err()
}
