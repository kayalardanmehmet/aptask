package worktree

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"aptask/internal/protocol"
)

const sessionMetadataRelPath = ".aptask/session.json"

// SessionMetadata is persisted inside <worktree>/.aptask/session.json (excluded from git)
// so `aptask attach` can resume sessions even when the server is unreachable.
type SessionMetadata struct {
	TaskID      string              `json:"task_id"`
	TaskSeq     int                 `json:"task_seq,omitempty"`
	TaskTitle   string              `json:"task_title,omitempty"`
	ComponentID string              `json:"component_id,omitempty"`
	Runner      protocol.RunnerType `json:"runner,omitempty"`
	AISessionID string              `json:"ai_session_id,omitempty"`
	BranchName  string              `json:"branch_name,omitempty"`
	UpdatedAt   time.Time           `json:"updated_at"`
}

func SaveSessionMetadata(worktreePath string, meta SessionMetadata) error {
	meta.UpdatedAt = time.Now().UTC()
	fullPath := filepath.Join(worktreePath, sessionMetadataRelPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fullPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, fullPath)
}

func LoadSessionMetadata(worktreePath string) (SessionMetadata, error) {
	fullPath := filepath.Join(worktreePath, sessionMetadataRelPath)
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return SessionMetadata{}, err
	}
	var meta SessionMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return SessionMetadata{}, err
	}
	return meta, nil
}
