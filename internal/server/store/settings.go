package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"aptask/internal/protocol"
)

const (
	SettingDefaultModelTier = "default_model_tier"
	SettingRunnerTiers      = "runner_tiers"
)

// GetWorkspaceSettings loads persisted workspace AI settings from server_settings,
// merging cleanly with built-in defaults so every runner and tier is always populated.
func (s *Store) GetWorkspaceSettings(ctx context.Context) (protocol.WorkspaceSettings, error) {
	return loadWorkspaceSettings(ctx, s.db)
}

type settingQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func loadWorkspaceSettings(ctx context.Context, q settingQuerier) (protocol.WorkspaceSettings, error) {
	ws := protocol.DefaultWorkspaceSettings()

	var rawTier string
	err := q.QueryRowContext(ctx, `SELECT value FROM server_settings WHERE key = ?`, SettingDefaultModelTier).Scan(&rawTier)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return protocol.WorkspaceSettings{}, err
	}
	if err == nil {
		tier := protocol.ModelTier(strings.ToLower(strings.TrimSpace(rawTier)))
		if tier.IsConcrete() {
			ws.DefaultModelTier = tier
		}
	}

	var rawRunners string
	err = q.QueryRowContext(ctx, `SELECT value FROM server_settings WHERE key = ?`, SettingRunnerTiers).Scan(&rawRunners)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return protocol.WorkspaceSettings{}, err
	}
	if err == nil && strings.TrimSpace(rawRunners) != "" {
		var custom map[protocol.RunnerType]protocol.RunnerTierMap
		if unmarshalErr := json.Unmarshal([]byte(rawRunners), &custom); unmarshalErr == nil {
			ws.RunnerTiers = custom
		}
	}

	return protocol.NormalizeWorkspaceSettings(ws), nil
}

// SaveWorkspaceSettings validates and atomically persists workspace-wide AI settings.
func (s *Store) SaveWorkspaceSettings(ctx context.Context, in protocol.WorkspaceSettings) (protocol.WorkspaceSettings, error) {
	if !in.DefaultModelTier.IsConcrete() {
		return protocol.WorkspaceSettings{}, fmt.Errorf("invalid default_model_tier %q", in.DefaultModelTier)
	}
	for rt, m := range in.RunnerTiers {
		if !rt.IsValid() {
			return protocol.WorkspaceSettings{}, fmt.Errorf("invalid runner type %q", rt)
		}
		for _, spec := range []protocol.TierModelSpec{m.Fast, m.Balanced, m.Deep} {
			if !protocol.IsValidEffort(spec.Effort) {
				return protocol.WorkspaceSettings{}, fmt.Errorf("invalid effort %q", spec.Effort)
			}
		}
	}

	norm := protocol.NormalizeWorkspaceSettings(in)
	runnersJSON, err := json.Marshal(norm.RunnerTiers)
	if err != nil {
		return protocol.WorkspaceSettings{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.WorkspaceSettings{}, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	upsert := `
		INSERT INTO server_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = excluded.updated_at
	`
	if _, err := tx.ExecContext(ctx, upsert, SettingDefaultModelTier, string(norm.DefaultModelTier), now); err != nil {
		return protocol.WorkspaceSettings{}, err
	}
	if _, err := tx.ExecContext(ctx, upsert, SettingRunnerTiers, string(runnersJSON), now); err != nil {
		return protocol.WorkspaceSettings{}, err
	}

	if err := tx.Commit(); err != nil {
		return protocol.WorkspaceSettings{}, err
	}
	return norm, nil
}
