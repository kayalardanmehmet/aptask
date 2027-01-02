import { useMemo, useState, type FormEvent } from 'react';
import { AlertTriangle, Cpu, FolderGit2, Minus, Plus, Terminal, X } from 'lucide-react';
import * as api from '../lib/api';
import { formatRelativeTime, useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import { ConfirmInline } from './ui/ConfirmInline';
import { CopyButton } from './ui/CopyButton';
import { RunnerBadge, WorkerStatusDot } from './ui/Badges';

export function WorkersView() {
  const { locale, t } = useI18n();
  const { workers, projects, refreshWorkers, pushToast } = useAppStore();

  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState('');
  const [hostname, setHostname] = useState('');
  const [concurrency, setConcurrency] = useState(1);
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const [revealedToken, setRevealedToken] = useState<{ workerName: string; token: string } | null>(null);
  const [updatingWorkerId, setUpdatingWorkerId] = useState<string | null>(null);

  const componentLookup = useMemo(() => {
    const map = new Map<string, { projectName: string; componentName: string }>();
    for (const p of projects) {
      for (const c of p.components) {
        map.set(c.id, { projectName: p.name, componentName: c.name });
      }
    }
    return map;
  }, [projects]);

  const counts = useMemo(() => {
    let online = 0;
    let busy = 0;
    let offline = 0;
    for (const w of workers) {
      if (w.status === 'online') online += 1;
      else if (w.status === 'busy') busy += 1;
      else offline += 1;
    }
    return { online, busy, offline };
  }, [workers]);

  const handleCreateWorker = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setCreateError(null);
    setCreating(true);
    try {
      const res = await api.createWorker({
        name: name.trim(),
        hostname: hostname.trim(),
        max_concurrency: Math.max(1, concurrency),
      });
      await refreshWorkers();
      setRevealedToken({ workerName: res.worker.name, token: res.token });
      setShowCreate(false);
      setName('');
      setHostname('');
      setConcurrency(1);
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : t('unknownError'));
    } finally {
      setCreating(false);
    }
  };

  const handleUpdateConcurrency = async (workerId: string, workerName: string, nextValue: number) => {
    const clamped = Math.max(1, Math.min(8, nextValue));
    setUpdatingWorkerId(workerId);
    try {
      await api.updateWorker(workerId, { max_concurrency: clamped });
      await refreshWorkers();
      pushToast(t('workerConcurrencyUpdatedToast', { name: workerName, count: clamped }), 'success');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setUpdatingWorkerId(null);
    }
  };

  const handleDeleteWorker = async (workerId: string, workerName: string) => {
    try {
      await api.deleteWorker(workerId);
      await refreshWorkers();
      pushToast(t('workerDeletedToast', { name: workerName }), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const origin = typeof window !== 'undefined' ? window.location.origin : 'https://aptask.example.com';

  return (
    <div className="max-w-5xl mx-auto px-4 sm:px-6 py-6 pb-24 lg:pb-10 space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('workersTitle')}</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--text-secondary)' }}>
            {t('workersSubtitle')}
          </p>
        </div>

        <button
          type="button"
          onClick={() => setShowCreate(true)}
          className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium"
          style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
        >
          <Plus className="w-4 h-4" />
          <span>{t('registerWorkerButton')}</span>
        </button>
      </div>

      {/* Inline status summary strip (no hero-metric clutter) */}
      <div
        className="inline-flex flex-wrap items-center gap-4 rounded-xl border px-4 py-2.5 text-sm"
        style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
      >
        <div className="inline-flex items-center gap-2">
          <WorkerStatusDot status="online" />
          <span style={{ color: 'var(--text-secondary)' }}>{t('statOnline')}</span>
          <span className="font-semibold tabular-nums">{counts.online}</span>
        </div>
        <span style={{ color: 'var(--border-strong)' }}>·</span>
        <div className="inline-flex items-center gap-2">
          <WorkerStatusDot status="busy" />
          <span style={{ color: 'var(--text-secondary)' }}>{t('statBusy')}</span>
          <span className="font-semibold tabular-nums">{counts.busy}</span>
        </div>
        <span style={{ color: 'var(--border-strong)' }}>·</span>
        <div className="inline-flex items-center gap-2">
          <WorkerStatusDot status="offline" />
          <span style={{ color: 'var(--text-secondary)' }}>{t('statOffline')}</span>
          <span className="font-semibold tabular-nums">{counts.offline}</span>
        </div>
      </div>

      {/* Workers List */}
      {workers.length === 0 ? (
        <div
          className="rounded-2xl border px-6 py-14 text-center max-w-xl"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          <Cpu className="w-7 h-7 mx-auto mb-3" style={{ color: 'var(--text-muted)' }} />
          <h2 className="text-base font-semibold">{t('workersEmptyTitle')}</h2>
          <p className="mt-1.5 text-sm leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            {t('workersEmptyHint')}
          </p>
          <button
            type="button"
            onClick={() => setShowCreate(true)}
            className="mt-5 inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium"
            style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
          >
            <Plus className="w-4 h-4" />
            <span>{t('registerWorkerButton')}</span>
          </button>
        </div>
      ) : (
        <div
          className="rounded-2xl border divide-y overflow-hidden"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          {workers.map((worker) => (
            <div
              key={worker.id}
              className="p-4 sm:p-5 space-y-3"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="space-y-1 min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <WorkerStatusDot status={worker.status} />
                    <h2 className="text-sm font-semibold">{worker.name}</h2>
                    {worker.hostname && (
                      <span
                        className="font-mono text-xs"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {worker.hostname}
                      </span>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-3 text-xs" style={{ color: 'var(--text-muted)' }}>
                    <span>
                      {worker.last_seen_at
                        ? t('workerLastSeen', { time: formatRelativeTime(worker.last_seen_at, locale) })
                        : t('workerNeverSeen')}
                    </span>
                    <span>·</span>
                    <div className="inline-flex items-center gap-1.5">
                      <span>{t('workerConcurrencyLabel')}:</span>
                      <div
                        className="inline-flex items-center rounded-lg border overflow-hidden"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                        }}
                      >
                        <button
                          type="button"
                          disabled={updatingWorkerId === worker.id || worker.max_concurrency <= 1}
                          onClick={() =>
                            handleUpdateConcurrency(worker.id, worker.name, worker.max_concurrency - 1)
                          }
                          className="px-1.5 py-0.5 transition-colors disabled:opacity-40"
                          style={{ color: 'var(--text-primary)' }}
                          aria-label={t('decreaseConcurrency')}
                          title={t('decreaseConcurrency')}
                        >
                          <Minus className="w-3 h-3" />
                        </button>
                        <span
                          className="px-2 py-0.5 text-xs font-semibold tabular-nums border-x"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            color: 'var(--text-primary)',
                            backgroundColor: 'var(--bg-surface)',
                          }}
                        >
                          {worker.max_concurrency}
                        </span>
                        <button
                          type="button"
                          disabled={updatingWorkerId === worker.id || worker.max_concurrency >= 8}
                          onClick={() =>
                            handleUpdateConcurrency(worker.id, worker.name, worker.max_concurrency + 1)
                          }
                          className="px-1.5 py-0.5 transition-colors disabled:opacity-40"
                          style={{ color: 'var(--text-primary)' }}
                          aria-label={t('increaseConcurrency')}
                          title={t('increaseConcurrency')}
                        >
                          <Plus className="w-3 h-3" />
                        </button>
                      </div>
                    </div>
                  </div>
                </div>

                <ConfirmInline
                  prompt={t('workerDeleteConfirm', { name: worker.name })}
                  onConfirm={() => handleDeleteWorker(worker.id, worker.name)}
                />
              </div>

              {/* Bound Components */}
              <div className="pt-1">
                <div className="text-xs font-medium mb-1.5" style={{ color: 'var(--text-muted)' }}>
                  {t('workerBindingsHeading')}
                </div>
                {worker.bindings.length === 0 ? (
                  <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
                    {t('workerNoBindings')}
                  </p>
                ) : (
                  <div className="flex flex-wrap gap-2">
                    {worker.bindings.map((b) => {
                      const info = componentLookup.get(b.component_id);
                      return (
                        <div
                          key={b.id}
                          className="inline-flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs"
                          style={{
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-subtle)',
                          }}
                        >
                          <FolderGit2 className="w-3.5 h-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                          <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                            {info ? `${info.projectName} / ${info.componentName}` : b.component_id}
                          </span>
                          <RunnerBadge runner={b.runner_type} />
                          {b.local_path && (
                            <span
                              className="font-mono text-[11px] truncate max-w-[240px]"
                              style={{ color: 'var(--text-muted)' }}
                              title={b.local_path}
                            >
                              {b.local_path}
                            </span>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      {/* Create Worker Modal */}
      {showCreate && (
        <div
          className="fixed inset-0 z-50 flex items-end sm:items-center justify-center p-0 sm:p-4 bg-black/40"
          onClick={(e) => {
            if (e.target === e.currentTarget) setShowCreate(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="create-worker-title"
            className="w-full sm:max-w-md rounded-t-2xl sm:rounded-2xl border overflow-hidden"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
              boxShadow: 'var(--shadow-popover)',
            }}
          >
            <div
              className="flex items-center justify-between px-5 py-4 border-b"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <h2 id="create-worker-title" className="text-base font-semibold">
                {t('createWorkerTitle')}
              </h2>
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                className="p-1.5 rounded-lg"
                style={{ color: 'var(--text-muted)' }}
                aria-label={t('close')}
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <form onSubmit={handleCreateWorker} className="p-5 space-y-4">
              {createError && (
                <div
                  role="alert"
                  className="rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--status-danger-bg)',
                    borderColor: 'var(--status-danger-border)',
                    color: 'var(--status-danger-text)',
                  }}
                >
                  {createError}
                </div>
              )}

              <div>
                <label
                  htmlFor="worker-name"
                  className="block text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('workerNameLabel')}
                </label>
                <input
                  id="worker-name"
                  type="text"
                  required
                  autoFocus
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t('workerNamePlaceholder')}
                  className="w-full rounded-xl border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div className="sm:col-span-2">
                  <label
                    htmlFor="worker-hostname"
                    className="block text-xs font-medium mb-1.5"
                    style={{ color: 'var(--text-secondary)' }}
                  >
                    {t('workerHostnameLabel')}
                  </label>
                  <input
                    id="worker-hostname"
                    type="text"
                    value={hostname}
                    onChange={(e) => setHostname(e.target.value)}
                    placeholder={t('workerHostnamePlaceholder')}
                    className="w-full rounded-xl border px-3 py-2 text-sm font-mono"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-primary)',
                    }}
                  />
                </div>
                <div>
                  <label
                    htmlFor="worker-concurrency"
                    className="block text-xs font-medium mb-1.5"
                    style={{ color: 'var(--text-secondary)' }}
                  >
                    {t('workerConcurrencyLabel')}
                  </label>
                  <input
                    id="worker-concurrency"
                    type="number"
                    min={1}
                    max={8}
                    value={concurrency}
                    onChange={(e) => setConcurrency(Number(e.target.value) || 1)}
                    className="w-full rounded-xl border px-3 py-2 text-sm tabular-nums"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-primary)',
                    }}
                  />
                </div>
              </div>

              <div
                className="flex items-center justify-end gap-2 pt-3 border-t pb-safe"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <button
                  type="button"
                  onClick={() => setShowCreate(false)}
                  className="rounded-xl border px-3.5 py-2 text-sm font-medium"
                  style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
                >
                  {t('cancel')}
                </button>
                <button
                  type="submit"
                  disabled={creating || !name.trim()}
                  className="rounded-xl px-4 py-2 text-sm font-medium disabled:opacity-50"
                  style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                >
                  {creating ? t('creating') : t('create')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* One-Time Worker Token Reveal Dialog */}
      {revealedToken && (
        <div className="fixed inset-0 z-50 flex items-end sm:items-center justify-center p-0 sm:p-4 bg-black/45">
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="worker-token-title"
            className="w-full sm:max-w-lg rounded-t-2xl sm:rounded-2xl border overflow-hidden"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
              boxShadow: 'var(--shadow-popover)',
            }}
          >
            <div
              className="flex items-center justify-between px-5 py-4 border-b"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <h2 id="worker-token-title" className="text-base font-semibold">
                {t('workerTokenTitle')} · {revealedToken.workerName}
              </h2>
              <button
                type="button"
                onClick={() => setRevealedToken(null)}
                className="p-1.5 rounded-lg"
                style={{ color: 'var(--text-muted)' }}
                aria-label={t('close')}
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4">
              <div
                className="flex items-start gap-2.5 rounded-xl border px-3.5 py-2.5 text-xs leading-relaxed"
                style={{
                  backgroundColor: 'var(--status-input-bg)',
                  borderColor: 'var(--status-input-border)',
                  color: 'var(--status-input-text)',
                }}
              >
                <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
                <span>{t('workerTokenWarning')}</span>
              </div>

              <div
                className="flex items-center justify-between gap-2 rounded-xl border px-3 py-2.5"
                style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
              >
                <code className="font-mono text-xs break-all select-all">
                  {revealedToken.token}
                </code>
                <CopyButton value={revealedToken.token} />
              </div>

              <div>
                <div
                  className="flex items-center gap-1.5 text-xs font-medium mb-1.5"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  <Terminal className="w-3.5 h-3.5" />
                  <span>{t('workerSetupSteps')}</span>
                </div>
                {(() => {
                  const snippet = `aptask login --server ${origin} --token ${revealedToken.token}\naptask init\naptask service install`;
                  return (
                    <div
                      className="rounded-xl border overflow-hidden"
                      style={{
                        backgroundColor: 'var(--bg-terminal)',
                        borderColor: 'var(--border-subtle)',
                      }}
                    >
                      <div className="flex justify-end px-2.5 py-1.5 border-b border-white/10">
                        <CopyButton value={snippet} compact />
                      </div>
                      <pre className="p-3 font-mono text-xs text-stone-200 overflow-x-auto leading-relaxed">
                        {snippet}
                      </pre>
                    </div>
                  );
                })()}
              </div>

              <div className="flex justify-end pt-2 pb-safe">
                <button
                  type="button"
                  onClick={() => setRevealedToken(null)}
                  className="rounded-xl px-4 py-2 text-sm font-medium"
                  style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                >
                  {t('doneButton')}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
