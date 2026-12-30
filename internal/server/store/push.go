package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"aptask/internal/protocol"
)

// PushSubscriptionRecord includes the cryptographic keys required server-side to dispatch Web Push notifications.
type PushSubscriptionRecord struct {
	ID        string
	UserID    string
	Endpoint  string
	P256DH    string
	Auth      string
	UserAgent string
	CreatedAt time.Time
}

func (r PushSubscriptionRecord) Public() protocol.PushSubscription {
	return protocol.PushSubscription{
		ID:        r.ID,
		UserID:    r.UserID,
		Endpoint:  r.Endpoint,
		UserAgent: r.UserAgent,
		CreatedAt: r.CreatedAt,
	}
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM server_settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return val, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO server_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = excluded.updated_at
	`, key, value, now)
	return err
}

func (s *Store) UpsertPushSubscription(ctx context.Context, userID, endpoint, p256dh, auth, userAgent string) (protocol.PushSubscription, error) {
	endpoint = strings.TrimSpace(endpoint)
	p256dh = strings.TrimSpace(p256dh)
	auth = strings.TrimSpace(auth)
	userAgent = strings.TrimSpace(userAgent)
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}

	now := time.Now().UTC()
	id := NewID("psh")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, user_agent, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET
			user_id = excluded.user_id,
			p256dh = excluded.p256dh,
			auth = excluded.auth,
			user_agent = excluded.user_agent
	`, id, userID, endpoint, p256dh, auth, userAgent, now)
	if err != nil {
		if isForeignKeyErr(err) {
			return protocol.PushSubscription{}, ErrNotFound
		}
		return protocol.PushSubscription{}, err
	}

	var sub protocol.PushSubscription
	err = s.db.QueryRowContext(ctx, `
		SELECT id, user_id, endpoint, user_agent, created_at
		FROM push_subscriptions
		WHERE endpoint = ?
	`, endpoint).Scan(&sub.ID, &sub.UserID, &sub.Endpoint, &sub.UserAgent, &sub.CreatedAt)
	if err != nil {
		return protocol.PushSubscription{}, err
	}
	sub.CreatedAt = sub.CreatedAt.UTC()
	return sub, nil
}

func (s *Store) ListPushSubscriptionsByUser(ctx context.Context, userID string) ([]PushSubscriptionRecord, error) {
	return s.listPushSubscriptions(ctx, `
		SELECT id, user_id, endpoint, p256dh, auth, user_agent, created_at
		FROM push_subscriptions
		WHERE user_id = ?
		ORDER BY created_at DESC
	`, userID)
}

func (s *Store) ListAllPushSubscriptions(ctx context.Context) ([]PushSubscriptionRecord, error) {
	return s.listPushSubscriptions(ctx, `
		SELECT id, user_id, endpoint, p256dh, auth, user_agent, created_at
		FROM push_subscriptions
		ORDER BY created_at DESC
	`)
}

func (s *Store) listPushSubscriptions(ctx context.Context, query string, args ...any) ([]PushSubscriptionRecord, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	subs := make([]PushSubscriptionRecord, 0)
	for rows.Next() {
		var r PushSubscriptionRecord
		if err := rows.Scan(&r.ID, &r.UserID, &r.Endpoint, &r.P256DH, &r.Auth, &r.UserAgent, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.CreatedAt = r.CreatedAt.UTC()
		subs = append(subs, r)
	}
	return subs, rows.Err()
}

func (s *Store) DeletePushSubscription(ctx context.Context, userID, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM push_subscriptions
		WHERE user_id = ? AND endpoint = ?
	`, userID, strings.TrimSpace(endpoint))
	return err
}

func (s *Store) DeletePushSubscriptionByEndpoint(ctx context.Context, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM push_subscriptions
		WHERE endpoint = ?
	`, strings.TrimSpace(endpoint))
	return err
}
