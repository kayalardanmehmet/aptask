package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"aptask/internal/protocol"
)

type UserRecord struct {
	protocol.User
	PasswordHash string
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&count)
	return count, err
}

func (s *Store) CreateUser(ctx context.Context, email, name, passwordHash string, role protocol.UserRole) (protocol.User, error) {
	u := protocol.User{
		ID:        NewID("usr"),
		Email:     strings.ToLower(strings.TrimSpace(email)),
		Name:      strings.TrimSpace(name),
		Role:      role,
		CreatedAt: time.Now().UTC(),
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (id, email, name, password_hash, role, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.Name, passwordHash, string(u.Role), u.CreatedAt,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return protocol.User{}, ErrConflict
		}
		return protocol.User{}, err
	}
	return u, nil
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (UserRecord, error) {
	var rec UserRecord
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, password_hash, role, created_at FROM users WHERE email = ?`,
		strings.ToLower(strings.TrimSpace(email)),
	).Scan(&rec.ID, &rec.Email, &rec.Name, &rec.PasswordHash, &role, &rec.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserRecord{}, ErrNotFound
	}
	if err != nil {
		return UserRecord{}, err
	}
	rec.Role = protocol.UserRole(role)
	rec.CreatedAt = rec.CreatedAt.UTC()
	return rec, nil
}

func (s *Store) GetUserByID(ctx context.Context, id string) (protocol.User, error) {
	var u protocol.User
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, name, role, created_at FROM users WHERE id = ?`,
		id,
	).Scan(&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.User{}, ErrNotFound
	}
	if err != nil {
		return protocol.User{}, err
	}
	u.Role = protocol.UserRole(role)
	u.CreatedAt = u.CreatedAt.UTC()
	return u, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]protocol.User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, email, name, role, created_at FROM users ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]protocol.User, 0)
	for rows.Next() {
		var u protocol.User
		var role string
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.Role = protocol.UserRole(role)
		u.CreatedAt = u.CreatedAt.UTC()
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		if isForeignKeyErr(err) {
			return ErrConflict
		}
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

// Sessions

func (s *Store) CreateSession(ctx context.Context, userID string, ttl time.Duration) (string, time.Time, error) {
	rawToken := GenerateToken("apt_ses")
	tokenHash := HashToken(rawToken)
	now := time.Now().UTC()
	expiresAt := now.Add(ttl)

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		NewID("ses"), userID, tokenHash, expiresAt, now,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	return rawToken, expiresAt, nil
}

func (s *Store) GetUserBySessionToken(ctx context.Context, rawToken string) (protocol.User, error) {
	tokenHash := HashToken(rawToken)
	var u protocol.User
	var role string
	var expiresAt time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.name, u.role, u.created_at, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?
	`, tokenHash).Scan(&u.ID, &u.Email, &u.Name, &role, &u.CreatedAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.User{}, ErrNotFound
	}
	if err != nil {
		return protocol.User{}, err
	}
	if time.Now().UTC().After(expiresAt) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return protocol.User{}, ErrNotFound
	}
	u.Role = protocol.UserRole(role)
	u.CreatedAt = u.CreatedAt.UTC()
	return u, nil
}

func (s *Store) DeleteSessionByToken(ctx context.Context, rawToken string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, HashToken(rawToken))
	return err
}

// Workers & Bindings

func (s *Store) CreateWorker(ctx context.Context, ownerUserID, name, hostname string, maxConcurrency int) (protocol.Worker, string, error) {
	if maxConcurrency <= 0 {
		maxConcurrency = 1
	}
	rawToken := GenerateToken("apt_wrk")
	tokenHash := HashToken(rawToken)
	w := protocol.Worker{
		ID:             NewID("wrk"),
		Name:           strings.TrimSpace(name),
		Hostname:       strings.TrimSpace(hostname),
		OwnerUserID:    ownerUserID,
		Status:         protocol.WorkerOffline,
		MaxConcurrency: maxConcurrency,
		CreatedAt:      time.Now().UTC(),
		Bindings:       []protocol.WorkerBinding{},
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO workers (id, name, hostname, owner_user_id, token_hash, status, max_concurrency, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.Name, w.Hostname, w.OwnerUserID, tokenHash, string(w.Status), w.MaxConcurrency, w.CreatedAt,
	)
	if err != nil {
		return protocol.Worker{}, "", err
	}
	return w, rawToken, nil
}

func (s *Store) GetWorkerByToken(ctx context.Context, rawToken string) (protocol.Worker, error) {
	tokenHash := HashToken(rawToken)
	var w protocol.Worker
	var status string
	var lastSeen sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, hostname, owner_user_id, status, max_concurrency, last_seen_at, created_at
		FROM workers WHERE token_hash = ?
	`, tokenHash).Scan(&w.ID, &w.Name, &w.Hostname, &w.OwnerUserID, &status, &w.MaxConcurrency, &lastSeen, &w.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Worker{}, ErrNotFound
	}
	if err != nil {
		return protocol.Worker{}, err
	}
	w.Status = protocol.WorkerStatus(status)
	w.LastSeenAt = parseNullTime(lastSeen)
	w.CreatedAt = w.CreatedAt.UTC()
	bindings, err := s.ListWorkerBindings(ctx, w.ID)
	if err != nil {
		return protocol.Worker{}, err
	}
	w.Bindings = bindings
	return w, nil
}

func (s *Store) ListWorkers(ctx context.Context) ([]protocol.Worker, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, hostname, owner_user_id, status, max_concurrency, last_seen_at, created_at
		FROM workers ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	workers := make([]protocol.Worker, 0)
	for rows.Next() {
		var w protocol.Worker
		var status string
		var lastSeen sql.NullTime
		if err := rows.Scan(&w.ID, &w.Name, &w.Hostname, &w.OwnerUserID, &status, &w.MaxConcurrency, &lastSeen, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.Status = protocol.WorkerStatus(status)
		w.LastSeenAt = parseNullTime(lastSeen)
		w.CreatedAt = w.CreatedAt.UTC()
		w.Bindings = []protocol.WorkerBinding{}
		workers = append(workers, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range workers {
		bindings, err := s.ListWorkerBindings(ctx, workers[i].ID)
		if err != nil {
			return nil, err
		}
		workers[i].Bindings = bindings
	}
	return workers, nil
}

func (s *Store) UpdateWorker(ctx context.Context, id string, name *string, maxConcurrency *int) (protocol.Worker, error) {
	w, err := s.GetWorkerByID(ctx, id)
	if err != nil {
		return protocol.Worker{}, err
	}
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed != "" {
			w.Name = trimmed
		}
	}
	if maxConcurrency != nil {
		v := *maxConcurrency
		if v < 1 {
			v = 1
		}
		w.MaxConcurrency = v
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE workers SET name = ?, max_concurrency = ? WHERE id = ?`,
		w.Name, w.MaxConcurrency, w.ID,
	)
	if err != nil {
		return protocol.Worker{}, err
	}
	return w, nil
}

func (s *Store) DeleteWorker(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM workers WHERE id = ?`, id)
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

func (s *Store) GetWorkerByID(ctx context.Context, id string) (protocol.Worker, error) {
	var w protocol.Worker
	var status string
	var lastSeen sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, hostname, owner_user_id, status, max_concurrency, last_seen_at, created_at
		FROM workers WHERE id = ?
	`, id).Scan(&w.ID, &w.Name, &w.Hostname, &w.OwnerUserID, &status, &w.MaxConcurrency, &lastSeen, &w.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Worker{}, ErrNotFound
	}
	if err != nil {
		return protocol.Worker{}, err
	}
	w.Status = protocol.WorkerStatus(status)
	w.LastSeenAt = parseNullTime(lastSeen)
	w.CreatedAt = w.CreatedAt.UTC()
	bindings, err := s.ListWorkerBindings(ctx, w.ID)
	if err != nil {
		return protocol.Worker{}, err
	}
	w.Bindings = bindings
	return w, nil
}

func (s *Store) UpdateWorkerPresence(ctx context.Context, workerID, hostname string, status protocol.WorkerStatus) error {
	now := time.Now().UTC()
	if hostname != "" {
		_, err := s.db.ExecContext(ctx,
			`UPDATE workers SET status = ?, hostname = ?, last_seen_at = ? WHERE id = ?`,
			string(status), hostname, now, workerID,
		)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE workers SET status = ?, last_seen_at = ? WHERE id = ?`,
		string(status), now, workerID,
	)
	return err
}

// MarkAllWorkersOffline resets stale online/busy worker states on server startup.
func (s *Store) MarkAllWorkersOffline(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workers SET status = 'offline' WHERE status != 'offline'`)
	return err
}

// MarkStaleWorkersOffline transitions workers whose last_seen_at is older than staleBefore to offline.
func (s *Store) MarkStaleWorkersOffline(ctx context.Context, staleBefore time.Time) ([]protocol.Worker, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, name, hostname, owner_user_id, max_concurrency, last_seen_at, created_at
		FROM workers
		WHERE status != 'offline' AND (last_seen_at IS NULL OR last_seen_at < ?)
	`, staleBefore.UTC())
	if err != nil {
		return nil, err
	}

	var stale []protocol.Worker
	for rows.Next() {
		var w protocol.Worker
		var lastSeen sql.NullTime
		if err := rows.Scan(&w.ID, &w.Name, &w.Hostname, &w.OwnerUserID, &w.MaxConcurrency, &lastSeen, &w.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		w.Status = protocol.WorkerOffline
		w.LastSeenAt = parseNullTime(lastSeen)
		w.CreatedAt = w.CreatedAt.UTC()
		w.Bindings = []protocol.WorkerBinding{}
		stale = append(stale, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	if len(stale) == 0 {
		return nil, nil
	}

	for _, w := range stale {
		if _, err := tx.ExecContext(ctx, `UPDATE workers SET status = 'offline' WHERE id = ?`, w.ID); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return stale, nil
}

func (s *Store) UpsertWorkerBinding(ctx context.Context, workerID, componentID string, runner protocol.RunnerType, localPath string) (protocol.WorkerBinding, error) {
	now := time.Now().UTC()
	id := NewID("bnd")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO worker_bindings (id, worker_id, component_id, runner_type, local_path, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(worker_id, component_id) DO UPDATE SET
			runner_type = excluded.runner_type,
			local_path = excluded.local_path,
			updated_at = excluded.updated_at
	`, id, workerID, componentID, string(runner), strings.TrimSpace(localPath), now)
	if err != nil {
		if isForeignKeyErr(err) {
			return protocol.WorkerBinding{}, ErrNotFound
		}
		return protocol.WorkerBinding{}, err
	}

	var b protocol.WorkerBinding
	var rt string
	err = s.db.QueryRowContext(ctx, `
		SELECT id, worker_id, component_id, runner_type, local_path, updated_at
		FROM worker_bindings WHERE worker_id = ? AND component_id = ?
	`, workerID, componentID).Scan(&b.ID, &b.WorkerID, &b.ComponentID, &rt, &b.LocalPath, &b.UpdatedAt)
	if err != nil {
		return protocol.WorkerBinding{}, err
	}
	b.RunnerType = protocol.RunnerType(rt)
	b.UpdatedAt = b.UpdatedAt.UTC()
	return b, nil
}

func (s *Store) ListWorkerBindings(ctx context.Context, workerID string) ([]protocol.WorkerBinding, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, worker_id, component_id, runner_type, local_path, updated_at
		FROM worker_bindings WHERE worker_id = ? ORDER BY updated_at ASC
	`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bindings := make([]protocol.WorkerBinding, 0)
	for rows.Next() {
		var b protocol.WorkerBinding
		var rt string
		if err := rows.Scan(&b.ID, &b.WorkerID, &b.ComponentID, &rt, &b.LocalPath, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.RunnerType = protocol.RunnerType(rt)
		b.UpdatedAt = b.UpdatedAt.UTC()
		bindings = append(bindings, b)
	}
	return bindings, rows.Err()
}
