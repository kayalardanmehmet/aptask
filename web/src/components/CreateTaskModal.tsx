import { useEffect, useMemo, useState, type ClipboardEvent } from 'react';
import { Archive, GitBranch, Link2, Play, X } from 'lucide-react';
import * as api from '../lib/api';
import { getEligibleParentTasks } from '../lib/dependencies';
import { useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type { DependencyMode, ModelTier, Project, Task, TaskPriority } from '../types/api';
import {
  AttachmentPicker,
  extractFilesFromClipboard,
  MAX_ATTACHMENT_BYTES,
} from './ui/AttachmentPicker';

interface CreateTaskModalProps {
  project: Project;
  initialComponentId?: string | null;
  onClose: () => void;
  onCreated: (task: Task) => void;
}

const PRIORITIES: TaskPriority[] = ['low', 'normal', 'high', 'urgent'];
const MODEL_TIERS: ModelTier[] = ['default', 'fast', 'balanced', 'deep'];

export function CreateTaskModal({
  project,
  initialComponentId,
  onClose,
  onCreated,
}: CreateTaskModalProps) {
  const { t } = useI18n();
  const { tasks, workers, workspaceSettings, upsertTaskLocal, pushToast } = useAppStore();

  const defaultCompId =
    (initialComponentId && project.components.some((c) => c.id === initialComponentId)
      ? initialComponentId
      : project.components[0]?.id) || '';

  const [componentId, setComponentId] = useState(defaultCompId);
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [priority, setPriority] = useState<TaskPriority>('normal');
  const [modelTier, setModelTier] = useState<ModelTier>('default');
  const [dependsOnTaskId, setDependsOnTaskId] = useState('');
  const [dependencyMode, setDependencyMode] = useState<DependencyMode>('wait_merge');
  const [assignedWorkerId, setAssignedWorkerId] = useState('');
  const [pendingFiles, setPendingFiles] = useState<File[]>([]);
  const [submittingMode, setSubmittingMode] = useState<'backlog' | 'ready' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const eligibleParents = useMemo(
    () => getEligibleParentTasks(tasks, componentId),
    [tasks, componentId]
  );

  const selectedParent = useMemo(
    () => eligibleParents.find((item) => item.id === dependsOnTaskId) ?? null,
    [eligibleParents, dependsOnTaskId]
  );

  // Clear dependency if component changes and selected parent doesn't belong to the new component.
  useEffect(() => {
    if (dependsOnTaskId && !eligibleParents.some((p) => p.id === dependsOnTaskId)) {
      setDependsOnTaskId('');
    }
  }, [dependsOnTaskId, eligibleParents]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [onClose]);

  const sortedWorkers = useMemo(() => {
    return [...workers].sort((a, b) => {
      const aBound = a.bindings.some((bind) => bind.component_id === componentId) ? 0 : 1;
      const bBound = b.bindings.some((bind) => bind.component_id === componentId) ? 0 : 1;
      if (aBound !== bBound) return aBound - bBound;
      const statusOrder = { online: 0, busy: 1, offline: 2 };
      return statusOrder[a.status] - statusOrder[b.status];
    });
  }, [workers, componentId]);

  const handlePaste = (e: ClipboardEvent) => {
    const pasted = extractFilesFromClipboard(e);
    if (pasted.length === 0) return;
    const valid: File[] = [];
    for (const f of pasted) {
      if (f.size > MAX_ATTACHMENT_BYTES) {
        setError(t('attachmentTooLarge', { name: f.name }));
        continue;
      }
      if (f.size > 0) valid.push(f);
    }
    if (valid.length > 0) {
      setPendingFiles((prev) => [...prev, ...valid]);
    }
  };

  const submitWithStatus = async (status: 'backlog' | 'ready') => {
    if (!componentId) {
      setError(t('noComponentError'));
      return;
    }
    if (!title.trim()) return;

    setError(null);
    setSubmittingMode(status);
    try {
      const hasFiles = pendingFiles.length > 0;
      // Create as backlog first when files are attached so online workers never claim before uploads finish.
      const initialStatus: 'backlog' | 'ready' = hasFiles && status === 'ready' ? 'backlog' : status;
      let task = await api.createTask({
        project_id: project.id,
        component_id: componentId,
        title: title.trim(),
        description: description.trim(),
        status: initialStatus,
        priority,
        model_tier: modelTier,
        depends_on_task_id: dependsOnTaskId || null,
        dependency_mode: dependsOnTaskId ? dependencyMode : 'wait_merge',
        assigned_worker_id: assignedWorkerId || null,
      });

      if (hasFiles) {
        try {
          await api.uploadTaskAttachments(task.id, pendingFiles);
        } catch (upErr) {
          upsertTaskLocal(task);
          pushToast(
            t('attachmentUploadPartialError', {
              error: upErr instanceof Error ? upErr.message : t('unknownError'),
            }),
            'error'
          );
          onCreated(task);
          return;
        }
        if (status === 'ready') {
          task = await api.updateTask(task.id, { status: 'ready' });
        }
      }

      upsertTaskLocal(task);
      pushToast(
        status === 'ready'
          ? t('taskCreatedReadyToast', { seq: task.seq_num })
          : t('taskCreatedBacklogToast', { seq: task.seq_num }),
        'success'
      );
      onCreated(task);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('unknownError'));
    } finally {
      setSubmittingMode(null);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-end sm:items-center justify-center p-0 sm:p-4 bg-black/40"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="create-task-title"
        className="w-full sm:max-w-xl rounded-t-2xl sm:rounded-2xl border max-h-[92vh] flex flex-col overflow-hidden"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
          boxShadow: 'var(--shadow-popover)',
        }}
        onPaste={handlePaste}
        onKeyDown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && title.trim() && !submittingMode) {
            e.preventDefault();
            submitWithStatus('ready');
          }
        }}
      >
        <div
          className="flex items-center justify-between px-5 py-4 border-b"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <div className="flex items-center gap-2 min-w-0">
            <h2 id="create-task-title" className="text-base font-semibold truncate">
              {t('createTaskTitle')}
            </h2>
            <span className="text-xs truncate" style={{ color: 'var(--text-muted)' }}>
              · {project.name}
            </span>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg"
            style={{ color: 'var(--text-muted)' }}
            aria-label={t('close')}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 overflow-y-auto space-y-4">
          {error && (
            <div
              role="alert"
              className="rounded-xl border px-3 py-2 text-sm"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {error}
            </div>
          )}

          <div>
            <label
              htmlFor="task-title-input"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('taskTitleLabel')}
            </label>
            <input
              id="task-title-input"
              type="text"
              required
              autoFocus
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder={t('taskTitlePlaceholder')}
              className="w-full rounded-xl border px-3.5 py-2.5 text-sm font-medium"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          <div>
            <label
              htmlFor="task-desc-input"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('taskDescriptionLabel')}
            </label>
            <textarea
              id="task-desc-input"
              rows={4}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t('taskDescriptionPlaceholder')}
              className="w-full rounded-xl border px-3.5 py-2.5 text-sm leading-relaxed resize-y"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          <div>
            <span className="block text-xs font-medium mb-1.5" style={{ color: 'var(--text-secondary)' }}>
              {t('attachmentsHeading')}
              {pendingFiles.length > 0 && ` (${pendingFiles.length})`}
            </span>
            <AttachmentPicker
              files={pendingFiles}
              onChange={setPendingFiles}
              onError={(msg) => setError(msg)}
              disabled={submittingMode !== null}
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
            <div>
              <label
                htmlFor="task-component-select"
                className="block text-xs font-medium mb-1.5"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('taskComponentLabel')}
              </label>
              <select
                id="task-component-select"
                value={componentId}
                onChange={(e) => setComponentId(e.target.value)}
                className="w-full rounded-xl border px-3 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              >
                {project.components.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name} ({c.default_branch})
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label
                htmlFor="task-worker-select"
                className="block text-xs font-medium mb-1.5"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('taskAssignWorkerLabel')}
              </label>
              <select
                id="task-worker-select"
                value={assignedWorkerId}
                onChange={(e) => setAssignedWorkerId(e.target.value)}
                className="w-full rounded-xl border px-3 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              >
                <option value="">{t('anyEligibleWorker')}</option>
                {sortedWorkers.map((w) => {
                  const isBound = w.bindings.some((b) => b.component_id === componentId);
                  return (
                    <option key={w.id} value={w.id}>
                      {w.name} ({w.status}
                      {isBound ? ' · bound' : ''})
                    </option>
                  );
                })}
              </select>
            </div>
          </div>

          <div>
            <span className="block text-xs font-medium mb-1.5" style={{ color: 'var(--text-secondary)' }}>
              {t('taskPriorityLabel')}
            </span>
            <div
              className="grid grid-cols-4 rounded-xl border p-1 gap-1"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              {PRIORITIES.map((p) => {
                const active = priority === p;
                return (
                  <button
                    key={p}
                    type="button"
                    onClick={() => setPriority(p)}
                    className="rounded-lg py-1.5 text-xs font-medium transition-colors"
                    style={
                      active
                        ? {
                            backgroundColor: 'var(--bg-surface)',
                            color: 'var(--text-primary)',
                            border: '1px solid var(--border-subtle)',
                          }
                        : { color: 'var(--text-muted)', border: '1px solid transparent' }
                    }
                  >
                    {t(`priority_${p}`)}
                  </button>
                );
              })}
            </div>
          </div>

          <div>
            <span className="block text-xs font-medium mb-1.5" style={{ color: 'var(--text-secondary)' }}>
              {t('modelTierLabel')}
            </span>
            <div
              className="grid grid-cols-2 sm:grid-cols-4 rounded-xl border p-1 gap-1"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              {MODEL_TIERS.map((tier) => {
                const active = modelTier === tier;
                const label =
                  tier === 'default'
                    ? t('modelTierDefaultWithValue', {
                        tier: t(`modelTier_${workspaceSettings.default_model_tier}`),
                      })
                    : t(`modelTier_${tier}`);
                return (
                  <button
                    key={tier}
                    type="button"
                    onClick={() => setModelTier(tier)}
                    className="rounded-lg px-2 py-1.5 text-xs font-medium transition-colors truncate"
                    style={
                      active
                        ? {
                            backgroundColor: 'var(--bg-surface)',
                            color: 'var(--text-primary)',
                            border: '1px solid var(--border-subtle)',
                          }
                        : { color: 'var(--text-muted)', border: '1px solid transparent' }
                    }
                    title={label}
                  >
                    {label}
                  </button>
                );
              })}
            </div>
          </div>

          {eligibleParents.length > 0 && (
            <div
              className="rounded-xl border p-3.5 space-y-3"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div>
                <label
                  htmlFor="task-depends-on-select"
                  className="flex items-center gap-1.5 text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  <Link2 className="w-3.5 h-3.5" />
                  <span>{t('dependsOnLabel')}</span>
                </label>
                <select
                  id="task-depends-on-select"
                  value={dependsOnTaskId}
                  onChange={(e) => setDependsOnTaskId(e.target.value)}
                  className="w-full rounded-xl border px-3 py-2 text-sm"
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

              {selectedParent && (
                <div className="space-y-1.5">
                  <span className="block text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                    {t('dependencyModeLabel')}
                  </span>
                  <div
                    className="grid grid-cols-1 sm:grid-cols-2 rounded-xl border p-1 gap-1"
                    style={{
                      backgroundColor: 'var(--bg-surface)',
                      borderColor: 'var(--border-subtle)',
                    }}
                  >
                    {(
                      [
                        { id: 'wait_merge', label: t('dependencyModeWaitMerge') },
                        { id: 'stack_branch', label: t('dependencyModeStackBranch') },
                      ] as const
                    ).map((opt) => {
                      const active = dependencyMode === opt.id;
                      return (
                        <button
                          key={opt.id}
                          type="button"
                          onClick={() => setDependencyMode(opt.id)}
                          className="inline-flex items-center justify-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors"
                          style={
                            active
                              ? {
                                  backgroundColor: 'var(--accent-soft)',
                                  color: 'var(--accent-text)',
                                  border: '1px solid var(--accent-soft-border)',
                                }
                              : { color: 'var(--text-muted)', border: '1px solid transparent' }
                          }
                        >
                          {opt.id === 'stack_branch' && <GitBranch className="w-3 h-3 shrink-0" />}
                          <span className="truncate">{opt.label}</span>
                        </button>
                      );
                    })}
                  </div>
                  <p className="text-[11px] leading-snug" style={{ color: 'var(--text-muted)' }}>
                    {dependencyMode === 'stack_branch'
                      ? t('dependencyModeStackBranchHint', { seq: selectedParent.seq_num })
                      : t('dependencyModeWaitMergeHint', { seq: selectedParent.seq_num })}
                  </p>
                </div>
              )}
            </div>
          )}
        </div>

        <div
          className="flex flex-wrap items-center justify-end gap-2 px-5 py-3.5 border-t pb-safe"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-rail)' }}
        >
          <button
            type="button"
            disabled={submittingMode !== null || !title.trim() || !componentId}
            onClick={() => submitWithStatus('backlog')}
            className="inline-flex items-center gap-1.5 rounded-xl border px-3.5 py-2 text-sm font-medium transition-colors disabled:opacity-50"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-strong)',
              color: 'var(--text-primary)',
            }}
          >
            <Archive className="w-4 h-4" />
            <span>{submittingMode === 'backlog' ? t('saving') : t('saveToBacklog')}</span>
          </button>

          <button
            type="button"
            disabled={submittingMode !== null || !title.trim() || !componentId}
            onClick={() => submitWithStatus('ready')}
            className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium transition-opacity disabled:opacity-50"
            style={{
              backgroundColor: 'var(--accent)',
              color: 'var(--accent-fg)',
            }}
          >
            <Play className="w-4 h-4" />
            <span>{submittingMode === 'ready' ? t('creating') : t('createAndQueue')}</span>
          </button>
        </div>
      </div>
    </div>
  );
}
