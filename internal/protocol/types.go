package protocol

import (
	"encoding/json"
	"time"
)

// Version is the protocol and build version shared across server and CLI.
const Version = "0.1.0"

type TaskStatus string

const (
	TaskStatusBacklog    TaskStatus = "backlog"
	TaskStatusReady      TaskStatus = "ready"
	TaskStatusInProgress TaskStatus = "in_progress"
	TaskStatusNeedsInput TaskStatus = "needs_input"
	TaskStatusInReview   TaskStatus = "in_review"
	TaskStatusDone       TaskStatus = "done"
	TaskStatusFailed     TaskStatus = "failed"
	TaskStatusCancelled  TaskStatus = "cancelled"
)

type TaskPriority string

const (
	PriorityLow    TaskPriority = "low"
	PriorityNormal TaskPriority = "normal"
	PriorityHigh   TaskPriority = "high"
	PriorityUrgent TaskPriority = "urgent"
)

type RunnerType string

const (
	RunnerAntigravity RunnerType = "agy"
	RunnerClaude      RunnerType = "claude"
)

type WorkerStatus string

const (
	WorkerOnline  WorkerStatus = "online"
	WorkerBusy    WorkerStatus = "busy"
	WorkerOffline WorkerStatus = "offline"
)

// WebSocket event types shared between Server, Worker CLI, and Web PWA.
const (
	EventWorkerHello       = "worker.hello"
	EventWorkerHeartbeat   = "worker.heartbeat"
	EventWorkerStatus      = "worker.status_changed"
	EventTaskAvailable     = "task.available"
	EventTaskCancel        = "task.cancel"
	EventTaskUpdated       = "task.updated"
	EventTaskLogBatch      = "task.log_batch"
	EventTaskLogAppended   = "task.log_appended"
	EventWorktreeCleanup   = "worktree.cleanup"
	EventCommentCreated    = "comment.created"
)

// WSEnvelope is the standard frame sent over both worker and web client WebSockets.
type WSEnvelope struct {
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// RepoBindingConfig represents a local repository binding (.aptask.json).
type RepoBindingConfig struct {
	ComponentID    string     `json:"component_id"`
	Runner         RunnerType `json:"runner"`
	Model          string     `json:"model,omitempty"`
	ExtraArgs      []string   `json:"extra_args,omitempty"`
	BaseBranch     string     `json:"base_branch"`
	CopyFiles      []string   `json:"copy_files,omitempty"`
	SetupCommand   string     `json:"setup_command,omitempty"`
	AutoPR         bool       `json:"auto_pr"`
	TimeoutMinutes int        `json:"timeout_minutes"`
}
