import type {
  ComponentItem,
  ConcreteModelTier,
  DependencyMode,
  ModelTier,
  Project,
  PushDispatchReport,
  PushSubscriptionItem,
  RunnerTierMap,
  RunnerType,
  Task,
  TaskAttachment,
  TaskComment,
  TaskDetail,
  TaskLog,
  TaskPriority,
  TaskStatus,
  User,
  UserRole,
  Worker,
  WorkspaceSettings,
} from '../types/api';

export class ApiError extends Error {
  status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(fn: (() => void) | null) {
  unauthorizedHandler = fn;
}

async function request<T>(path: string, init?: RequestInit, skipUnauthorized = false): Promise<T> {
  const headers: Record<string, string> = {
    ...(init?.headers as Record<string, string> | undefined),
  };
  const isFormData = typeof FormData !== 'undefined' && init?.body instanceof FormData;
  if (init?.body !== undefined && !isFormData && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }

  const res = await fetch(path, {
    credentials: 'include',
    ...init,
    headers,
  });

  if (res.status === 401 && !skipUnauthorized && unauthorizedHandler) {
    unauthorizedHandler();
  }

  let data: unknown = null;
  const contentType = res.headers.get('content-type') || '';
  if (contentType.includes('application/json')) {
    data = await res.json().catch(() => null);
  }

  if (!res.ok) {
    const msg =
      data && typeof data === 'object' && 'error' in data && typeof (data as { error: unknown }).error === 'string'
        ? (data as { error: string }).error
        : `Request failed (${res.status})`;
    throw new ApiError(res.status, msg);
  }

  return data as T;
}

// Auth
export async function getMe(): Promise<{ user: User }> {
  return request<{ user: User }>('/api/auth/me', undefined, true);
}

export async function login(email: string, password: string): Promise<{ user: User; token: string; expires_at: string }> {
  return request('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  }, true);
}

export async function logout(): Promise<{ ok: boolean }> {
  return request('/api/auth/logout', { method: 'POST' }, true);
}

// Users
export async function listUsers(): Promise<User[]> {
  const res = await request<{ users: User[] }>('/api/users');
  return res.users || [];
}

export async function createUser(input: {
  name: string;
  email: string;
  password: string;
  role: UserRole;
}): Promise<User> {
  const res = await request<{ user: User }>('/api/users', {
    method: 'POST',
    body: JSON.stringify(input),
  });
  return res.user;
}

export async function deleteUser(id: string): Promise<void> {
  await request(`/api/users/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// Workspace Settings
export async function getWorkspaceSettings(): Promise<{
  settings: WorkspaceSettings;
  defaults: WorkspaceSettings;
}> {
  return request('/api/settings');
}

export async function updateWorkspaceSettings(input: {
  default_model_tier?: ConcreteModelTier;
  runner_tiers?: Partial<Record<RunnerType, RunnerTierMap>>;
}): Promise<{
  settings: WorkspaceSettings;
  defaults: WorkspaceSettings;
}> {
  return request('/api/settings', {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
}

// Workers
export async function listWorkers(): Promise<Worker[]> {
  const res = await request<{ workers: Worker[] }>('/api/workers');
  return res.workers || [];
}

export async function createWorker(input: {
  name: string;
  hostname?: string;
  max_concurrency?: number;
}): Promise<{ worker: Worker; token: string }> {
  return request('/api/workers', {
    method: 'POST',
    body: JSON.stringify(input),
  });
}

export async function updateWorker(
  id: string,
  input: { name?: string; max_concurrency?: number }
): Promise<Worker> {
  const res = await request<{ worker: Worker }>(`/api/workers/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
  return res.worker;
}

export async function deleteWorker(id: string): Promise<void> {
  await request(`/api/workers/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// Projects & Components
export async function listProjects(): Promise<Project[]> {
  const res = await request<{ projects: Project[] }>('/api/projects');
  return res.projects || [];
}

export async function createProject(input: {
  name: string;
  slug?: string;
  description?: string;
  create_default_component?: boolean;
  components?: { name: string; slug?: string; repo_url?: string; default_branch?: string }[];
}): Promise<Project> {
  const res = await request<{ project: Project }>('/api/projects', {
    method: 'POST',
    body: JSON.stringify(input),
  });
  return res.project;
}

export async function updateProject(
  id: string,
  input: { name?: string; description?: string }
): Promise<Project> {
  const res = await request<{ project: Project }>(`/api/projects/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
  return res.project;
}

export async function deleteProject(id: string): Promise<void> {
  await request(`/api/projects/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export async function createComponent(
  projectId: string,
  input: { name: string; slug?: string; repo_url?: string; default_branch?: string }
): Promise<ComponentItem> {
  const res = await request<{ component: ComponentItem }>(
    `/api/projects/${encodeURIComponent(projectId)}/components`,
    {
      method: 'POST',
      body: JSON.stringify(input),
    }
  );
  return res.component;
}

export async function updateComponent(
  id: string,
  input: { name?: string; repo_url?: string; default_branch?: string }
): Promise<ComponentItem> {
  const res = await request<{ component: ComponentItem }>(`/api/components/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
  return res.component;
}

export async function deleteComponent(id: string): Promise<void> {
  await request(`/api/components/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// Tasks & Comments & Logs
export async function listTasks(params?: {
  project_id?: string;
  component_id?: string;
  status?: TaskStatus;
  assigned_worker_id?: string;
}): Promise<Task[]> {
  const search = new URLSearchParams();
  if (params?.project_id) search.set('project_id', params.project_id);
  if (params?.component_id) search.set('component_id', params.component_id);
  if (params?.status) search.set('status', params.status);
  if (params?.assigned_worker_id) search.set('assigned_worker_id', params.assigned_worker_id);
  const qs = search.toString();
  const res = await request<{ tasks: Task[] }>(`/api/tasks${qs ? `?${qs}` : ''}`);
  return res.tasks || [];
}

export async function createTask(input: {
  project_id: string;
  component_id: string;
  title: string;
  description?: string;
  status: 'backlog' | 'ready';
  priority: TaskPriority;
  model_tier?: ModelTier;
  depends_on_task_id?: string | null;
  dependency_mode?: DependencyMode;
  assigned_worker_id?: string | null;
}): Promise<Task> {
  const res = await request<{ task: Task }>('/api/tasks', {
    method: 'POST',
    body: JSON.stringify(input),
  });
  return res.task;
}

export async function getTaskDetail(id: string): Promise<TaskDetail> {
  return request<TaskDetail>(`/api/tasks/${encodeURIComponent(id)}`);
}

export async function updateTask(
  id: string,
  input: {
    title?: string;
    description?: string;
    component_id?: string;
    status?: TaskStatus;
    priority?: TaskPriority;
    model_tier?: ModelTier;
    depends_on_task_id?: string | null;
    clear_dependency?: boolean;
    dependency_mode?: DependencyMode;
    assigned_worker_id?: string | null;
    clear_assignee?: boolean;
  }
): Promise<Task> {
  const res = await request<{ task: Task }>(`/api/tasks/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
  return res.task;
}

export async function deleteTask(id: string): Promise<void> {
  await request(`/api/tasks/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export async function createTaskComment(
  taskId: string,
  input: { body: string; triggers_resume: boolean; attachment_ids?: string[] }
): Promise<{ comment: TaskComment; task: Task; attachments?: TaskAttachment[] }> {
  return request(`/api/tasks/${encodeURIComponent(taskId)}/comments`, {
    method: 'POST',
    body: JSON.stringify(input),
  });
}

// Attachments
export function attachmentUrl(id: string, download = false): string {
  const base = `/api/attachments/${encodeURIComponent(id)}`;
  return download ? `${base}?download=1` : base;
}

export async function uploadTaskAttachments(
  taskId: string,
  files: File[],
  commentId?: string
): Promise<TaskAttachment[]> {
  if (files.length === 0) return [];
  const form = new FormData();
  if (commentId) {
    form.append('comment_id', commentId);
  }
  for (const f of files) {
    form.append('file', f, f.name);
  }
  const res = await request<{ attachments?: TaskAttachment[]; attachment?: TaskAttachment }>(
    `/api/tasks/${encodeURIComponent(taskId)}/attachments`,
    {
      method: 'POST',
      body: form,
    }
  );
  if (res.attachments) return res.attachments;
  return res.attachment ? [res.attachment] : [];
}

export async function deleteAttachment(id: string): Promise<void> {
  await request(`/api/attachments/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// Web Push (VAPID)
export async function getVapidPublicKey(): Promise<{ public_key: string; enabled: boolean }> {
  return request('/api/push/vapid-key');
}

export async function listPushSubscriptions(): Promise<PushSubscriptionItem[]> {
  const res = await request<{ subscriptions: PushSubscriptionItem[] }>('/api/push/subscriptions');
  return res.subscriptions || [];
}

export async function savePushSubscription(input: {
  endpoint: string;
  keys: { p256dh: string; auth: string };
  user_agent?: string;
}): Promise<PushSubscriptionItem> {
  const res = await request<{ subscription: PushSubscriptionItem }>('/api/push/subscriptions', {
    method: 'POST',
    body: JSON.stringify(input),
  });
  return res.subscription;
}

export async function deletePushSubscription(endpoint: string): Promise<void> {
  await request('/api/push/subscriptions', {
    method: 'DELETE',
    body: JSON.stringify({ endpoint }),
  });
}

export async function sendTestPush(): Promise<PushDispatchReport> {
  return request<PushDispatchReport>('/api/push/test', { method: 'POST' });
}

export async function listTaskLogs(taskId: string, afterId = 0, limit = 500): Promise<TaskLog[]> {
  const qs = new URLSearchParams();
  if (afterId > 0) qs.set('after_id', String(afterId));
  if (limit > 0) qs.set('limit', String(limit));
  const res = await request<{ logs: TaskLog[] }>(
    `/api/tasks/${encodeURIComponent(taskId)}/logs?${qs.toString()}`
  );
  return res.logs || [];
}

export async function cancelTask(taskId: string): Promise<Task> {
  const res = await request<{ task: Task }>(`/api/tasks/${encodeURIComponent(taskId)}/cancel`, {
    method: 'POST',
  });
  return res.task;
}
