package protocol

import (
	"encoding/json"
	"strings"
	"time"
)

// Build metadata injected at compile time via -ldflags.
var (
	Version     = "0.1.0"
	Commit      = "none"
	BuildDate   = "unknown"
	ReleaseRepo = "" // Injected at build time (e.g. "owner/repo") for self-updates; never hardcoded.
)

// BuildInfo returns a concise human-readable version string including commit/date when set.
func BuildInfo() string {
	info := "v" + strings.TrimPrefix(strings.TrimSpace(Version), "v")
	if Commit != "" && Commit != "none" {
		short := Commit
		if len(short) > 7 {
			short = short[:7]
		}
		info += " (" + short
		if BuildDate != "" && BuildDate != "unknown" {
			info += ", " + BuildDate
		}
		info += ")"
	}
	return info
}

type UserRole string

const (
	RoleAdmin  UserRole = "admin"
	RoleMember UserRole = "member"
)

func (r UserRole) IsValid() bool {
	return r == RoleAdmin || r == RoleMember
}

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

func (s TaskStatus) IsValid() bool {
	switch s {
	case TaskStatusBacklog, TaskStatusReady, TaskStatusInProgress,
		TaskStatusNeedsInput, TaskStatusInReview, TaskStatusDone,
		TaskStatusFailed, TaskStatusCancelled:
		return true
	default:
		return false
	}
}

type TaskPriority string

const (
	PriorityLow    TaskPriority = "low"
	PriorityNormal TaskPriority = "normal"
	PriorityHigh   TaskPriority = "high"
	PriorityUrgent TaskPriority = "urgent"
)

func (p TaskPriority) IsValid() bool {
	switch p {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent:
		return true
	default:
		return false
	}
}

type DependencyMode string

const (
	DependencyModeWaitMerge   DependencyMode = "wait_merge"
	DependencyModeStackBranch DependencyMode = "stack_branch"
)

func (m DependencyMode) IsValid() bool {
	return m == DependencyModeWaitMerge || m == DependencyModeStackBranch
}

type RunnerType string

const (
	RunnerAntigravity RunnerType = "agy"
	RunnerClaude      RunnerType = "claude"
)

func (r RunnerType) IsValid() bool {
	return r == RunnerAntigravity || r == RunnerClaude
}

type ModelTier string

const (
	ModelTierDefault  ModelTier = "default"
	ModelTierFast     ModelTier = "fast"
	ModelTierBalanced ModelTier = "balanced"
	ModelTierDeep     ModelTier = "deep"
)

// IsValid reports whether t is a valid task-level model tier.
func (t ModelTier) IsValid() bool {
	switch t {
	case ModelTierDefault, ModelTierFast, ModelTierBalanced, ModelTierDeep:
		return true
	default:
		return false
	}
}

// IsConcrete reports whether t is a concrete execution tier (fast, balanced, deep).
func (t ModelTier) IsConcrete() bool {
	switch t {
	case ModelTierFast, ModelTierBalanced, ModelTierDeep:
		return true
	default:
		return false
	}
}

// IsValidEffort reports whether effort is empty (omit flag) or a supported CLI reasoning effort.
func IsValidEffort(effort string) bool {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "none", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

// TierModelSpec defines the concrete model and reasoning effort used for one runner tier.
type TierModelSpec struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// RunnerTierMap maps concrete tiers (fast, balanced, deep) to their model & effort settings.
type RunnerTierMap struct {
	Fast     TierModelSpec `json:"fast"`
	Balanced TierModelSpec `json:"balanced"`
	Deep     TierModelSpec `json:"deep"`
}

func (m RunnerTierMap) ForTier(tier ModelTier) TierModelSpec {
	switch tier {
	case ModelTierFast:
		return m.Fast
	case ModelTierDeep:
		return m.Deep
	default:
		return m.Balanced
	}
}

// WorkspaceSettings holds workspace-wide AI execution defaults persisted on the server.
type WorkspaceSettings struct {
	DefaultModelTier ModelTier                    `json:"default_model_tier"`
	RunnerTiers      map[RunnerType]RunnerTierMap `json:"runner_tiers"`
}

// DefaultWorkspaceSettings returns the built-in default workspace model & effort configuration.
func DefaultWorkspaceSettings() WorkspaceSettings {
	return WorkspaceSettings{
		DefaultModelTier: ModelTierBalanced,
		RunnerTiers: map[RunnerType]RunnerTierMap{
			RunnerAntigravity: {
				Fast:     TierModelSpec{Model: "gemini-helium", Effort: "high"},
				Balanced: TierModelSpec{Model: "gemini-4-neon", Effort: "high"},
				Deep:     TierModelSpec{Model: "gemini-4-carbon", Effort: "high"},
			},
			RunnerClaude: {
				Fast:     TierModelSpec{Model: "haiku", Effort: "high"},
				Balanced: TierModelSpec{Model: "sonnet", Effort: "high"},
				Deep:     TierModelSpec{Model: "opus", Effort: "high"},
			},
		},
	}
}

// NormalizeWorkspaceSettings fills any missing fields with built-in defaults and trims values.
func NormalizeWorkspaceSettings(in WorkspaceSettings) WorkspaceSettings {
	def := DefaultWorkspaceSettings()
	out := WorkspaceSettings{
		DefaultModelTier: in.DefaultModelTier,
		RunnerTiers:      make(map[RunnerType]RunnerTierMap, len(def.RunnerTiers)),
	}
	if !out.DefaultModelTier.IsConcrete() {
		out.DefaultModelTier = def.DefaultModelTier
	}

	mergeSpec := func(base, override TierModelSpec) TierModelSpec {
		m := strings.TrimSpace(override.Model)
		e := strings.ToLower(strings.TrimSpace(override.Effort))
		if m == "" && e == "" {
			return base
		}
		res := base
		if m != "" {
			res.Model = m
		}
		if IsValidEffort(e) {
			if m != "" || e != "" {
				res.Effort = e
			}
		}
		return res
	}

	for rt, defMap := range def.RunnerTiers {
		if in.RunnerTiers != nil {
			if custom, ok := in.RunnerTiers[rt]; ok {
				out.RunnerTiers[rt] = RunnerTierMap{
					Fast:     mergeSpec(defMap.Fast, custom.Fast),
					Balanced: mergeSpec(defMap.Balanced, custom.Balanced),
					Deep:     mergeSpec(defMap.Deep, custom.Deep),
				}
				continue
			}
		}
		out.RunnerTiers[rt] = defMap
	}
	return out
}

// Resolve maps a task's model_tier and runner type to the effective concrete tier and model/effort spec.
func (s WorkspaceSettings) Resolve(runner RunnerType, taskTier ModelTier) (ModelTier, TierModelSpec) {
	norm := NormalizeWorkspaceSettings(s)
	effective := taskTier
	if !effective.IsConcrete() {
		effective = norm.DefaultModelTier
	}
	tierMap, ok := norm.RunnerTiers[runner]
	if !ok {
		return effective, TierModelSpec{}
	}
	return effective, tierMap.ForTier(effective)
}

type WorkerStatus string

const (
	WorkerOnline  WorkerStatus = "online"
	WorkerBusy    WorkerStatus = "busy"
	WorkerOffline WorkerStatus = "offline"
)

type CommentAuthorType string

const (
	CommentAuthorUser   CommentAuthorType = "user"
	CommentAuthorAI     CommentAuthorType = "ai"
	CommentAuthorSystem CommentAuthorType = "system"
)

// WebSocket event types shared between Server, Worker CLI, and Web PWA.
const (
	EventWorkerHello     = "worker.hello"
	EventWorkerHeartbeat = "worker.heartbeat"
	EventWorkerStatus    = "worker.status_changed"
	EventWorkerConfig    = "worker.config"
	EventTaskAvailable   = "task.available"
	EventTaskCancel      = "task.cancel"
	EventTaskUpdated     = "task.updated"
	EventTaskLogBatch    = "task.log_batch"
	EventTaskLogAppended = "task.log_appended"
	EventWorktreeCleanup   = "worktree.cleanup"
	EventCommentCreated    = "comment.created"
	EventAttachmentCreated = "attachment.created"
	EventAttachmentDeleted = "attachment.deleted"
	EventSettingsUpdated   = "settings.updated"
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
	ExtraArgs      []string   `json:"extra_args,omitempty"`
	CopyFiles      []string   `json:"copy_files,omitempty"`
	SetupCommand   string     `json:"setup_command,omitempty"`
	AutoPR         bool       `json:"auto_pr"`
	TimeoutMinutes int        `json:"timeout_minutes"`
}

// Domain Models

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      UserRole  `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

type WorkerBinding struct {
	ID          string     `json:"id"`
	WorkerID    string     `json:"worker_id"`
	ComponentID string     `json:"component_id"`
	RunnerType  RunnerType `json:"runner_type"`
	LocalPath   string     `json:"local_path"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type Worker struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Hostname       string          `json:"hostname"`
	OwnerUserID    string          `json:"owner_user_id"`
	Status         WorkerStatus    `json:"status"`
	MaxConcurrency int             `json:"max_concurrency"`
	LastSeenAt     *time.Time      `json:"last_seen_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	Bindings       []WorkerBinding `json:"bindings"`
}

type Component struct {
	ID            string    `json:"id"`
	ProjectID     string    `json:"project_id"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	RepoURL       string    `json:"repo_url"`
	DefaultBranch string    `json:"default_branch"`
	CreatedAt     time.Time `json:"created_at"`
}

type Project struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Slug        string      `json:"slug"`
	Description string      `json:"description"`
	CreatedAt   time.Time   `json:"created_at"`
	Components  []Component `json:"components"`
}

type Task struct {
	ID                string         `json:"id"`
	SeqNum            int            `json:"seq_num"`
	ProjectID         string         `json:"project_id"`
	ComponentID       string         `json:"component_id"`
	Title             string         `json:"title"`
	Description       string         `json:"description"`
	Status            TaskStatus     `json:"status"`
	Priority          TaskPriority   `json:"priority"`
	ModelTier         ModelTier      `json:"model_tier"`
	DependsOnTaskID   *string        `json:"depends_on_task_id,omitempty"`
	DependencyMode    DependencyMode `json:"dependency_mode,omitempty"`
	BaseBranch        string         `json:"base_branch,omitempty"`
	CreatedBy         string         `json:"created_by"`
	AssignedWorkerID  *string        `json:"assigned_worker_id,omitempty"`
	ClaimedByWorkerID *string        `json:"claimed_by_worker_id,omitempty"`
	BranchName        string         `json:"branch_name,omitempty"`
	PRURL             string         `json:"pr_url,omitempty"`
	AISessionID       string         `json:"ai_session_id,omitempty"`
	RunnerType        string         `json:"runner_type,omitempty"`
	ResultSummary     string         `json:"result_summary,omitempty"`
	PendingQuestion   string         `json:"pending_question,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	StartedAt         *time.Time     `json:"started_at,omitempty"`
	CompletedAt       *time.Time     `json:"completed_at,omitempty"`
}

type TaskComment struct {
	ID             string            `json:"id"`
	TaskID         string            `json:"task_id"`
	AuthorType     CommentAuthorType `json:"author_type"`
	AuthorID       *string           `json:"author_id,omitempty"`
	AuthorName     string            `json:"author_name,omitempty"`
	Body           string            `json:"body"`
	TriggersResume bool              `json:"triggers_resume"`
	CreatedAt      time.Time         `json:"created_at"`
}

type TaskAttachment struct {
	ID         string    `json:"id"`
	TaskID     string    `json:"task_id"`
	CommentID  *string   `json:"comment_id,omitempty"`
	FileName   string    `json:"file_name"`
	MimeType   string    `json:"mime_type"`
	SizeBytes  int64     `json:"size_bytes"`
	StorageKey string    `json:"storage_key"`
	CreatedAt  time.Time `json:"created_at"`
}

type TaskRun struct {
	ID          string     `json:"id"`
	TaskID      string     `json:"task_id"`
	WorkerID    string     `json:"worker_id"`
	RunnerType  RunnerType `json:"runner_type"`
	ModelTier   ModelTier  `json:"model_tier,omitempty"`
	Model       string     `json:"model,omitempty"`
	Effort      string     `json:"effort,omitempty"`
	AISessionID string     `json:"ai_session_id,omitempty"`
	Status      string     `json:"status"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type TaskLog struct {
	ID        int64     `json:"id"`
	RunID     string    `json:"run_id"`
	TaskID    string    `json:"task_id"`
	Stream    string    `json:"stream"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

type TaskDetail struct {
	Task        Task             `json:"task"`
	Comments    []TaskComment    `json:"comments"`
	Attachments []TaskAttachment `json:"attachments"`
	Runs        []TaskRun        `json:"runs"`
}

type PushSubscription struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Endpoint  string    `json:"endpoint"`
	UserAgent string    `json:"user_agent"`
	CreatedAt time.Time `json:"created_at"`
}
