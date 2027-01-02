package protocol

import (
	"encoding/json"
	"time"
)

// NewWSEnvelope marshals payload into a standard WebSocket frame.
func NewWSEnvelope(eventType string, payload any) (WSEnvelope, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return WSEnvelope{}, err
		}
		raw = b
	}
	return WSEnvelope{
		Type:      eventType,
		Timestamp: time.Now().UTC(),
		Payload:   raw,
	}, nil
}

// WebSocket Payloads: Worker -> Server

type WorkerHelloPayload struct {
	Hostname      string   `json:"hostname"`
	Version       string   `json:"version"`
	ComponentIDs  []string `json:"component_ids,omitempty"`
	ActiveTaskIDs []string `json:"active_task_ids,omitempty"`
}

type WorkerHeartbeatPayload struct {
	Status        WorkerStatus `json:"status"`
	ActiveTaskIDs []string     `json:"active_task_ids,omitempty"`
}

type TaskLogEntry struct {
	Stream  string `json:"stream"` // step, stdout, stderr, system
	Content string `json:"content"`
}

type TaskLogBatchPayload struct {
	TaskID  string         `json:"task_id"`
	RunID   string         `json:"run_id"`
	Entries []TaskLogEntry `json:"entries"`
}

// WebSocket Payloads: Server -> Worker

type TaskAvailablePayload struct {
	TaskID           string  `json:"task_id"`
	ProjectID        string  `json:"project_id"`
	ComponentID      string  `json:"component_id"`
	AssignedWorkerID *string `json:"assigned_worker_id,omitempty"`
}

type TaskCancelPayload struct {
	TaskID string `json:"task_id"`
	Reason string `json:"reason,omitempty"`
}

type WorktreeCleanupPayload struct {
	TaskID      string     `json:"task_id"`
	ComponentID string     `json:"component_id"`
	BranchName  string     `json:"branch_name,omitempty"`
	Status      TaskStatus `json:"status,omitempty"`
}

type WorkerConfigPayload struct {
	MaxConcurrency int `json:"max_concurrency"`
}

// WebSocket Payloads: Server -> Web Client (PWA)

type WorkerStatusPayload struct {
	WorkerID   string       `json:"worker_id"`
	Name       string       `json:"name"`
	Hostname   string       `json:"hostname"`
	Status     WorkerStatus `json:"status"`
	LastSeenAt *time.Time   `json:"last_seen_at,omitempty"`
}

type TaskUpdatedPayload struct {
	Task Task `json:"task"`
}

type CommentCreatedPayload struct {
	TaskID  string      `json:"task_id"`
	Comment TaskComment `json:"comment"`
	Task    Task        `json:"task"`
}

type TaskLogAppendedPayload struct {
	TaskID string    `json:"task_id"`
	RunID  string    `json:"run_id"`
	Logs   []TaskLog `json:"logs"`
}

type AttachmentCreatedPayload struct {
	TaskID     string         `json:"task_id"`
	Attachment TaskAttachment `json:"attachment"`
}

type AttachmentDeletedPayload struct {
	TaskID       string `json:"task_id"`
	AttachmentID string `json:"attachment_id"`
}

type SettingsUpdatedPayload struct {
	Settings WorkspaceSettings `json:"settings"`
}

// Worker HTTP DTOs

type ClaimTaskRequest struct {
	ComponentIDs []string `json:"component_ids,omitempty"`
}

type ClaimTaskResponse struct {
	Claimed                bool             `json:"claimed"`
	Task                   *Task            `json:"task,omitempty"`
	Component              *Component       `json:"component,omitempty"`
	Run                    *TaskRun         `json:"run,omitempty"`
	Comments               []TaskComment    `json:"comments,omitempty"`
	Attachments            []TaskAttachment `json:"attachments,omitempty"`
	EffectiveModelTier     ModelTier        `json:"effective_model_tier,omitempty"`
	Model                  string           `json:"model,omitempty"`
	Effort                 string           `json:"effort,omitempty"`
	BaseBranch             string           `json:"base_branch,omitempty"`
	PreviousRunInterrupted bool             `json:"previous_run_interrupted,omitempty"`
	PreviousRunStartedAt   *time.Time       `json:"previous_run_started_at,omitempty"`
}

type WorkerTaskUpdateRequest struct {
	RunID           string      `json:"run_id,omitempty"`
	BranchName      *string     `json:"branch_name,omitempty"`
	PRURL           *string     `json:"pr_url,omitempty"`
	AISessionID     *string     `json:"ai_session_id,omitempty"`
	ModelTier       *ModelTier  `json:"model_tier,omitempty"`
	Model           *string     `json:"model,omitempty"`
	Effort          *string     `json:"effort,omitempty"`
	Status          *TaskStatus `json:"status,omitempty"`
	ResultSummary   *string     `json:"result_summary,omitempty"`
	PendingQuestion *string     `json:"pending_question,omitempty"`
	AIComment       *string     `json:"ai_comment,omitempty"`
	AttachmentIDs   []string    `json:"attachment_ids,omitempty"`
	ExitCode        *int        `json:"exit_code,omitempty"`
	RunStatus       string      `json:"run_status,omitempty"` // running, completed, needs_input, failed, cancelled
}

type WorkerTaskDetailResponse struct {
	Task      Task      `json:"task"`
	Component Component `json:"component"`
}

type CleanupTaskItem struct {
	TaskID      string     `json:"task_id"`
	ComponentID string     `json:"component_id"`
	BranchName  string     `json:"branch_name"`
	Status      TaskStatus `json:"status"`
}
