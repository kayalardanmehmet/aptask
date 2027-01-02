import { useEffect, useMemo, useRef, useState, type ClipboardEvent } from 'react';
import {
  AlertCircle,
  ArrowDown,
  Bot,
  CheckCircle2,
  Clock,
  ExternalLink,
  GitBranch,
  HelpCircle,
  Link2,
  MessageSquare,
  Paperclip,
  Play,
  RefreshCw,
  RotateCcw,
  Send,
  Square,
  Terminal,
  User as UserIcon,
  X,
} from 'lucide-react';
import * as api from '../lib/api';
import { getEligibleParentTasks, getTaskDependencyState } from '../lib/dependencies';
import { getExternalLinkProps } from '../lib/externalLink';
import { formatDateTime, formatRelativeTime, formatTimeShort, useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type {
  DependencyMode,
  ModelTier,
  Project,
  Task,
  TaskAttachment,
  TaskPriority,
  TaskStatus,
} from '../types/api';
import { AttachmentGallery } from './ui/AttachmentGallery';
import {
  AttachmentPicker,
  extractFilesFromClipboard,
  MAX_ATTACHMENT_BYTES,
} from './ui/AttachmentPicker';
import { ComponentTag, ModelTierBadge, RunnerBadge, StatusBadge } from './ui/Badges';
import { ConfirmInline } from './ui/ConfirmInline';
import { CopyButton } from './ui/CopyButton';
import { Markdown, markdownToPlainText } from './ui/Markdown';

interface TaskDetailDrawerProps {
  project: Project | null;
  onClose: () => void;
  onSelectTask?: (taskId: string) => void;
}

type DetailTab = 'overview' | 'logs' | 'runs';
type LogStreamFilter = 'all' | 'step' | 'stdout' | 'stderr';

const ALL_STATUSES: TaskStatus[] = [
  'backlog',
  'ready',
  'in_progress',
  'needs_input',
  'in_review',
  'done',
  'failed',
  'cancelled',
];

const ALL_PRIORITIES: TaskPriority[] = ['low', 'normal', 'high', 'urgent'];
const ALL_MODEL_TIERS: ModelTier[] = ['default', 'fast', 'balanced', 'deep'];

export function TaskDetailDrawer({ project, onClose, onSelectTask }: TaskDetailDrawerProps) {
  const { locale, t } = useI18n();
  const {
    tasks,
    openTaskId,
    openTaskDetail,
    openTaskLoading,
    openTaskLogs,
    openTaskLogsLoading,
    workers,
    workspaceSettings,
    upsertTaskLocal,
    removeTaskLocal,
    refreshOpenTask,
    refreshing,
    refreshAll,
    pushToast,
  } = useAppStore();

  const [activeTab, setActiveTab] = useState<DetailTab>('overview');
  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState('');
  const [editingDesc, setEditingDesc] = useState(false);
  const [descDraft, setDescDraft] = useState('');
  const [savingMeta, setSavingMeta] = useState(false);
  const [stopping, setStopping] = useState(false);

  const [commentBody, setCommentBody] = useState('');
  const [commentFiles, setCommentFiles] = useState<File[]>([]);
  const [postingComment, setPostingComment] = useState(false);
  const [uploadingTaskFiles, setUploadingTaskFiles] = useState(false);
  const [highlightedCommentId, setHighlightedCommentId] = useState<string | null>(null);
  const commentBoxRef = useRef<HTMLTextAreaElement | null>(null);
  const commentRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const highlightTimerRef = useRef<number | null>(null);

  const [logFilter, setLogFilter] = useState<LogStreamFilter>('all');
  const [stickToBottom, setStickToBottom] = useState(true);
  const drawerBodyRef = useRef<HTMLDivElement | null>(null);
  const logsEndRef = useRef<HTMLDivElement | null>(null);
  const logsScrollRef = useRef<HTMLDivElement | null>(null);

  const task = openTaskDetail?.task ?? null;
  const comments = openTaskDetail?.comments ?? [];
  const attachments = openTaskDetail?.attachments ?? [];
  const runs = openTaskDetail?.runs ?? [];

  const taskAttachments = useMemo(
    () => attachments.filter((a) => !a.comment_id),
    [attachments]
  );

  const attachmentsByComment = useMemo(() => {
    const m = new Map<string, TaskAttachment[]>();
    for (const att of attachments) {
      if (!att.comment_id) continue;
      const list = m.get(att.comment_id);
      if (list) list.push(att);
      else m.set(att.comment_id, [att]);
    }
    return m;
  }, [attachments]);

  const latestReviewComment = useMemo(() => {
    for (let i = comments.length - 1; i >= 0; i -= 1) {
      if (comments[i].author_type === 'ai') return comments[i];
    }
    return comments.length > 0 ? comments[comments.length - 1] : null;
  }, [comments]);

  const reviewSummaryPreview = useMemo(() => {
    if (!task?.result_summary) return '';
    return markdownToPlainText(task.result_summary);
  }, [task?.result_summary]);

  const pendingQuestionPreview = useMemo(() => {
    if (!task?.pending_question) return '';
    return markdownToPlainText(task.pending_question);
  }, [task?.pending_question]);

  // Reset local editor states when switching tasks.
  useEffect(() => {
    setEditingTitle(false);
    setEditingDesc(false);
    setCommentBody('');
    setCommentFiles([]);
    setHighlightedCommentId(null);
    setLogFilter('all');
    setStickToBottom(true);
    setActiveTab('overview');
  }, [openTaskId]);

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !editingTitle && !editingDesc) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose, editingTitle, editingDesc]);

  // Reset outer drawer scroll position when switching tabs or tasks so switching from a scrolled
  // Overview tab to the overflow-hidden Live Logs tab never traps a stale scrollTop offset.
  useEffect(() => {
    if (drawerBodyRef.current) {
      drawerBodyRef.current.scrollTop = 0;
    }
  }, [activeTab, openTaskId]);

  // Smart auto-scroll for live logs (scroll internal terminal container only).
  useEffect(() => {
    if (activeTab === 'logs' && stickToBottom && logsScrollRef.current) {
      logsScrollRef.current.scrollTop = logsScrollRef.current.scrollHeight;
    }
  }, [openTaskLogs.length, activeTab, stickToBottom]);

  const workerMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const w of workers) m.set(w.id, w.name);
    return m;
  }, [workers]);

  const tasksById = useMemo(() => {
    const m = new Map<string, Task>();
    for (const item of tasks) m.set(item.id, item);
    return m;
  }, [tasks]);

  const depState = useMemo(
    () => (task ? getTaskDependencyState(task, tasksById) : null),
    [task, tasksById]
  );

  const eligibleParents = useMemo(
    () => (task ? getEligibleParentTasks(tasks, task.component_id, task.id) : []),
    [tasks, task]
  );

  const filteredLogs = useMemo(() => {
    if (logFilter === 'all') return openTaskLogs;
    if (logFilter === 'stderr') return openTaskLogs.filter((l) => l.stream === 'stderr');
    if (logFilter === 'step') return openTaskLogs.filter((l) => l.stream === 'step' || l.stream === 'system');
    return openTaskLogs.filter((l) => l.stream === 'stdout');
  }, [openTaskLogs, logFilter]);

  if (!openTaskId) return null;

  const canResumeViaComment =
    task !== null &&
    (task.status === 'needs_input' || task.status === 'in_review' || task.status === 'failed');
  const isInProgress = task !== null && task.status === 'in_progress';
  const activeRunStartMs =
    isInProgress && runs[0]?.started_at ? Date.parse(runs[0].started_at) : null;

  const patchTask = async (patch: Parameters<typeof api.updateTask>[1]) => {
    if (!task) return;
    setSavingMeta(true);
    try {
      const updated = await api.updateTask(task.id, patch);
      upsertTaskLocal(updated);
      pushToast(t('taskUpdatedToast', { seq: updated.seq_num }), 'success');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingMeta(false);
    }
  };

  const handleStopRun = async () => {
    if (!task) return;
    setStopping(true);
    try {
      const updated = await api.cancelTask(task.id);
      upsertTaskLocal(updated);
      pushToast(t('taskStoppedToast', { seq: updated.seq_num }), 'info');
      await refreshOpenTask();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setStopping(false);
    }
  };

  const handleDeleteTask = async () => {
    if (!task) return;
    const seq = task.seq_num;
    try {
      await api.deleteTask(task.id);
      removeTaskLocal(task.id);
      pushToast(t('taskDeletedToast', { seq }), 'info');
      onClose();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const handleUploadTaskFiles = async (files: File[]) => {
    if (!task || files.length === 0) return;
    setUploadingTaskFiles(true);
    try {
      const uploaded = await api.uploadTaskAttachments(task.id, files);
      await refreshOpenTask();
      pushToast(t('attachmentUploadedToast', { count: uploaded.length }), 'success');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setUploadingTaskFiles(false);
    }
  };

  const handleDeleteAttachment = async (att: TaskAttachment) => {
    try {
      await api.deleteAttachment(att.id);
      await refreshOpenTask();
      pushToast(t('attachmentDeletedToast'), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const handleCommentPaste = (e: ClipboardEvent) => {
    const pasted = extractFilesFromClipboard(e);
    if (pasted.length === 0) return;
    const valid: File[] = [];
    for (const f of pasted) {
      if (f.size > MAX_ATTACHMENT_BYTES) {
        pushToast(t('attachmentTooLarge', { name: f.name }), 'error');
        continue;
      }
      if (f.size > 0) valid.push(f);
    }
    if (valid.length > 0) {
      setCommentFiles((prev) => [...prev, ...valid]);
    }
  };

  const handlePostComment = async (triggersResume: boolean) => {
    if (!task || (!commentBody.trim() && commentFiles.length === 0)) return;
    setPostingComment(true);
    try {
      let attachmentIds: string[] | undefined;
      if (commentFiles.length > 0) {
        const uploaded = await api.uploadTaskAttachments(task.id, commentFiles);
        attachmentIds = uploaded.map((a) => a.id);
      }
      const res = await api.createTaskComment(task.id, {
        body: commentBody.trim(),
        triggers_resume: triggersResume,
        attachment_ids: attachmentIds,
      });
      setCommentBody('');
      setCommentFiles([]);
      upsertTaskLocal(res.task);
      await refreshOpenTask();
      pushToast(
        triggersResume
          ? isInProgress
            ? t('commentQueuedFollowUpToast', { seq: task.seq_num })
            : t('commentResumedToast', { seq: task.seq_num })
          : t('commentPostedToast'),
        'success'
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setPostingComment(false);
    }
  };

  const focusReplyBox = () => {
    setActiveTab('overview');
    window.setTimeout(() => {
      commentBoxRef.current?.scrollIntoView({ behavior: 'smooth', block: 'center' });
      commentBoxRef.current?.focus();
    }, 50);
  };

  const scrollToLatestReviewComment = () => {
    if (!latestReviewComment) return;
    const targetId = latestReviewComment.id;
    setActiveTab('overview');
    window.setTimeout(() => {
      const el = commentRefs.current.get(targetId);
      if (!el) return;
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
      setHighlightedCommentId(targetId);
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
      }
      highlightTimerRef.current = window.setTimeout(() => {
        setHighlightedCommentId((curr) => (curr === targetId ? null : curr));
      }, 1800);
    }, 50);
  };

  const compName = project?.components.find((c) => c.id === task?.component_id)?.name;
  const claimedWorkerName = task?.claimed_by_worker_id
    ? workerMap.get(task.claimed_by_worker_id) || task.claimed_by_worker_id
    : null;

  const allLogsText = openTaskLogs
    .map((l) => `[${formatTimeShort(l.created_at, locale)}] [${l.stream}] ${l.content}`)
    .join('\n');

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-black/35"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside
        role="dialog"
        aria-modal="true"
        aria-label={task ? `#${task.seq_num} ${task.title}` : t('loading')}
        className="w-full sm:max-w-2xl h-full flex flex-col border-l overflow-hidden pt-safe pb-safe sm:pt-0 sm:pb-0"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
          boxShadow: 'var(--shadow-drawer)',
        }}
      >
        {openTaskLoading && !task ? (
          <div className="p-6 space-y-4">
            <div className="flex items-center justify-between">
              <div className="h-6 w-32 rounded-lg skeleton" />
              <button
                type="button"
                onClick={onClose}
                className="p-1.5 rounded-lg"
                style={{ color: 'var(--text-muted)' }}
                aria-label={t('close')}
              >
                <X className="w-5 h-5" />
              </button>
            </div>
            <div className="h-7 w-3/4 rounded-lg skeleton" />
            <div className="h-24 rounded-xl skeleton" />
            <div className="h-40 rounded-xl skeleton" />
          </div>
        ) : !task ? (
          <div className="p-6 flex items-center justify-between">
            <span className="text-sm" style={{ color: 'var(--text-muted)' }}>
              {t('unknownError')}
            </span>
            <button type="button" onClick={onClose} className="p-1.5 rounded-lg">
              <X className="w-5 h-5" />
            </button>
          </div>
        ) : (
          <>
            {/* Sticky Drawer Header */}
            <header
              className="px-4 sm:px-6 pt-4 pb-3 border-b space-y-3 shrink-0"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <span
                    className="font-mono text-xs font-semibold tabular-nums"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    #{task.seq_num}
                  </span>
                  {compName && <ComponentTag name={compName} />}
                  <StatusBadge status={task.status} compact />
                </div>

                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => refreshAll({ reconnectWS: true })}
                    disabled={refreshing}
                    className="p-1.5 rounded-lg transition-colors disabled:opacity-60"
                    style={{ color: 'var(--text-muted)' }}
                    title={t('refresh')}
                    aria-label={t('refresh')}
                  >
                    <RefreshCw className={`w-4 h-4 ${refreshing ? 'animate-spin' : ''}`} />
                  </button>
                  <ConfirmInline
                    prompt={t('deleteTaskConfirm', { seq: task.seq_num })}
                    triggerLabel={t('deleteTaskLabel')}
                    onConfirm={handleDeleteTask}
                    iconOnly
                  />
                  <button
                    type="button"
                    onClick={onClose}
                    className="p-1.5 rounded-lg transition-colors"
                    style={{ color: 'var(--text-muted)' }}
                    aria-label={t('close')}
                  >
                    <X className="w-5 h-5" />
                  </button>
                </div>
              </div>

              {/* Editable Title */}
              {editingTitle ? (
                <form
                  onSubmit={async (e) => {
                    e.preventDefault();
                    if (titleDraft.trim() && titleDraft.trim() !== task.title) {
                      await patchTask({ title: titleDraft.trim() });
                    }
                    setEditingTitle(false);
                  }}
                  className="flex items-center gap-2"
                >
                  <input
                    type="text"
                    autoFocus
                    value={titleDraft}
                    onChange={(e) => setTitleDraft(e.target.value)}
                    className="flex-1 rounded-xl border px-3 py-1.5 text-base font-semibold"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--accent)',
                      color: 'var(--text-primary)',
                    }}
                  />
                  <button
                    type="submit"
                    disabled={savingMeta || !titleDraft.trim()}
                    className="rounded-lg px-3 py-1.5 text-xs font-medium"
                    style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                  >
                    {t('save')}
                  </button>
                  <button
                    type="button"
                    onClick={() => setEditingTitle(false)}
                    className="rounded-lg px-2 py-1.5 text-xs"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {t('cancel')}
                  </button>
                </form>
              ) : (
                <h2
                  onClick={() => {
                    setTitleDraft(task.title);
                    setEditingTitle(true);
                  }}
                  className="text-base sm:text-lg font-semibold leading-snug tracking-tight cursor-text rounded-lg -mx-1.5 px-1.5 py-0.5 transition-colors"
                  style={{ color: 'var(--text-primary)' }}
                  title={t('edit')}
                >
                  {task.title}
                </h2>
              )}

              {/* Navigation Tabs */}
              <div className="flex items-center gap-1 pt-1" role="tablist">
                {(
                  [
                    {
                      id: 'overview',
                      label: t('tabOverview'),
                      badge: comments.length > 0 ? comments.length : null,
                    },
                    {
                      id: 'logs',
                      label: t('tabLogs'),
                      badge: openTaskLogs.length > 0 ? openTaskLogs.length : null,
                      live: task.status === 'in_progress',
                    },
                    {
                      id: 'runs',
                      label: t('tabRuns'),
                      badge: runs.length > 0 ? runs.length : null,
                    },
                  ] as const
                ).map((tab) => {
                  const active = activeTab === tab.id;
                  return (
                    <button
                      key={tab.id}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      onClick={() => setActiveTab(tab.id)}
                      className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
                      style={
                        active
                          ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                          : { color: 'var(--text-secondary)' }
                      }
                    >
                      {'live' in tab && tab.live && (
                        <span
                          className="w-1.5 h-1.5 rounded-full animate-pulse-soft"
                          style={{ backgroundColor: 'var(--status-progress-dot)' }}
                        />
                      )}
                      <span>{tab.label}</span>
                      {tab.badge !== null && (
                        <span className="tabular-nums opacity-75">{tab.badge}</span>
                      )}
                    </button>
                  );
                })}
              </div>
            </header>

            {/* Drawer Body */}
            <div
              ref={drawerBodyRef}
              className={`flex-1 min-h-0 flex flex-col overflow-x-hidden ${activeTab === 'logs' ? 'overflow-hidden' : 'overflow-y-auto overscroll-contain'}`}
            >
              {/* Contextual Action Banner (full on Overview; only compact Stop-run bar on Live Logs) */}
              {(activeTab === 'overview' || (activeTab === 'logs' && task.status === 'in_progress')) && (
                <div className="px-4 sm:px-6 pt-4 shrink-0">
                  {task.status === 'in_progress' && (
                    <div
                      className="rounded-xl border px-4 py-3 flex flex-wrap items-center justify-between gap-3"
                      style={{
                        backgroundColor: 'var(--status-progress-bg)',
                        borderColor: 'var(--status-progress-border)',
                      }}
                    >
                      <div className="min-w-0">
                        <div
                          className="text-sm font-medium flex flex-wrap items-center gap-2"
                          style={{ color: 'var(--status-progress-text)' }}
                        >
                          <span
                            className="w-2 h-2 rounded-full animate-pulse-soft"
                            style={{ backgroundColor: 'var(--status-progress-dot)' }}
                          />
                          <span>
                            {t('bannerRunningTitle', {
                              worker: claimedWorkerName || 'worker',
                            })}
                          </span>
                          {task.runner_type && <RunnerBadge runner={task.runner_type} />}
                          {runs[0]?.model_tier && <ModelTierBadge tier={runs[0].model_tier} compact />}
                          {runs[0]?.model && (
                            <span
                              className="inline-flex items-center rounded-md border px-1.5 py-0.5 font-mono text-[11px] leading-none"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-secondary)',
                              }}
                            >
                              {runs[0].model}
                              {runs[0].effort ? ` · ${runs[0].effort}` : ''}
                            </span>
                          )}
                        </div>
                        <p className="text-xs mt-0.5" style={{ color: 'var(--status-progress-text)', opacity: 0.85 }}>
                          {t('bannerRunningSubtitle')}
                        </p>
                      </div>
                      <button
                        type="button"
                        disabled={stopping}
                        onClick={handleStopRun}
                        className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium transition-opacity disabled:opacity-50"
                        style={{
                          backgroundColor: 'var(--status-danger-bg)',
                          borderColor: 'var(--status-danger-border)',
                          color: 'var(--status-danger-text)',
                        }}
                      >
                        <Square className="w-3 h-3 fill-current" />
                        <span>{stopping ? t('stoppingRun') : t('stopRunButton')}</span>
                      </button>
                    </div>
                  )}

                  {task.status === 'needs_input' && (
                    <div
                      className="rounded-xl border px-4 py-3 space-y-2.5"
                      style={{
                        backgroundColor: 'var(--status-input-bg)',
                        borderColor: 'var(--status-input-border)',
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div
                          className="flex items-center gap-2 text-sm font-semibold min-w-0"
                          style={{ color: 'var(--status-input-text)' }}
                        >
                          <HelpCircle className="w-4 h-4 shrink-0" />
                          <span className="truncate">{t('bannerNeedsInputTitle')}</span>
                        </div>
                        {latestReviewComment && (
                          <button
                            type="button"
                            onClick={scrollToLatestReviewComment}
                            className="inline-flex items-center gap-1 shrink-0 text-xs font-medium underline underline-offset-2 transition-opacity hover:opacity-80"
                            style={{ color: 'var(--status-input-text)' }}
                          >
                            <span>{t('bannerInReviewGoToComment')}</span>
                            <ArrowDown className="w-3.5 h-3.5 shrink-0" />
                          </button>
                        )}
                      </div>
                      {pendingQuestionPreview && (
                        <p
                          className="text-sm leading-relaxed whitespace-pre-line break-words [overflow-wrap:anywhere] line-clamp-4"
                          style={{ color: 'var(--status-input-sub)' }}
                        >
                          {pendingQuestionPreview}
                        </p>
                      )}
                      <div className="flex flex-wrap items-center gap-2 pt-0.5">
                        <button
                          type="button"
                          onClick={focusReplyBox}
                          className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: 'var(--status-input-border)',
                            color: 'var(--status-input-text)',
                          }}
                        >
                          <MessageSquare className="w-3.5 h-3.5" />
                          <span>{t('bannerNeedsInputAction')}</span>
                        </button>
                      </div>
                    </div>
                  )}

                  {task.status === 'in_review' && (
                    <div
                      className="rounded-xl border px-4 py-3 space-y-2.5"
                      style={{
                        backgroundColor: 'var(--status-review-bg)',
                        borderColor: 'var(--status-review-border)',
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div
                          className="flex items-center gap-2 text-sm font-semibold min-w-0"
                          style={{ color: 'var(--status-review-text)' }}
                        >
                          <CheckCircle2 className="w-4 h-4 shrink-0" />
                          <span className="truncate">{t('bannerInReviewTitle')}</span>
                        </div>
                        {latestReviewComment && (
                          <button
                            type="button"
                            onClick={scrollToLatestReviewComment}
                            className="inline-flex items-center gap-1 shrink-0 text-xs font-medium underline underline-offset-2 transition-opacity hover:opacity-80"
                            style={{ color: 'var(--status-review-text)' }}
                          >
                            <span>{t('bannerInReviewGoToComment')}</span>
                            <ArrowDown className="w-3.5 h-3.5 shrink-0" />
                          </button>
                        )}
                      </div>
                      <p
                        className="text-sm leading-relaxed whitespace-pre-line break-words [overflow-wrap:anywhere] line-clamp-4"
                        style={{ color: 'var(--status-review-sub)' }}
                      >
                        {reviewSummaryPreview || t('bannerInReviewNoSummary')}
                      </p>
                      <div className="flex flex-wrap items-center gap-2 pt-0.5">
                        {task.pr_url && (
                          <a
                            {...getExternalLinkProps(task.pr_url)}
                            className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium"
                            style={{
                              backgroundColor: 'var(--bg-surface)',
                              borderColor: 'var(--status-review-border)',
                              color: 'var(--status-review-text)',
                            }}
                          >
                            <ExternalLink className="w-3.5 h-3.5" />
                            <span>{t('openPR')}</span>
                          </a>
                        )}
                        <button
                          type="button"
                          onClick={focusReplyBox}
                          className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: 'var(--status-review-border)',
                            color: 'var(--status-review-text)',
                          }}
                        >
                          <MessageSquare className="w-3.5 h-3.5" />
                          <span>{t('requestRevision')}</span>
                        </button>
                        <button
                          type="button"
                          disabled={savingMeta}
                          onClick={() => patchTask({ status: 'done' })}
                          className="inline-flex items-center gap-1 rounded-lg px-3 py-1.5 text-xs font-medium"
                          style={{
                            backgroundColor: 'var(--status-review-dot)',
                            color: '#ffffff',
                          }}
                        >
                          <CheckCircle2 className="w-3.5 h-3.5" />
                          <span>{t('approveAndDone')}</span>
                        </button>
                      </div>
                    </div>
                  )}

                  {task.status === 'failed' && (
                    <div
                      className="rounded-xl border px-4 py-3 flex flex-wrap items-center justify-between gap-3"
                      style={{
                        backgroundColor: 'var(--status-danger-bg)',
                        borderColor: 'var(--status-danger-border)',
                      }}
                    >
                      <div className="min-w-0">
                        <div
                          className="flex items-center gap-2 text-sm font-semibold"
                          style={{ color: 'var(--status-danger-text)' }}
                        >
                          <AlertCircle className="w-4 h-4 shrink-0" />
                          <span>{t('bannerFailedTitle')}</span>
                        </div>
                        <p className="text-xs mt-0.5 whitespace-pre-wrap break-words [overflow-wrap:anywhere]" style={{ color: 'var(--status-danger-sub)' }}>
                          {task.result_summary || t('bannerFailedSubtitle')}
                        </p>
                      </div>
                      <button
                        type="button"
                        disabled={savingMeta}
                        onClick={() => patchTask({ status: 'ready' })}
                        className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium"
                        style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                      >
                        <RotateCcw className="w-3.5 h-3.5" />
                        <span>{t('retryTaskButton')}</span>
                      </button>
                    </div>
                  )}

                  {task.status === 'backlog' && (
                    <div
                      className="rounded-xl border px-4 py-3 flex flex-wrap items-center justify-between gap-3"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                      }}
                    >
                      <div>
                        <div className="text-sm font-medium" style={{ color: 'var(--text-primary)' }}>
                          {t('bannerBacklogTitle')}
                        </div>
                        <p className="text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>
                          {t('bannerBacklogSubtitle')}
                        </p>
                      </div>
                      <button
                        type="button"
                        disabled={savingMeta}
                        onClick={() => patchTask({ status: 'ready' })}
                        className="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium"
                        style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                      >
                        <Play className="w-3.5 h-3.5" />
                        <span>{t('moveToReadyButton')}</span>
                      </button>
                    </div>
                  )}

                  {activeTab === 'overview' && depState?.parent && (depState.isParentProblem || depState.isBlocked) && (
                    <div
                      className="mt-3 rounded-xl border px-4 py-3 flex flex-wrap items-center justify-between gap-3"
                      style={
                        depState.isParentProblem
                          ? {
                              backgroundColor: 'var(--status-danger-bg)',
                              borderColor: 'var(--status-danger-border)',
                            }
                          : {
                              backgroundColor: 'var(--status-input-bg)',
                              borderColor: 'var(--status-input-border)',
                            }
                      }
                    >
                      <div className="min-w-0 flex-1">
                        <div
                          className="flex items-center gap-2 text-sm font-semibold"
                          style={{
                            color: depState.isParentProblem
                              ? 'var(--status-danger-text)'
                              : 'var(--status-input-text)',
                          }}
                        >
                          {depState.isParentProblem ? (
                            <AlertCircle className="w-4 h-4 shrink-0" />
                          ) : depState.isStacked ? (
                            <GitBranch className="w-4 h-4 shrink-0" />
                          ) : (
                            <Clock className="w-4 h-4 shrink-0" />
                          )}
                          <span>
                            {depState.isParentProblem
                              ? t('dependencyBannerProblemTitle', {
                                  seq: depState.parent.seq_num,
                                  status: t(`status_${depState.parent.status}`),
                                })
                              : t('dependencyBannerWaitingTitle', { seq: depState.parent.seq_num })}
                          </span>
                        </div>
                        <p
                          className="text-xs mt-0.5 leading-relaxed"
                          style={{
                            color: depState.isParentProblem
                              ? 'var(--status-danger-sub)'
                              : 'var(--status-input-sub)',
                          }}
                        >
                          {depState.isParentProblem
                            ? t('dependencyBannerProblemBody', {
                                seq: depState.parent.seq_num,
                                title: depState.parent.title,
                                status: t(`status_${depState.parent.status}`),
                              })
                            : depState.isStacked
                              ? t('dependencyBannerWaitingReviewBody', {
                                  seq: depState.parent.seq_num,
                                  title: depState.parent.title,
                                })
                              : t('dependencyBannerWaitingMergeBody', {
                                  seq: depState.parent.seq_num,
                                  title: depState.parent.title,
                                })}
                        </p>
                      </div>
                      {onSelectTask && (
                        <button
                          type="button"
                          onClick={() => onSelectTask(depState.parent!.id)}
                          className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium shrink-0"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: depState.isParentProblem
                              ? 'var(--status-danger-border)'
                              : 'var(--status-input-border)',
                            color: depState.isParentProblem
                              ? 'var(--status-danger-text)'
                              : 'var(--status-input-text)',
                          }}
                        >
                          <Link2 className="w-3.5 h-3.5" />
                          <span>{t('dependencyViewParent', { seq: depState.parent.seq_num })}</span>
                        </button>
                      )}
                    </div>
                  )}

                  {activeTab === 'overview' && depState?.parent && depState.parentUpdatedAfterStart && (
                    <div
                      className="mt-3 rounded-xl border px-4 py-3 flex flex-wrap items-center justify-between gap-3"
                      style={{
                        backgroundColor: 'var(--status-input-bg)',
                        borderColor: 'var(--status-input-border)',
                      }}
                    >
                      <div className="min-w-0 flex-1">
                        <div
                          className="flex items-center gap-2 text-sm font-semibold"
                          style={{ color: 'var(--status-input-text)' }}
                        >
                          <AlertCircle className="w-4 h-4 shrink-0" />
                          <span>
                            {t('dependencyBannerParentUpdatedTitle', { seq: depState.parent.seq_num })}
                          </span>
                        </div>
                        <p className="text-xs mt-0.5 leading-relaxed" style={{ color: 'var(--status-input-sub)' }}>
                          {t('dependencyBannerParentUpdatedBody', {
                            seq: depState.parent.seq_num,
                            title: depState.parent.title,
                          })}
                        </p>
                      </div>
                      {onSelectTask && (
                        <button
                          type="button"
                          onClick={() => onSelectTask(depState.parent!.id)}
                          className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium shrink-0"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: 'var(--status-input-border)',
                            color: 'var(--status-input-text)',
                          }}
                        >
                          <Link2 className="w-3.5 h-3.5" />
                          <span>{t('dependencyViewParent', { seq: depState.parent.seq_num })}</span>
                        </button>
                      )}
                    </div>
                  )}
                </div>
              )}

              {/* TAB 1: OVERVIEW & DISCUSSION */}
              {activeTab === 'overview' && (
                <div className="p-4 sm:p-6 space-y-6 pb-10">
                  {/* Compact Metadata Controls */}
                  <div
                    className="grid grid-cols-2 sm:grid-cols-4 gap-3 rounded-xl border p-3.5"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                    }}
                  >
                    <div>
                      <label
                        htmlFor="detail-status"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('metadataStatus')}
                      </label>
                      <select
                        id="detail-status"
                        disabled={savingMeta}
                        value={task.status}
                        onChange={(e) => patchTask({ status: e.target.value as TaskStatus })}
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        {ALL_STATUSES.map((s) => (
                          <option key={s} value={s}>
                            {t(`status_${s}`)}
                          </option>
                        ))}
                      </select>
                    </div>

                    <div>
                      <label
                        htmlFor="detail-priority"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('metadataPriority')}
                      </label>
                      <select
                        id="detail-priority"
                        disabled={savingMeta}
                        value={task.priority}
                        onChange={(e) => patchTask({ priority: e.target.value as TaskPriority })}
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        {ALL_PRIORITIES.map((p) => (
                          <option key={p} value={p}>
                            {t(`priority_${p}`)}
                          </option>
                        ))}
                      </select>
                    </div>

                    <div>
                      <label
                        htmlFor="detail-model-tier"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('metadataModelTier')}
                      </label>
                      <select
                        id="detail-model-tier"
                        disabled={savingMeta}
                        value={task.model_tier || 'default'}
                        onChange={(e) => patchTask({ model_tier: e.target.value as ModelTier })}
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        {ALL_MODEL_TIERS.map((tier) => (
                          <option key={tier} value={tier}>
                            {tier === 'default'
                              ? t('modelTierDefaultWithValue', {
                                  tier: t(`modelTier_${workspaceSettings.default_model_tier}`),
                                })
                              : t(`modelTier_${tier}`)}
                          </option>
                        ))}
                      </select>
                    </div>

                    <div>
                      <label
                        htmlFor="detail-worker"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('metadataAssigned')}
                      </label>
                      <select
                        id="detail-worker"
                        disabled={savingMeta}
                        value={task.assigned_worker_id || ''}
                        onChange={(e) => {
                          const v = e.target.value;
                          patchTask(v ? { assigned_worker_id: v } : { clear_assignee: true });
                        }}
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        <option value="">{t('unassigned')}</option>
                        {workers.map((w) => (
                          <option key={w.id} value={w.id}>
                            {w.name} ({w.status})
                          </option>
                        ))}
                      </select>
                    </div>

                    <div className="col-span-2">
                      <label
                        htmlFor="detail-depends-on"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('dependsOnLabel')}
                      </label>
                      <select
                        id="detail-depends-on"
                        disabled={savingMeta}
                        value={task.depends_on_task_id || ''}
                        onChange={(e) => {
                          const v = e.target.value;
                          patchTask(v ? { depends_on_task_id: v } : { clear_dependency: true });
                        }}
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        <option value="">{t('dependsOnNone')}</option>
                        {eligibleParents.map((item) => (
                          <option key={item.id} value={item.id}>
                            #{item.seq_num} · {item.title} ({t(`status_${item.status}`)})
                          </option>
                        ))}
                      </select>
                    </div>

                    <div className="col-span-2">
                      <label
                        htmlFor="detail-dep-mode"
                        className="block text-[11px] font-medium mb-1"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {t('dependencyModeLabel')}
                      </label>
                      <select
                        id="detail-dep-mode"
                        disabled={savingMeta || !task.depends_on_task_id}
                        value={task.dependency_mode || 'wait_merge'}
                        onChange={(e) =>
                          patchTask({ dependency_mode: e.target.value as DependencyMode })
                        }
                        className="w-full rounded-lg border px-2 py-1 text-xs font-medium disabled:opacity-50"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        <option value="wait_merge">{t('dependencyModeWaitMerge')}</option>
                        <option value="stack_branch">{t('dependencyModeStackBranch')}</option>
                      </select>
                    </div>

                    {task.branch_name && (
                      <div className="col-span-2 sm:col-span-4 pt-2 border-t flex flex-wrap items-center justify-between gap-2" style={{ borderColor: 'var(--border-subtle)' }}>
                        <div className="flex flex-wrap items-center gap-1.5 min-w-0 text-xs">
                          <GitBranch className="w-3.5 h-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                          <span className="font-mono truncate" style={{ color: 'var(--text-primary)' }}>
                            {task.branch_name}
                          </span>
                          {task.base_branch && (
                            <span
                              className="inline-flex items-center rounded-md border px-1.5 py-0.5 font-mono text-[10px]"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-muted)',
                              }}
                            >
                              {t('dependencyBaseBranchLabel')}: {task.base_branch}
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5">
                          <CopyButton value={task.branch_name} compact />
                          {task.pr_url && (
                            <a
                              {...getExternalLinkProps(task.pr_url)}
                              className="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs font-medium"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--accent-text)',
                              }}
                            >
                              <ExternalLink className="w-3 h-3" />
                              <span>{t('openPR')}</span>
                            </a>
                          )}
                        </div>
                      </div>
                    )}

                    {task.ai_session_id && (
                      <div className="col-span-2 sm:col-span-4 pt-2 border-t flex flex-wrap items-center justify-between gap-2" style={{ borderColor: 'var(--border-subtle)' }}>
                        <div className="flex items-center gap-1.5 min-w-0 text-xs">
                          <Terminal className="w-3.5 h-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                          <span style={{ color: 'var(--text-muted)' }}>{t('metadataAttach')}:</span>
                          <code className="font-mono truncate" style={{ color: 'var(--text-primary)' }}>
                            aptask attach #{task.seq_num}
                          </code>
                        </div>
                        <CopyButton value={`aptask attach #${task.seq_num}`} compact />
                      </div>
                    )}
                  </div>

                  {/* Description */}
                  <section>
                    <div className="flex items-center justify-between mb-2">
                      <h3 className="text-xs font-semibold" style={{ color: 'var(--text-secondary)' }}>
                        {t('descriptionHeading')}
                      </h3>
                      {!editingDesc && (
                        <button
                          type="button"
                          onClick={() => {
                            setDescDraft(task.description);
                            setEditingDesc(true);
                          }}
                          className="text-xs font-medium"
                          style={{ color: 'var(--accent-text)' }}
                        >
                          {t('edit')}
                        </button>
                      )}
                    </div>

                    {editingDesc ? (
                      <div className="space-y-2">
                        <textarea
                          rows={5}
                          autoFocus
                          value={descDraft}
                          onChange={(e) => setDescDraft(e.target.value)}
                          className="w-full rounded-xl border px-3 py-2 text-sm leading-relaxed"
                          style={{
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-strong)',
                            color: 'var(--text-primary)',
                          }}
                        />
                        <div className="flex items-center justify-end gap-2">
                          <button
                            type="button"
                            onClick={() => setEditingDesc(false)}
                            className="rounded-lg px-3 py-1.5 text-xs font-medium"
                            style={{ color: 'var(--text-secondary)' }}
                          >
                            {t('cancel')}
                          </button>
                          <button
                            type="button"
                            disabled={savingMeta}
                            onClick={async () => {
                              await patchTask({ description: descDraft });
                              setEditingDesc(false);
                            }}
                            className="rounded-lg px-3 py-1.5 text-xs font-medium"
                            style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                          >
                            {t('saveChanges')}
                          </button>
                        </div>
                      </div>
                    ) : task.description ? (
                      <Markdown content={task.description} />
                    ) : (
                      <p className="text-sm italic" style={{ color: 'var(--text-muted)' }}>
                        {t('noDescription')}
                      </p>
                    )}
                  </section>

                  {/* Task Attachments */}
                  <section
                    className="pt-4 border-t space-y-3"
                    style={{ borderColor: 'var(--border-subtle)' }}
                    onPaste={(e) => {
                      const pasted = extractFilesFromClipboard(e);
                      if (pasted.length > 0 && !uploadingTaskFiles) {
                        handleUploadTaskFiles(pasted);
                      }
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <h3
                        className="text-xs font-semibold inline-flex items-center gap-1.5"
                        style={{ color: 'var(--text-secondary)' }}
                      >
                        <Paperclip className="w-3.5 h-3.5" />
                        <span>
                          {t('attachmentsHeading')} ({taskAttachments.length})
                        </span>
                      </h3>
                      {uploadingTaskFiles && (
                        <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
                          {t('uploadingAttachments')}
                        </span>
                      )}
                    </div>

                    {taskAttachments.length > 0 && (
                      <AttachmentGallery
                        attachments={taskAttachments}
                        onDelete={handleDeleteAttachment}
                      />
                    )}

                    <AttachmentPicker
                      files={[]}
                      onChange={(added) => {
                        if (added.length > 0) handleUploadTaskFiles(added);
                      }}
                      onError={(msg) => pushToast(msg, 'error')}
                      compact
                      disabled={uploadingTaskFiles}
                    />
                  </section>

                  {/* Discussion & Comments */}
                  <section className="pt-4 border-t" style={{ borderColor: 'var(--border-subtle)' }}>
                    <h3 className="text-xs font-semibold mb-3" style={{ color: 'var(--text-secondary)' }}>
                      {t('discussionHeading')} ({comments.length})
                    </h3>

                    {comments.length === 0 ? (
                      <p className="text-sm mb-4" style={{ color: 'var(--text-muted)' }}>
                        {t('noCommentsYet')}
                      </p>
                    ) : (
                      <div className="space-y-3 mb-5">
                        {comments.map((comment) => {
                          const isAI = comment.author_type === 'ai';
                          const isSystem = comment.author_type === 'system';
                          const isHighlighted = highlightedCommentId === comment.id;
                          const highlightColor =
                            task.status === 'needs_input'
                              ? 'var(--status-input-dot)'
                              : 'var(--status-review-dot)';
                          const authorLabel = isAI
                            ? t('authorAI')
                            : isSystem
                              ? t('authorSystem')
                              : comment.author_name || 'Member';

                          return (
                            <div
                              key={comment.id}
                              ref={(node) => {
                                if (node) commentRefs.current.set(comment.id, node);
                                else commentRefs.current.delete(comment.id);
                              }}
                              className="rounded-xl border px-3.5 py-3 scroll-mt-4 transition-[outline-color,border-color] duration-300"
                              style={{
                                backgroundColor: isAI ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                                borderColor: isHighlighted
                                  ? highlightColor
                                  : isAI
                                    ? 'var(--accent-soft-border)'
                                    : 'var(--border-subtle)',
                                outline: isHighlighted
                                  ? `2px solid ${highlightColor}`
                                  : '2px solid transparent',
                                outlineOffset: '2px',
                              }}
                            >
                              <div className="flex items-center justify-between gap-2 mb-1.5">
                                <div className="flex items-center gap-2">
                                  <span
                                    className="w-5 h-5 rounded-full inline-flex items-center justify-center"
                                    style={{
                                      backgroundColor: 'var(--bg-surface)',
                                      color: isAI ? 'var(--accent-text)' : 'var(--text-secondary)',
                                    }}
                                  >
                                    {isAI ? (
                                      <Bot className="w-3.5 h-3.5" />
                                    ) : (
                                      <UserIcon className="w-3.5 h-3.5" />
                                    )}
                                  </span>
                                  <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                                    {authorLabel}
                                  </span>
                                  {comment.triggers_resume && (() => {
                                    const queuedForNext =
                                      isInProgress &&
                                      comment.author_type === 'user' &&
                                      activeRunStartMs !== null &&
                                      !Number.isNaN(activeRunStartMs) &&
                                      Date.parse(comment.created_at) >= activeRunStartMs;
                                    return (
                                      <span
                                        className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium"
                                        style={
                                          queuedForNext
                                            ? {
                                                backgroundColor: 'var(--status-input-bg)',
                                                color: 'var(--status-input-text)',
                                              }
                                            : {
                                                backgroundColor: 'var(--status-ready-bg)',
                                                color: 'var(--status-ready-text)',
                                              }
                                        }
                                      >
                                        {queuedForNext && <Clock className="w-2.5 h-2.5 shrink-0" />}
                                        <span>
                                          {queuedForNext ? t('queuedNextTurnBadge') : t('resumedBadge')}
                                        </span>
                                      </span>
                                    );
                                  })()}
                                </div>
                                <span
                                  className="text-[11px] tabular-nums"
                                  style={{ color: 'var(--text-muted)' }}
                                  title={formatDateTime(comment.created_at, locale)}
                                >
                                  {formatRelativeTime(comment.created_at, locale)}
                                </span>
                              </div>
                              {comment.body && <Markdown content={comment.body} />}
                              {(attachmentsByComment.get(comment.id)?.length ?? 0) > 0 && (
                                <div className={comment.body ? 'mt-2.5' : ''}>
                                  <AttachmentGallery
                                    attachments={attachmentsByComment.get(comment.id) ?? []}
                                    onDelete={handleDeleteAttachment}
                                    compact
                                  />
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}

                    {/* Composer */}
                    <div
                      className="rounded-xl border p-3 space-y-2.5"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                      }}
                      onPaste={handleCommentPaste}
                    >
                      <textarea
                        ref={commentBoxRef}
                        rows={3}
                        value={commentBody}
                        onChange={(e) => setCommentBody(e.target.value)}
                        placeholder={
                          canResumeViaComment
                            ? t('commentPlaceholderResume')
                            : isInProgress
                              ? t('commentPlaceholderQueued')
                              : t('commentPlaceholderDefault')
                        }
                        onKeyDown={(e) => {
                          if (
                            (e.metaKey || e.ctrlKey) &&
                            e.key === 'Enter' &&
                            (commentBody.trim() || commentFiles.length > 0) &&
                            !postingComment
                          ) {
                            e.preventDefault();
                            handlePostComment(canResumeViaComment || isInProgress);
                          }
                        }}
                        className="w-full rounded-lg border px-3 py-2 text-sm leading-relaxed resize-y"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      />

                      <AttachmentPicker
                        compact
                        files={commentFiles}
                        onChange={setCommentFiles}
                        onError={(msg) => pushToast(msg, 'error')}
                        disabled={postingComment}
                      />

                      <div className="flex flex-wrap items-center justify-end gap-2">
                        {canResumeViaComment ? (
                          <>
                            <button
                              type="button"
                              disabled={postingComment || (!commentBody.trim() && commentFiles.length === 0)}
                              onClick={() => handlePostComment(false)}
                              className="rounded-lg border px-3 py-1.5 text-xs font-medium disabled:opacity-50"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-strong)',
                                color: 'var(--text-primary)',
                              }}
                            >
                              {t('postComment')}
                            </button>
                            <button
                              type="button"
                              disabled={postingComment || (!commentBody.trim() && commentFiles.length === 0)}
                              onClick={() => handlePostComment(true)}
                              className="inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
                              style={{
                                backgroundColor: 'var(--accent)',
                                color: 'var(--accent-fg)',
                              }}
                            >
                              <Send className="w-3.5 h-3.5" />
                              <span>
                                {postingComment
                                  ? t('postingComment')
                                  : task.status === 'in_review'
                                    ? t('sendRevision')
                                    : t('replyAndResume')}
                              </span>
                            </button>
                          </>
                        ) : isInProgress ? (
                          <button
                            type="button"
                            disabled={postingComment || (!commentBody.trim() && commentFiles.length === 0)}
                            onClick={() => handlePostComment(true)}
                            className="inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
                            style={{
                              backgroundColor: 'var(--accent)',
                              color: 'var(--accent-fg)',
                            }}
                          >
                            <Clock className="w-3.5 h-3.5" />
                            <span>
                              {postingComment ? t('postingComment') : t('queueFollowUpButton')}
                            </span>
                          </button>
                        ) : (
                          <button
                            type="button"
                            disabled={postingComment || (!commentBody.trim() && commentFiles.length === 0)}
                            onClick={() => handlePostComment(false)}
                            className="inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
                            style={{
                              backgroundColor: 'var(--accent)',
                              color: 'var(--accent-fg)',
                            }}
                          >
                            <Send className="w-3.5 h-3.5" />
                            <span>{postingComment ? t('postingComment') : t('postComment')}</span>
                          </button>
                        )}
                      </div>
                    </div>
                  </section>
                </div>
              )}

              {/* TAB 2: LIVE LOGS */}
              {activeTab === 'logs' && (
                <div className="p-4 sm:p-6 flex flex-col flex-1 min-h-0 gap-3">
                  <div className="flex flex-wrap items-center justify-between gap-2 shrink-0">
                    <div
                      className="inline-flex items-center rounded-lg border p-0.5 text-xs"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                      }}
                    >
                      {(
                        [
                          { id: 'all', label: t('logsFilterAll') },
                          { id: 'step', label: t('logsFilterStep') },
                          { id: 'stdout', label: t('logsFilterOutput') },
                          { id: 'stderr', label: t('logsFilterError') },
                        ] as const
                      ).map((f) => (
                        <button
                          key={f.id}
                          type="button"
                          onClick={() => setLogFilter(f.id)}
                          className="rounded-md px-2.5 py-1 font-medium transition-colors"
                          style={
                            logFilter === f.id
                              ? { backgroundColor: 'var(--bg-surface)', color: 'var(--text-primary)' }
                              : { color: 'var(--text-muted)' }
                          }
                        >
                          {f.label}
                        </button>
                      ))}
                    </div>

                    {openTaskLogs.length > 0 && (
                      <CopyButton value={allLogsText} label={t('logsCopyAll')} />
                    )}
                  </div>

                  <div className="relative flex-1 min-h-0 flex flex-col rounded-xl border overflow-hidden"
                    style={{
                      backgroundColor: 'var(--bg-terminal)',
                      borderColor: 'var(--border-subtle)',
                    }}
                  >
                    <div
                      ref={logsScrollRef}
                      onScroll={(e) => {
                        const el = e.currentTarget;
                        const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 48;
                        setStickToBottom(nearBottom);
                      }}
                      className="flex-1 min-h-0 overflow-y-auto overscroll-contain touch-pan-y p-3.5 font-mono text-xs leading-relaxed space-y-1 text-stone-200"
                    >
                      {openTaskLogsLoading && openTaskLogs.length === 0 ? (
                        <div className="text-stone-400">{t('loading')}</div>
                      ) : filteredLogs.length === 0 ? (
                        <div className="text-stone-400 py-8 text-center">
                          {task.status === 'in_progress'
                            ? t('logsEmptyRunning')
                            : t('logsEmptyIdle')}
                        </div>
                      ) : (
                        filteredLogs.map((entry) => {
                          const streamColor =
                            entry.stream === 'stderr'
                              ? '#f4978e'
                              : entry.stream === 'step'
                                ? '#8ecae6'
                                : entry.stream === 'system'
                                  ? '#e9c46a'
                                  : '#d6d3d1';

                          return (
                            <div key={entry.id} className="flex items-start gap-2.5 break-words">
                              <span className="text-stone-500 tabular-nums shrink-0 select-none">
                                {formatTimeShort(entry.created_at, locale)}
                              </span>
                              <span
                                className="uppercase text-[10px] w-11 shrink-0 pt-0.5 select-none"
                                style={{ color: streamColor }}
                              >
                                {entry.stream}
                              </span>
                              <span className="whitespace-pre-wrap break-words [overflow-wrap:anywhere] flex-1 min-w-0" style={{ color: entry.stream === 'stderr' ? '#f8b4ad' : '#e7e5e4' }}>
                                {entry.content}
                              </span>
                            </div>
                          );
                        })
                      )}
                      <div ref={logsEndRef} />
                    </div>

                    {!stickToBottom && filteredLogs.length > 0 && (
                      <button
                        type="button"
                        onClick={() => {
                          setStickToBottom(true);
                          if (logsScrollRef.current) {
                            logsScrollRef.current.scrollTop = logsScrollRef.current.scrollHeight;
                          }
                        }}
                        className="absolute bottom-3 right-3 inline-flex items-center gap-1 rounded-full px-3 py-1 text-xs font-medium"
                        style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                      >
                        <ArrowDown className="w-3 h-3" />
                        <span>{t('logsJumpLatest')}</span>
                      </button>
                    )}
                  </div>
                </div>
              )}

              {/* TAB 3: RUNS HISTORY */}
              {activeTab === 'runs' && (
                <div className="p-4 sm:p-6">
                  {runs.length === 0 ? (
                    <p className="text-sm text-center py-12" style={{ color: 'var(--text-muted)' }}>
                      {t('runsEmpty')}
                    </p>
                  ) : (
                    <div
                      className="rounded-xl border divide-y overflow-hidden"
                      style={{
                        backgroundColor: 'var(--bg-surface)',
                        borderColor: 'var(--border-subtle)',
                      }}
                    >
                      {runs.map((run) => {
                        const workerName = workerMap.get(run.worker_id) || run.worker_id;
                        return (
                          <div
                            key={run.id}
                            className="px-4 py-3 flex flex-wrap items-center justify-between gap-2 text-xs"
                            style={{ borderColor: 'var(--border-subtle)' }}
                          >
                            <div className="space-y-1 min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <RunnerBadge runner={run.runner_type} />
                                {run.model_tier && <ModelTierBadge tier={run.model_tier} compact />}
                                {(run.model || run.effort) && (
                                  <span
                                    className="inline-flex items-center rounded-md border px-1.5 py-0.5 font-mono text-[11px] leading-none"
                                    style={{
                                      backgroundColor: 'var(--bg-subtle)',
                                      borderColor: 'var(--border-subtle)',
                                      color: 'var(--text-secondary)',
                                    }}
                                  >
                                    {run.model || 'default'}
                                    {run.effort ? ` · ${run.effort}` : ''}
                                  </span>
                                )}
                                <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                                  {workerName}
                                </span>
                                <span
                                  className="rounded-full px-2 py-0.5 text-[11px] font-medium"
                                  style={
                                    run.status === 'interrupted'
                                      ? {
                                          backgroundColor: 'var(--status-input-bg)',
                                          color: 'var(--status-input-text)',
                                        }
                                      : {
                                          backgroundColor: 'var(--bg-subtle)',
                                          color: 'var(--text-secondary)',
                                        }
                                  }
                                >
                                  {run.status === 'running'
                                    ? t('runRunning')
                                    : run.status === 'interrupted'
                                      ? t('runInterrupted')
                                      : run.status}
                                </span>
                                {run.exit_code !== null && run.exit_code !== undefined && (
                                  <span className="font-mono tabular-nums" style={{ color: 'var(--text-muted)' }}>
                                    {t('runExitCode', { code: run.exit_code })}
                                  </span>
                                )}
                              </div>
                              {run.ai_session_id && (
                                <div className="font-mono text-[11px] truncate" style={{ color: 'var(--text-muted)' }}>
                                  {run.ai_session_id}
                                </div>
                              )}
                            </div>

                            <div className="text-right tabular-nums" style={{ color: 'var(--text-muted)' }}>
                              <div>{formatDateTime(run.started_at, locale)}</div>
                              {run.finished_at && (
                                <div className="text-[11px]">
                                  → {formatTimeShort(run.finished_at, locale)}
                                </div>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              )}
            </div>
          </>
        )}
      </aside>
    </div>
  );
}
