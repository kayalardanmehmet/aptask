import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import * as api from '../lib/api';
import { detachCurrentPushOnLogout, syncExistingPushSubscription } from '../lib/push';
import { ClientWebSocket, type WSConnectionState } from '../lib/ws';
import type {
  AttachmentCreatedEventPayload,
  AttachmentDeletedEventPayload,
  CommentCreatedEventPayload,
  Project,
  SettingsUpdatedEventPayload,
  Task,
  TaskDetail,
  TaskLog,
  TaskLogAppendedEventPayload,
  TaskUpdatedEventPayload,
  User,
  Worker,
  WorkerStatusEventPayload,
  WorkspaceSettings,
  WSEnvelope,
} from '../types/api';

const FALLBACK_WORKSPACE_SETTINGS: WorkspaceSettings = {
  default_model_tier: 'balanced',
  runner_tiers: {
    agy: {
      fast: { model: 'gemini-helium', effort: 'high' },
      balanced: { model: 'gemini-4-neon', effort: 'high' },
      deep: { model: 'gemini-4-carbon', effort: 'high' },
    },
    claude: {
      fast: { model: 'haiku', effort: 'high' },
      balanced: { model: 'sonnet', effort: 'high' },
      deep: { model: 'opus', effort: 'high' },
    },
  },
};

export interface ToastItem {
  id: string;
  tone: 'info' | 'success' | 'error';
  message: string;
}

interface AppStoreValue {
  user: User | null;
  authLoading: boolean;
  workspaceLoading: boolean;
  wsState: WSConnectionState;
  projects: Project[];
  activeProjectId: string | null;
  setActiveProjectId: (id: string | null) => void;
  tasks: Task[];
  tasksLoading: boolean;
  workers: Worker[];
  users: User[];
  workspaceSettings: WorkspaceSettings;
  workspaceSettingDefaults: WorkspaceSettings;

  openTaskId: string | null;
  openTaskDetail: TaskDetail | null;
  openTaskLoading: boolean;
  openTaskLogs: TaskLog[];
  openTaskLogsLoading: boolean;
  openTask: (taskId: string | null) => void;
  refreshOpenTask: () => Promise<void>;

  toasts: ToastItem[];
  pushToast: (message: string, tone?: ToastItem['tone']) => void;
  dismissToast: (id: string) => void;

  signIn: (email: string, password: string) => Promise<void>;
  signOut: () => Promise<void>;
  refreshing: boolean;
  refreshAll: (opts?: { reconnectWS?: boolean; silent?: boolean }) => Promise<void>;
  refreshProjects: () => Promise<Project[]>;
  refreshTasks: (projectId?: string | null) => Promise<void>;
  refreshWorkers: () => Promise<void>;
  refreshUsers: () => Promise<void>;
  refreshWorkspaceSettings: () => Promise<void>;
  setWorkspaceSettingsLocal: (settings: WorkspaceSettings) => void;
  upsertTaskLocal: (task: Task) => void;
  removeTaskLocal: (taskId: string) => void;
}

const AppStoreContext = createContext<AppStoreValue | null>(null);

const LAST_PROJECT_KEY = 'aptask_last_project';

function upsertById<T extends { id: string }>(list: T[], item: T, prepend = false): T[] {
  const idx = list.findIndex((x) => x.id === item.id);
  if (idx === -1) {
    return prepend ? [item, ...list] : [...list, item];
  }
  const next = list.slice();
  next[idx] = item;
  return next;
}

function mergeLogs(existing: TaskLog[], incoming: TaskLog[]): TaskLog[] {
  if (incoming.length === 0) return existing;
  const seen = new Set(existing.map((l) => l.id));
  const added = incoming.filter((l) => !seen.has(l.id));
  if (added.length === 0) return existing;
  return [...existing, ...added].sort((a, b) => a.id - b.id);
}

export function AppStoreProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null);
  const [authLoading, setAuthLoading] = useState(true);
  const [workspaceLoading, setWorkspaceLoading] = useState(false);
  const [wsState, setWsState] = useState<WSConnectionState>('disconnected');

  const [projects, setProjects] = useState<Project[]>([]);
  const [activeProjectId, setActiveProjectIdState] = useState<string | null>(() => {
    try {
      return localStorage.getItem(LAST_PROJECT_KEY);
    } catch {
      return null;
    }
  });
  const [tasks, setTasks] = useState<Task[]>([]);
  const [tasksLoading, setTasksLoading] = useState(false);
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [workspaceSettings, setWorkspaceSettings] = useState<WorkspaceSettings>(
    FALLBACK_WORKSPACE_SETTINGS
  );
  const [workspaceSettingDefaults, setWorkspaceSettingDefaults] = useState<WorkspaceSettings>(
    FALLBACK_WORKSPACE_SETTINGS
  );

  const [openTaskId, setOpenTaskId] = useState<string | null>(null);
  const [openTaskDetail, setOpenTaskDetail] = useState<TaskDetail | null>(null);
  const [openTaskLoading, setOpenTaskLoading] = useState(false);
  const [openTaskLogs, setOpenTaskLogs] = useState<TaskLog[]>([]);
  const [openTaskLogsLoading, setOpenTaskLogsLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const activeProjectIdRef = useRef<string | null>(activeProjectId);
  activeProjectIdRef.current = activeProjectId;
  const openTaskIdRef = useRef<string | null>(openTaskId);
  openTaskIdRef.current = openTaskId;
  const lastLogIdRef = useRef<number>(0);
  const wsClientRef = useRef<ClientWebSocket | null>(null);
  const refreshInFlightRef = useRef<Promise<void> | null>(null);

  const pushToast = useCallback((message: string, tone: ToastItem['tone'] = 'info') => {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    setToasts((prev) => [...prev.slice(-3), { id, tone, message }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 4200);
  }, []);

  const dismissToast = useCallback((id: string) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const setActiveProjectId = useCallback((id: string | null) => {
    setActiveProjectIdState(id);
    try {
      if (id) localStorage.setItem(LAST_PROJECT_KEY, id);
      else localStorage.removeItem(LAST_PROJECT_KEY);
    } catch {
      // Ignore storage failures.
    }
  }, []);

  const refreshProjects = useCallback(async () => {
    const list = await api.listProjects();
    setProjects(list);
    setActiveProjectIdState((curr) => {
      if (curr && list.some((p) => p.id === curr)) return curr;
      const fallback = list[0]?.id ?? null;
      try {
        if (fallback) localStorage.setItem(LAST_PROJECT_KEY, fallback);
      } catch {
        // Ignore storage failures.
      }
      return fallback;
    });
    return list;
  }, []);

  const refreshWorkers = useCallback(async () => {
    const list = await api.listWorkers();
    setWorkers(list);
  }, []);

  const refreshUsers = useCallback(async () => {
    const list = await api.listUsers();
    setUsers(list);
  }, []);

  const refreshWorkspaceSettings = useCallback(async () => {
    const res = await api.getWorkspaceSettings();
    if (res.settings) setWorkspaceSettings(res.settings);
    if (res.defaults) setWorkspaceSettingDefaults(res.defaults);
  }, []);

  const setWorkspaceSettingsLocal = useCallback((settings: WorkspaceSettings) => {
    setWorkspaceSettings(settings);
  }, []);

  const refreshTasks = useCallback(async (projectId?: string | null) => {
    const targetProjectId = projectId !== undefined ? projectId : activeProjectIdRef.current;
    if (!targetProjectId) {
      setTasks([]);
      return;
    }
    setTasksLoading(true);
    try {
      const list = await api.listTasks({ project_id: targetProjectId });
      setTasks(list);
    } finally {
      setTasksLoading(false);
    }
  }, []);

  const loadOpenTask = useCallback(async (taskId: string, incrementalLogs = false) => {
    if (!incrementalLogs) {
      setOpenTaskLoading(true);
      setOpenTaskLogsLoading(true);
      lastLogIdRef.current = 0;
    }
    try {
      const [detail, logs] = await Promise.all([
        api.getTaskDetail(taskId),
        api.listTaskLogs(taskId, incrementalLogs ? lastLogIdRef.current : 0, 1000),
      ]);
      if (openTaskIdRef.current !== taskId) return;
      setOpenTaskDetail(detail);
      setOpenTaskLogs((prev) => {
        const merged = incrementalLogs ? mergeLogs(prev, logs) : logs;
        lastLogIdRef.current = merged.length > 0 ? merged[merged.length - 1].id : 0;
        return merged;
      });
    } finally {
      if (openTaskIdRef.current === taskId) {
        setOpenTaskLoading(false);
        setOpenTaskLogsLoading(false);
      }
    }
  }, []);

  const openTask = useCallback((taskId: string | null) => {
    setOpenTaskId(taskId);
    if (!taskId) {
      setOpenTaskDetail(null);
      setOpenTaskLogs([]);
      lastLogIdRef.current = 0;
    }
  }, []);

  const refreshOpenTask = useCallback(async () => {
    if (openTaskIdRef.current) {
      await loadOpenTask(openTaskIdRef.current, true);
    }
  }, [loadOpenTask]);

  const refreshAll = useCallback(
    async (opts?: { reconnectWS?: boolean; silent?: boolean }) => {
      if (refreshInFlightRef.current) {
        return refreshInFlightRef.current;
      }

      const silent = opts?.silent ?? false;
      const reconnectWS = opts?.reconnectWS ?? !silent;

      const run = (async () => {
        const startedAt = Date.now();
        if (!silent) {
          setRefreshing(true);
        }
        try {
          if (reconnectWS) {
            wsClientRef.current?.reconnect(true);
          }

          const jobs: Promise<unknown>[] = [
            refreshProjects(),
            refreshWorkers(),
            refreshUsers(),
            refreshWorkspaceSettings(),
          ];
          if (activeProjectIdRef.current) {
            jobs.push(refreshTasks(activeProjectIdRef.current));
          }
          if (openTaskIdRef.current) {
            jobs.push(loadOpenTask(openTaskIdRef.current, true));
          }

          await Promise.allSettled(jobs);
        } finally {
          if (!silent) {
            const elapsed = Date.now() - startedAt;
            if (elapsed < 350) {
              await new Promise((resolve) => window.setTimeout(resolve, 350 - elapsed));
            }
            setRefreshing(false);
          }
          refreshInFlightRef.current = null;
        }
      })();

      refreshInFlightRef.current = run;
      return run;
    },
    [refreshProjects, refreshWorkers, refreshUsers, refreshWorkspaceSettings, refreshTasks, loadOpenTask]
  );

  // Fetch open task detail & logs whenever openTaskId changes.
  useEffect(() => {
    if (!user || !openTaskId) return;
    loadOpenTask(openTaskId, false).catch(() => {
      // Errors handled silently or via UI state.
    });
  }, [user, openTaskId, loadOpenTask]);

  // Hydrate initial session.
  useEffect(() => {
    let active = true;
    api.setUnauthorizedHandler(() => {
      setUser(null);
      setProjects([]);
      setTasks([]);
      setWorkers([]);
      setUsers([]);
      setOpenTaskId(null);
      setOpenTaskDetail(null);
      setOpenTaskLogs([]);
    });

    api
      .getMe()
      .then((res) => {
        if (active) setUser(res.user);
      })
      .catch(() => {
        if (active) setUser(null);
      })
      .finally(() => {
        if (active) setAuthLoading(false);
      });

    return () => {
      active = false;
      api.setUnauthorizedHandler(null);
    };
  }, []);

  // Load workspace data when authenticated.
  useEffect(() => {
    if (!user) return;
    let active = true;
    setWorkspaceLoading(true);
    Promise.all([refreshProjects(), refreshWorkers(), refreshUsers(), refreshWorkspaceSettings()])
      .catch(() => {
        // Individual endpoints handle errors on retry.
      })
      .finally(() => {
        if (active) setWorkspaceLoading(false);
      });
    syncExistingPushSubscription().catch(() => {});
    return () => {
      active = false;
    };
  }, [user, refreshProjects, refreshWorkers, refreshUsers, refreshWorkspaceSettings]);

  // Load project tasks when active project changes.
  useEffect(() => {
    if (!user) return;
    if (!activeProjectId) {
      setTasks([]);
      return;
    }
    refreshTasks(activeProjectId).catch(() => {});
  }, [user, activeProjectId, refreshTasks]);

  // Manage live WebSocket channel.
  useEffect(() => {
    if (!user) {
      setWsState('disconnected');
      return;
    }

    const handleEvent = (env: WSEnvelope) => {
      switch (env.type) {
        case 'task.updated': {
          const payload = env.payload as TaskUpdatedEventPayload | undefined;
          if (!payload?.task) return;
          const updated = payload.task;
          if (updated.project_id === activeProjectIdRef.current) {
            setTasks((prev) => upsertById(prev, updated, true));
          }
          if (openTaskIdRef.current === updated.id) {
            setOpenTaskDetail((prev) => (prev ? { ...prev, task: updated } : prev));
            // Also refresh runs when status changes so runs list stays current.
            api.getTaskDetail(updated.id).then((detail) => {
              if (openTaskIdRef.current === updated.id) {
                setOpenTaskDetail(detail);
              }
            }).catch(() => {});
          }
          break;
        }
        case 'comment.created': {
          const payload = env.payload as CommentCreatedEventPayload | undefined;
          if (!payload?.comment || !payload?.task) return;
          if (payload.task.project_id === activeProjectIdRef.current) {
            setTasks((prev) => upsertById(prev, payload.task, true));
          }
          if (openTaskIdRef.current === payload.task_id) {
            setOpenTaskDetail((prev) => {
              if (!prev) return prev;
              return {
                ...prev,
                task: payload.task,
                comments: upsertById(prev.comments, payload.comment),
              };
            });
          }
          break;
        }
        case 'task.log_appended': {
          const payload = env.payload as TaskLogAppendedEventPayload | undefined;
          if (!payload?.logs || payload.task_id !== openTaskIdRef.current) return;
          setOpenTaskLogs((prev) => {
            const merged = mergeLogs(prev, payload.logs);
            if (merged.length > 0) {
              lastLogIdRef.current = merged[merged.length - 1].id;
            }
            return merged;
          });
          break;
        }
        case 'attachment.created': {
          const payload = env.payload as AttachmentCreatedEventPayload | undefined;
          if (!payload?.attachment || payload.task_id !== openTaskIdRef.current) return;
          setOpenTaskDetail((prev) => {
            if (!prev) return prev;
            return {
              ...prev,
              attachments: upsertById(prev.attachments, payload.attachment),
            };
          });
          break;
        }
        case 'attachment.deleted': {
          const payload = env.payload as AttachmentDeletedEventPayload | undefined;
          if (!payload?.attachment_id || payload.task_id !== openTaskIdRef.current) return;
          setOpenTaskDetail((prev) => {
            if (!prev) return prev;
            return {
              ...prev,
              attachments: prev.attachments.filter((a) => a.id !== payload.attachment_id),
            };
          });
          break;
        }
        case 'settings.updated': {
          const payload = env.payload as SettingsUpdatedEventPayload | undefined;
          if (!payload?.settings) return;
          setWorkspaceSettings(payload.settings);
          break;
        }
        case 'worker.status_changed': {
          const payload = env.payload as WorkerStatusEventPayload | undefined;
          if (!payload?.worker_id) return;
          let found = false;
          setWorkers((prev) => {
            const next = prev.map((w) => {
              if (w.id !== payload.worker_id) return w;
              found = true;
              return {
                ...w,
                name: payload.name || w.name,
                hostname: payload.hostname || w.hostname,
                status: payload.status,
                last_seen_at: payload.last_seen_at ?? w.last_seen_at,
              };
            });
            return next;
          });
          // Re-fetch full workers list so new bindings or newly created workers appear immediately.
          if (!found) {
            refreshWorkers().catch(() => {});
          } else {
            // Refresh bindings quietly on online/busy transitions.
            refreshWorkers().catch(() => {});
          }
          break;
        }
      }
    };

    const client = new ClientWebSocket({
      onEvent: handleEvent,
      onStateChange: setWsState,
      onReconnect: () => {
        refreshAll({ reconnectWS: false, silent: true }).catch(() => {});
      },
      onWake: () => {
        refreshAll({ reconnectWS: false, silent: true }).catch(() => {});
      },
    });
    wsClientRef.current = client;
    client.start();
    return () => {
      if (wsClientRef.current === client) {
        wsClientRef.current = null;
      }
      client.stop();
    };
  }, [user, refreshWorkers, refreshAll]);

  const signIn = useCallback(async (email: string, password: string) => {
    const res = await api.login(email, password);
    setUser(res.user);
  }, []);

  const signOut = useCallback(async () => {
    try {
      await detachCurrentPushOnLogout();
      await api.logout();
    } catch {
      // Clear local session regardless of network response.
    }
    setUser(null);
    setProjects([]);
    setTasks([]);
    setWorkers([]);
    setUsers([]);
    setOpenTaskId(null);
    setOpenTaskDetail(null);
    setOpenTaskLogs([]);
  }, []);

  const upsertTaskLocal = useCallback((task: Task) => {
    if (task.project_id === activeProjectIdRef.current) {
      setTasks((prev) => upsertById(prev, task, true));
    }
    if (openTaskIdRef.current === task.id) {
      setOpenTaskDetail((prev) => (prev ? { ...prev, task } : prev));
    }
  }, []);

  const removeTaskLocal = useCallback((taskId: string) => {
    setTasks((prev) => prev.filter((t) => t.id !== taskId));
    if (openTaskIdRef.current === taskId) {
      setOpenTaskId(null);
      setOpenTaskDetail(null);
      setOpenTaskLogs([]);
    }
  }, []);

  return (
    <AppStoreContext.Provider
      value={{
        user,
        authLoading,
        workspaceLoading,
        wsState,
        projects,
        activeProjectId,
        setActiveProjectId,
        tasks,
        tasksLoading,
        workers,
        users,
        workspaceSettings,
        workspaceSettingDefaults,
        openTaskId,
        openTaskDetail,
        openTaskLoading,
        openTaskLogs,
        openTaskLogsLoading,
        openTask,
        refreshOpenTask,
        toasts,
        pushToast,
        dismissToast,
        signIn,
        signOut,
        refreshing,
        refreshAll,
        refreshProjects,
        refreshTasks,
        refreshWorkers,
        refreshUsers,
        refreshWorkspaceSettings,
        setWorkspaceSettingsLocal,
        upsertTaskLocal,
        removeTaskLocal,
      }}
    >
      {children}
    </AppStoreContext.Provider>
  );
}

export function useAppStore() {
  const ctx = useContext(AppStoreContext);
  if (!ctx) throw new Error('useAppStore must be used inside AppStoreProvider');
  return ctx;
}
