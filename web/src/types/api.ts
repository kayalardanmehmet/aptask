export type UserRole = 'admin' | 'member';

export type TaskStatus =
  | 'backlog'
  | 'ready'
  | 'in_progress'
  | 'needs_input'
  | 'in_review'
  | 'done'
  | 'failed'
  | 'cancelled';

export type TaskPriority = 'low' | 'normal' | 'high' | 'urgent';

export type DependencyMode = 'wait_merge' | 'stack_branch';

export type ModelTier = 'default' | 'fast' | 'balanced' | 'deep';
export type ConcreteModelTier = 'fast' | 'balanced' | 'deep';
export type ReasoningEffort = '' | 'none' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';

export type RunnerType = 'agy' | 'claude';

export interface TierModelSpec {
  model: string;
  effort: ReasoningEffort;
}

export interface RunnerTierMap {
  fast: TierModelSpec;
  balanced: TierModelSpec;
  deep: TierModelSpec;
}

export interface WorkspaceSettings {
  default_model_tier: ConcreteModelTier;
  runner_tiers: Record<RunnerType, RunnerTierMap>;
}

export type WorkerStatus = 'online' | 'busy' | 'offline';

export type CommentAuthorType = 'user' | 'ai' | 'system';

export interface User {
  id: string;
  email: string;
  name: string;
  role: UserRole;
  created_at: string;
}

export interface WorkerBinding {
  id: string;
  worker_id: string;
  component_id: string;
  runner_type: RunnerType;
  local_path: string;
  updated_at: string;
}

export interface Worker {
  id: string;
  name: string;
  hostname: string;
  owner_user_id: string;
  status: WorkerStatus;
  max_concurrency: number;
  last_seen_at?: string;
  created_at: string;
  bindings: WorkerBinding[];
}

export interface ComponentItem {
  id: string;
  project_id: string;
  name: string;
  slug: string;
  repo_url: string;
  default_branch: string;
  created_at: string;
}

export interface Project {
  id: string;
  name: string;
  slug: string;
  description: string;
  created_at: string;
  components: ComponentItem[];
}

export interface Task {
  id: string;
  seq_num: number;
  project_id: string;
  component_id: string;
  title: string;
  description: string;
  status: TaskStatus;
  priority: TaskPriority;
  model_tier: ModelTier;
  depends_on_task_id?: string | null;
  dependency_mode?: DependencyMode;
  base_branch?: string;
  created_by: string;
  assigned_worker_id?: string | null;
  claimed_by_worker_id?: string | null;
  branch_name?: string;
  pr_url?: string;
  ai_session_id?: string;
  runner_type?: string;
  result_summary?: string;
  pending_question?: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  completed_at?: string;
}

export interface TaskComment {
  id: string;
  task_id: string;
  author_type: CommentAuthorType;
  author_id?: string | null;
  author_name?: string;
  body: string;
  triggers_resume: boolean;
  created_at: string;
}

export interface TaskAttachment {
  id: string;
  task_id: string;
  comment_id?: string | null;
  file_name: string;
  mime_type: string;
  size_bytes: number;
  storage_key: string;
  created_at: string;
}

export interface TaskRun {
  id: string;
  task_id: string;
  worker_id: string;
  runner_type: RunnerType;
  model_tier?: ConcreteModelTier | '';
  model?: string;
  effort?: string;
  ai_session_id?: string;
  status: string;
  exit_code?: number | null;
  started_at: string;
  finished_at?: string;
}

export interface TaskLog {
  id: number;
  run_id: string;
  task_id: string;
  stream: string; // step | stdout | stderr | system
  content: string;
  created_at: string;
}

export interface TaskDetail {
  task: Task;
  comments: TaskComment[];
  attachments: TaskAttachment[];
  runs: TaskRun[];
}

export interface WorkerStatusEventPayload {
  worker_id: string;
  name: string;
  hostname: string;
  status: WorkerStatus;
  last_seen_at?: string;
}

export interface TaskUpdatedEventPayload {
  task: Task;
}

export interface CommentCreatedEventPayload {
  task_id: string;
  comment: TaskComment;
  task: Task;
}

export interface TaskLogAppendedEventPayload {
  task_id: string;
  run_id: string;
  logs: TaskLog[];
}

export interface AttachmentCreatedEventPayload {
  task_id: string;
  attachment: TaskAttachment;
}

export interface AttachmentDeletedEventPayload {
  task_id: string;
  attachment_id: string;
}

export interface SettingsUpdatedEventPayload {
  settings: WorkspaceSettings;
}

export interface PushSubscriptionItem {
  id: string;
  user_id: string;
  endpoint: string;
  user_agent: string;
  created_at: string;
}

export interface PushDispatchReport {
  attempted: number;
  sent: number;
  removed: number;
  failed: number;
}

export interface WSEnvelope<T = unknown> {
  type:
    | 'task.updated'
    | 'comment.created'
    | 'task.log_appended'
    | 'worker.status_changed'
    | 'attachment.created'
    | 'attachment.deleted'
    | 'settings.updated'
    | string;
  timestamp: string;
  payload?: T;
}
