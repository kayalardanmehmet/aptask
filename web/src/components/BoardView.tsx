import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Archive,
  Clock,
  Columns3,
  ExternalLink,
  GitBranch,
  HelpCircle,
  Link2,
  List,
  Play,
  Plus,
  Search,
  X,
} from 'lucide-react';
import * as api from '../lib/api';
import { getTaskDependencyState } from '../lib/dependencies';
import { formatRelativeTime, useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type { Project, Task, TaskStatus } from '../types/api';
import {
  ComponentTag,
  getStatusDotColor,
  ModelTierBadge,
  PriorityBadge,
  RunnerBadge,
} from './ui/Badges';
import { markdownToPlainText } from './ui/Markdown';

interface BoardViewProps {
  project: Project;
  onSelectTask: (taskId: string) => void;
  onOpenCreateTask: (componentId: string | null) => void;
}

const ACTIVE_KANBAN_STATUSES: TaskStatus[] = [
  'backlog',
  'ready',
  'in_progress',
  'needs_input',
  'in_review',
];

const ATTENTION_LIST_ORDER: TaskStatus[] = [
  'needs_input',
  'in_review',
  'in_progress',
  'failed',
  'ready',
  'backlog',
  'done',
  'cancelled',
];

const DROPPABLE_STATUSES = new Set<TaskStatus>(['backlog', 'ready', 'done', 'cancelled']);

function defaultViewMode(): 'board' | 'list' {
  if (typeof window === 'undefined') return 'board';
  return window.innerWidth < 768 ? 'list' : 'board';
}

export function BoardView({ project, onSelectTask, onOpenCreateTask }: BoardViewProps) {
  const { locale, t } = useI18n();
  const { tasks, tasksLoading, workers, upsertTaskLocal, pushToast } = useAppStore();

  const [selectedComponentId, setSelectedComponentId] = useState<string | null>(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [viewMode, setViewMode] = useState<'board' | 'list'>(defaultViewMode);
  const [showArchived, setShowArchived] = useState(false);
  const [dragTaskId, setDragTaskId] = useState<string | null>(null);
  const [dropTarget, setDropTarget] = useState<TaskStatus | null>(null);
  const [queuingId, setQueuingId] = useState<string | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);

  // Reset component filter when switching projects if component doesn't exist in new project.
  useEffect(() => {
    if (selectedComponentId && !project.components.some((c) => c.id === selectedComponentId)) {
      setSelectedComponentId(null);
    }
  }, [project, selectedComponentId]);

  // Keyboard shortcuts: `/` focuses search, `n` opens new task.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const isEditable =
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable);
      if (isEditable || e.metaKey || e.ctrlKey || e.altKey) return;

      if (e.key === '/') {
        e.preventDefault();
        searchInputRef.current?.focus();
      } else if (e.key === 'n') {
        e.preventDefault();
        onOpenCreateTask(selectedComponentId);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onOpenCreateTask, selectedComponentId]);

  const componentMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const c of project.components) {
      map.set(c.id, c.name);
    }
    return map;
  }, [project.components]);

  const workerNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const w of workers) {
      map.set(w.id, w.name);
    }
    return map;
  }, [workers]);

  const tasksById = useMemo(() => {
    const map = new Map<string, Task>();
    for (const item of tasks) {
      map.set(item.id, item);
    }
    return map;
  }, [tasks]);

  // Counts per component (excluding done/cancelled unless archived shown)
  const componentCounts = useMemo(() => {
    const counts = new Map<string, number>();
    let total = 0;
    for (const task of tasks) {
      if (!showArchived && (task.status === 'done' || task.status === 'cancelled')) continue;
      total += 1;
      counts.set(task.component_id, (counts.get(task.component_id) || 0) + 1);
    }
    return { counts, total };
  }, [tasks, showArchived]);

  const filteredTasks = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return tasks.filter((task) => {
      if (!showArchived && (task.status === 'done' || task.status === 'cancelled')) {
        return false;
      }
      if (selectedComponentId && task.component_id !== selectedComponentId) {
        return false;
      }
      if (!q) return true;
      const seqStr = `#${task.seq_num}`;
      return (
        seqStr.includes(q) ||
        String(task.seq_num) === q ||
        task.title.toLowerCase().includes(q) ||
        task.description.toLowerCase().includes(q) ||
        (task.branch_name || '').toLowerCase().includes(q)
      );
    });
  }, [tasks, showArchived, selectedComponentId, searchQuery]);

  const tasksByStatus = useMemo(() => {
    const grouped = new Map<TaskStatus, Task[]>();
    for (const status of ATTENTION_LIST_ORDER) {
      grouped.set(status, []);
    }
    for (const task of filteredTasks) {
      const bucket = grouped.get(task.status);
      if (bucket) bucket.push(task);
    }
    return grouped;
  }, [filteredTasks]);

  const visibleColumns = useMemo(() => {
    const cols: TaskStatus[] = [...ACTIVE_KANBAN_STATUSES];
    if ((tasksByStatus.get('failed')?.length || 0) > 0) {
      cols.push('failed');
    }
    if (showArchived) {
      cols.push('done', 'cancelled');
    }
    return cols;
  }, [tasksByStatus, showArchived]);

  const handleQuickStatusChange = async (task: Task, nextStatus: TaskStatus) => {
    if (task.status === nextStatus) return;
    const prev = task;
    upsertTaskLocal({ ...task, status: nextStatus });
    try {
      const updated = await api.updateTask(task.id, { status: nextStatus });
      upsertTaskLocal(updated);
      pushToast(
        nextStatus === 'ready'
          ? t('taskQueuedToast', { seq: updated.seq_num })
          : t('taskUpdatedToast', { seq: updated.seq_num }),
        'success'
      );
    } catch (err) {
      upsertTaskLocal(prev);
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const handleQueueClick = async (e: React.MouseEvent, task: Task) => {
    e.stopPropagation();
    setQueuingId(task.id);
    try {
      await handleQuickStatusChange(task, 'ready');
    } finally {
      setQueuingId(null);
    }
  };

  const activeTotalCount = useMemo(
    () => tasks.filter((x) => x.status !== 'done' && x.status !== 'cancelled').length,
    [tasks]
  );

  return (
    <div className="flex flex-col h-full min-h-0">
      {/* Top Board Header */}
      <div
        className="px-4 sm:px-6 pt-4 pb-3 border-b space-y-3 shrink-0"
        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-canvas)' }}
      >
        <div className="flex flex-wrap items-center justify-between gap-2.5 sm:gap-3">
          <div className="min-w-0">
            <div className="flex items-center gap-2.5">
              <h1 className="hidden lg:block text-xl font-semibold tracking-tight truncate">
                {project.name}
              </h1>
              <span
                className="inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-medium tabular-nums"
                style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
              >
                {t('activeCount', { count: activeTotalCount })}
              </span>
            </div>
            {project.description && (
              <p className="hidden lg:block text-sm truncate mt-0.5" style={{ color: 'var(--text-muted)' }}>
                {project.description}
              </p>
            )}
          </div>

          <div className="flex items-center gap-2">
            {/* Search input */}
            <div className="relative hidden sm:block w-56 lg:w-64">
              <Search
                className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none"
                style={{ color: 'var(--text-muted)' }}
              />
              <input
                ref={searchInputRef}
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t('searchPlaceholder')}
                className="w-full rounded-xl border pl-8 pr-7 py-1.5 text-sm"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              />
              {searchQuery && (
                <button
                  type="button"
                  onClick={() => setSearchQuery('')}
                  className="absolute right-2 top-1/2 -translate-y-1/2 p-0.5"
                  style={{ color: 'var(--text-muted)' }}
                  aria-label={t('close')}
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              )}
            </div>

            {/* Archive toggle */}
            <button
              type="button"
              onClick={() => setShowArchived((v) => !v)}
              className="inline-flex items-center gap-1.5 rounded-xl border px-2.5 py-1.5 text-xs font-medium transition-colors"
              style={
                showArchived
                  ? {
                      backgroundColor: 'var(--accent-soft)',
                      borderColor: 'var(--accent-soft-border)',
                      color: 'var(--accent-text)',
                    }
                  : {
                      backgroundColor: 'var(--bg-surface)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-secondary)',
                    }
              }
            >
              <Archive className="w-3.5 h-3.5" />
              <span className="hidden md:inline">
                {showArchived ? t('hideArchived') : t('showArchived')}
              </span>
            </button>

            {/* View mode toggle */}
            <div
              className="inline-flex items-center rounded-xl border p-0.5"
              style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
            >
              <button
                type="button"
                onClick={() => setViewMode('board')}
                className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs font-medium transition-colors"
                style={
                  viewMode === 'board'
                    ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                    : { color: 'var(--text-muted)' }
                }
                aria-label={t('viewBoard')}
              >
                <Columns3 className="w-3.5 h-3.5" />
                <span className="hidden sm:inline">{t('viewBoard')}</span>
              </button>
              <button
                type="button"
                onClick={() => setViewMode('list')}
                className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs font-medium transition-colors"
                style={
                  viewMode === 'list'
                    ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                    : { color: 'var(--text-muted)' }
                }
                aria-label={t('viewList')}
              >
                <List className="w-3.5 h-3.5" />
                <span className="hidden sm:inline">{t('viewList')}</span>
              </button>
            </div>

            {/* New task CTA (desktop) */}
            <button
              type="button"
              onClick={() => onOpenCreateTask(selectedComponentId)}
              className="hidden sm:inline-flex items-center gap-1.5 rounded-xl px-3.5 py-1.5 text-sm font-medium transition-opacity hover:opacity-90"
              style={{
                backgroundColor: 'var(--accent)',
                color: 'var(--accent-fg)',
              }}
            >
              <Plus className="w-4 h-4" />
              <span>{t('newTask')}</span>
            </button>
          </div>
        </div>

        {/* Mobile Search + Component Filter Pills */}
        <div className="flex flex-col sm:flex-row sm:items-center gap-2">
          <div className="relative sm:hidden">
            <Search
              className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none"
              style={{ color: 'var(--text-muted)' }}
            />
            <input
              type="text"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder={t('searchPlaceholder')}
              className="w-full rounded-xl border pl-8 pr-7 py-1.5 text-sm"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
            {searchQuery && (
              <button
                type="button"
                onClick={() => setSearchQuery('')}
                className="absolute right-2 top-1/2 -translate-y-1/2 p-0.5"
                style={{ color: 'var(--text-muted)' }}
                aria-label={t('close')}
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>

          <div
            className="flex items-center gap-1.5 overflow-x-auto pb-0.5 -mx-1 px-1"
            role="tablist"
            aria-label={t('componentsHeading')}
          >
            <button
              type="button"
              role="tab"
              aria-selected={selectedComponentId === null}
              onClick={() => setSelectedComponentId(null)}
              className="inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium whitespace-nowrap transition-colors shrink-0"
              style={
                selectedComponentId === null
                  ? {
                      backgroundColor: 'var(--accent)',
                      borderColor: 'var(--accent)',
                      color: 'var(--accent-fg)',
                    }
                  : {
                      backgroundColor: 'var(--bg-surface)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-secondary)',
                    }
              }
            >
              <span>{t('all')}</span>
              <span className="tabular-nums opacity-80">{componentCounts.total}</span>
            </button>

            {project.components.map((comp) => {
              const active = selectedComponentId === comp.id;
              const count = componentCounts.counts.get(comp.id) || 0;
              return (
                <button
                  key={comp.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => setSelectedComponentId(active ? null : comp.id)}
                  className="inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium whitespace-nowrap transition-colors shrink-0"
                  style={
                    active
                      ? {
                          backgroundColor: 'var(--accent)',
                          borderColor: 'var(--accent)',
                          color: 'var(--accent-fg)',
                        }
                      : {
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-secondary)',
                        }
                  }
                >
                  <span>{comp.name}</span>
                  <span className="tabular-nums opacity-75">{count}</span>
                </button>
              );
            })}
          </div>
        </div>
      </div>

      {/* Main Content Area */}
      <div className="flex-1 min-h-0 overflow-auto">
        {tasksLoading && tasks.length === 0 ? (
          <div className="p-4 sm:p-6 grid grid-cols-1 md:grid-cols-3 lg:grid-cols-5 gap-4">
            {[0, 1, 2, 3, 4].map((col) => (
              <div key={col} className="space-y-2.5">
                <div className="h-5 w-24 rounded-md skeleton" />
                <div className="h-24 rounded-xl skeleton" />
                <div className="h-24 rounded-xl skeleton" />
              </div>
            ))}
          </div>
        ) : filteredTasks.length === 0 && !tasksLoading ? (
          <div className="flex flex-col items-center justify-center text-center px-6 py-20 max-w-md mx-auto">
            <h2 className="text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
              {t('emptyBoardTitle')}
            </h2>
            <p className="mt-1.5 text-sm leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
              {t('emptyBoardHint')}
            </p>
            <button
              type="button"
              onClick={() => onOpenCreateTask(selectedComponentId)}
              className="mt-5 inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium"
              style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
            >
              <Plus className="w-4 h-4" />
              <span>{t('newTask')}</span>
            </button>
          </div>
        ) : viewMode === 'board' ? (
          /* Kanban Columns */
          <div className="h-full p-4 sm:p-5 overflow-x-auto">
            <div className="flex gap-3 h-full items-start min-w-full">
              {visibleColumns.map((status) => {
                const colTasks = tasksByStatus.get(status) || [];
                const canDrop = DROPPABLE_STATUSES.has(status);
                const isDropActive = dropTarget === status && dragTaskId !== null;

                return (
                  <section
                    key={status}
                    aria-label={t(`status_${status}`)}
                    onDragOver={(e) => {
                      if (!canDrop || !dragTaskId) return;
                      e.preventDefault();
                      setDropTarget(status);
                    }}
                    onDragLeave={() => {
                      if (dropTarget === status) setDropTarget(null);
                    }}
                    onDrop={(e) => {
                      e.preventDefault();
                      const droppedId = e.dataTransfer.getData('text/plain') || dragTaskId;
                      setDropTarget(null);
                      setDragTaskId(null);
                      if (!droppedId || !canDrop) return;
                      const draggedTask = tasks.find((x) => x.id === droppedId);
                      if (draggedTask && draggedTask.status !== status) {
                        handleQuickStatusChange(draggedTask, status);
                      }
                    }}
                    className="flex-1 min-w-[216px] max-w-[310px] flex flex-col rounded-2xl border p-2.5 max-h-full transition-colors"
                    style={{
                      backgroundColor: isDropActive ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                      borderColor: isDropActive ? 'var(--accent-soft-border)' : 'var(--border-subtle)',
                    }}
                  >
                    <div className="flex items-center justify-between px-1.5 pb-2.5">
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={`w-2 h-2 rounded-full shrink-0 ${
                            status === 'in_progress' ? 'animate-pulse-soft' : ''
                          }`}
                          style={{ backgroundColor: getStatusDotColor(status) }}
                        />
                        <h2
                          className="text-xs font-semibold truncate"
                          style={{ color: 'var(--text-primary)' }}
                        >
                          {t(`status_${status}`)}
                        </h2>
                      </div>
                      <span
                        className="text-xs font-medium tabular-nums"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {colTasks.length}
                      </span>
                    </div>

                    <div className="space-y-2 overflow-y-auto pr-0.5 flex-1">
                      {colTasks.length === 0 ? (
                        <div
                          className="rounded-xl border border-dashed px-3 py-6 text-center text-xs"
                          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                        >
                          {t('emptyColumnHint')}
                        </div>
                      ) : (
                        colTasks.map((task) => {
                          const compName = componentMap.get(task.component_id);
                          const workerName = task.claimed_by_worker_id
                            ? workerNameMap.get(task.claimed_by_worker_id)
                            : task.assigned_worker_id
                              ? workerNameMap.get(task.assigned_worker_id)
                              : null;

                          return (
                            <article
                              key={task.id}
                              draggable={task.status !== 'in_progress'}
                              onDragStart={(e) => {
                                setDragTaskId(task.id);
                                e.dataTransfer.setData('text/plain', task.id);
                                e.dataTransfer.effectAllowed = 'move';
                              }}
                              onDragEnd={() => {
                                setDragTaskId(null);
                                setDropTarget(null);
                              }}
                              onClick={() => onSelectTask(task.id)}
                              role="button"
                              tabIndex={0}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault();
                                  onSelectTask(task.id);
                                }
                              }}
                              className="group rounded-xl border p-3 transition-colors text-left cursor-pointer"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                              }}
                              onMouseEnter={(e) => {
                                e.currentTarget.style.borderColor = 'var(--border-strong)';
                              }}
                              onMouseLeave={(e) => {
                                e.currentTarget.style.borderColor = 'var(--border-subtle)';
                              }}
                            >
                              {/* Row 1: #seq + Component + Priority */}
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span
                                    className="font-mono text-xs font-medium tabular-nums shrink-0"
                                    style={{ color: 'var(--text-muted)' }}
                                  >
                                    #{task.seq_num}
                                  </span>
                                  {compName && <ComponentTag name={compName} />}
                                </div>
                                <PriorityBadge priority={task.priority} showLabel={false} />
                              </div>

                              {/* Row 2: Title */}
                              <h3
                                className="mt-2 text-sm font-medium leading-snug line-clamp-2"
                                style={{ color: 'var(--text-primary)' }}
                              >
                                {task.title}
                              </h3>

                              {/* Dependency indicator badge */}
                              {(() => {
                                const dep = getTaskDependencyState(task, tasksById);
                                if (!dep.parent) return null;
                                if (dep.isParentProblem) {
                                  return (
                                    <div className="mt-2">
                                      <span
                                        className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                        style={{
                                          backgroundColor: 'var(--status-danger-bg)',
                                          borderColor: 'var(--status-danger-border)',
                                          color: 'var(--status-danger-text)',
                                        }}
                                      >
                                        <Link2 className="w-3 h-3 shrink-0" />
                                        <span>
                                          {t('dependencyBlockedProblemBadge', {
                                            seq: dep.parent.seq_num,
                                            status: t(`status_${dep.parent.status}`),
                                          })}
                                        </span>
                                      </span>
                                    </div>
                                  );
                                }
                                if (dep.isBlocked) {
                                  return (
                                    <div className="mt-2">
                                      <span
                                        className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                        style={{
                                          backgroundColor: 'var(--status-input-bg)',
                                          borderColor: 'var(--status-input-border)',
                                          color: 'var(--status-input-text)',
                                        }}
                                      >
                                        {dep.isStacked ? (
                                          <GitBranch className="w-3 h-3 shrink-0" />
                                        ) : (
                                          <Clock className="w-3 h-3 shrink-0" />
                                        )}
                                        <span>
                                          {dep.isStacked
                                            ? t('dependencyStackWaitingBadge', { seq: dep.parent.seq_num })
                                            : t('dependencyWaitingBadge', { seq: dep.parent.seq_num })}
                                        </span>
                                      </span>
                                    </div>
                                  );
                                }
                                if (dep.isStacked && task.status !== 'done' && task.status !== 'cancelled') {
                                  return (
                                    <div className="mt-2">
                                      <span
                                        className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                        style={{
                                          backgroundColor: 'var(--bg-subtle)',
                                          borderColor: 'var(--border-subtle)',
                                          color: 'var(--text-secondary)',
                                        }}
                                      >
                                        <GitBranch className="w-3 h-3 shrink-0" />
                                        <span>{t('dependencyStackedBadge', { seq: dep.parent.seq_num })}</span>
                                      </span>
                                    </div>
                                  );
                                }
                                return null;
                              })()}

                              {/* Contextual snippet if needs_input */}
                              {task.status === 'needs_input' && task.pending_question && (
                                <p
                                  className="mt-2 rounded-lg px-2 py-1.5 text-xs leading-snug flex items-start gap-1.5"
                                  style={{
                                    backgroundColor: 'var(--status-input-bg)',
                                    color: 'var(--status-input-text)',
                                  }}
                                >
                                  <HelpCircle className="w-3.5 h-3.5 shrink-0 mt-0.5" />
                                  <span className="line-clamp-2 break-words [overflow-wrap:anywhere]">
                                    {markdownToPlainText(task.pending_question)}
                                  </span>
                                </p>
                              )}

                              {/* Row 3: Footer metadata */}
                              <div className="mt-2.5 flex items-center justify-between gap-2 text-xs">
                                <div className="flex items-center gap-1.5 min-w-0">
                                  {task.model_tier && task.model_tier !== 'default' && (
                                    <ModelTierBadge tier={task.model_tier} compact />
                                  )}
                                  {task.runner_type && <RunnerBadge runner={task.runner_type} />}
                                  {task.pr_url ? (
                                    <span
                                      className="inline-flex items-center gap-0.5 font-medium shrink-0"
                                      style={{ color: 'var(--status-review-text)' }}
                                    >
                                      <ExternalLink className="w-3 h-3" />
                                      PR
                                    </span>
                                  ) : workerName ? (
                                    <span
                                      className="truncate"
                                      style={{ color: 'var(--text-muted)' }}
                                      title={workerName}
                                    >
                                      {workerName}
                                    </span>
                                  ) : task.branch_name ? (
                                    <span
                                      className="inline-flex items-center gap-0.5 font-mono text-[11px] truncate"
                                      style={{ color: 'var(--text-muted)' }}
                                      title={task.branch_name}
                                    >
                                      <GitBranch className="w-3 h-3 shrink-0" />
                                      <span className="truncate">{task.branch_name}</span>
                                    </span>
                                  ) : null}
                                </div>

                                {task.status === 'backlog' ? (
                                  <button
                                    type="button"
                                    disabled={queuingId === task.id}
                                    onClick={(e) => handleQueueClick(e, task)}
                                    className="inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 text-[11px] font-medium transition-colors shrink-0"
                                    style={{
                                      backgroundColor: 'var(--accent-soft)',
                                      borderColor: 'var(--accent-soft-border)',
                                      color: 'var(--accent-text)',
                                    }}
                                  >
                                    <Play className="w-2.5 h-2.5" />
                                    <span>{t('queueTaskAction')}</span>
                                  </button>
                                ) : (
                                  <span
                                    className="text-[11px] tabular-nums shrink-0"
                                    style={{ color: 'var(--text-muted)' }}
                                  >
                                    {formatRelativeTime(task.updated_at, locale)}
                                  </span>
                                )}
                              </div>
                            </article>
                          );
                        })
                      )}
                    </div>
                  </section>
                );
              })}
            </div>
          </div>
        ) : (
          /* Mobile & Compact Attention-First List View */
          <div className="max-w-4xl mx-auto px-4 sm:px-6 py-4 pb-24 lg:pb-8 space-y-6">
            {ATTENTION_LIST_ORDER.map((status) => {
              const items = tasksByStatus.get(status) || [];
              if (items.length === 0) return null;
              return (
                <section key={status}>
                  <div className="flex items-center justify-between mb-2 px-1">
                    <div className="flex items-center gap-2">
                      <span
                        className={`w-2 h-2 rounded-full ${
                          status === 'in_progress' ? 'animate-pulse-soft' : ''
                        }`}
                        style={{ backgroundColor: getStatusDotColor(status) }}
                      />
                      <h2 className="text-xs font-semibold" style={{ color: 'var(--text-secondary)' }}>
                        {t(`status_${status}`)}
                      </h2>
                    </div>
                    <span className="text-xs tabular-nums" style={{ color: 'var(--text-muted)' }}>
                      {items.length}
                    </span>
                  </div>

                  <div
                    className="rounded-2xl border divide-y overflow-hidden"
                    style={{
                      backgroundColor: 'var(--bg-surface)',
                      borderColor: 'var(--border-subtle)',
                    }}
                  >
                    {items.map((task) => {
                      const compName = componentMap.get(task.component_id);
                      const workerName = task.claimed_by_worker_id
                        ? workerNameMap.get(task.claimed_by_worker_id)
                        : null;

                      return (
                        <div
                          key={task.id}
                          onClick={() => onSelectTask(task.id)}
                          role="button"
                          tabIndex={0}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              onSelectTask(task.id);
                            }
                          }}
                          className="flex items-start justify-between gap-3 px-4 py-3.5 transition-colors cursor-pointer"
                          style={{ borderColor: 'var(--border-subtle)' }}
                          onMouseEnter={(e) => {
                            e.currentTarget.style.backgroundColor = 'var(--bg-subtle)';
                          }}
                          onMouseLeave={(e) => {
                            e.currentTarget.style.backgroundColor = 'transparent';
                          }}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span
                                className="font-mono text-xs font-medium tabular-nums"
                                style={{ color: 'var(--text-muted)' }}
                              >
                                #{task.seq_num}
                              </span>
                              {compName && <ComponentTag name={compName} />}
                              <PriorityBadge priority={task.priority} showLabel={false} />
                              {task.model_tier && task.model_tier !== 'default' && (
                                <ModelTierBadge tier={task.model_tier} compact />
                              )}
                              {task.runner_type && <RunnerBadge runner={task.runner_type} />}
                              {workerName && (
                                <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
                                  {workerName}
                                </span>
                              )}
                            </div>

                            <div
                              className="mt-1 text-sm font-medium leading-snug"
                              style={{ color: 'var(--text-primary)' }}
                            >
                              {task.title}
                            </div>

                            {(() => {
                              const dep = getTaskDependencyState(task, tasksById);
                              if (!dep.parent) return null;
                              if (dep.isParentProblem) {
                                return (
                                  <div className="mt-1.5">
                                    <span
                                      className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                      style={{
                                        backgroundColor: 'var(--status-danger-bg)',
                                        borderColor: 'var(--status-danger-border)',
                                        color: 'var(--status-danger-text)',
                                      }}
                                    >
                                      <Link2 className="w-3 h-3 shrink-0" />
                                      <span>
                                        {t('dependencyBlockedProblemBadge', {
                                          seq: dep.parent.seq_num,
                                          status: t(`status_${dep.parent.status}`),
                                        })}
                                      </span>
                                    </span>
                                  </div>
                                );
                              }
                              if (dep.isBlocked) {
                                return (
                                  <div className="mt-1.5">
                                    <span
                                      className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                      style={{
                                        backgroundColor: 'var(--status-input-bg)',
                                        borderColor: 'var(--status-input-border)',
                                        color: 'var(--status-input-text)',
                                      }}
                                    >
                                      {dep.isStacked ? (
                                        <GitBranch className="w-3 h-3 shrink-0" />
                                      ) : (
                                        <Clock className="w-3 h-3 shrink-0" />
                                      )}
                                      <span>
                                        {dep.isStacked
                                          ? t('dependencyStackWaitingBadge', { seq: dep.parent.seq_num })
                                          : t('dependencyWaitingBadge', { seq: dep.parent.seq_num })}
                                      </span>
                                    </span>
                                  </div>
                                );
                              }
                              if (dep.isStacked && task.status !== 'done' && task.status !== 'cancelled') {
                                return (
                                  <div className="mt-1.5">
                                    <span
                                      className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-medium"
                                      style={{
                                        backgroundColor: 'var(--bg-subtle)',
                                        borderColor: 'var(--border-subtle)',
                                        color: 'var(--text-secondary)',
                                      }}
                                    >
                                      <GitBranch className="w-3 h-3 shrink-0" />
                                      <span>{t('dependencyStackedBadge', { seq: dep.parent.seq_num })}</span>
                                    </span>
                                  </div>
                                );
                              }
                              return null;
                            })()}

                            {task.status === 'needs_input' && task.pending_question && (
                              <p
                                className="mt-1.5 text-xs leading-snug line-clamp-2 break-words [overflow-wrap:anywhere]"
                                style={{ color: 'var(--status-input-text)' }}
                              >
                                {markdownToPlainText(task.pending_question)}
                              </p>
                            )}
                          </div>

                          <div className="flex flex-col items-end justify-between gap-1.5 shrink-0">
                            <span className="text-[11px] tabular-nums" style={{ color: 'var(--text-muted)' }}>
                              {formatRelativeTime(task.updated_at, locale)}
                            </span>
                            {task.pr_url && (
                              <span
                                className="inline-flex items-center gap-0.5 rounded-full border px-2 py-0.5 text-[11px] font-medium"
                                style={{
                                  backgroundColor: 'var(--status-review-bg)',
                                  borderColor: 'var(--status-review-border)',
                                  color: 'var(--status-review-text)',
                                }}
                              >
                                <ExternalLink className="w-3 h-3" />
                                PR
                              </span>
                            )}
                            {task.status === 'backlog' && (
                              <button
                                type="button"
                                disabled={queuingId === task.id}
                                onClick={(e) => handleQueueClick(e, task)}
                                className="inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 text-[11px] font-medium"
                                style={{
                                  backgroundColor: 'var(--accent-soft)',
                                  borderColor: 'var(--accent-soft-border)',
                                  color: 'var(--accent-text)',
                                }}
                              >
                                <Play className="w-2.5 h-2.5" />
                                <span>{t('queueTaskAction')}</span>
                              </button>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </section>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
