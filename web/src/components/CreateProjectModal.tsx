import { useState, type FormEvent } from 'react';
import { Plus, Trash2, X } from 'lucide-react';
import * as api from '../lib/api';
import { useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type { Project } from '../types/api';

interface ComponentDraft {
  name: string;
  default_branch: string;
}

interface CreateProjectModalProps {
  onClose: () => void;
  onCreated: (project: Project) => void;
}

export function CreateProjectModal({ onClose, onCreated }: CreateProjectModalProps) {
  const { t } = useI18n();
  const { refreshProjects, pushToast } = useAppStore();

  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [components, setComponents] = useState<ComponentDraft[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setError(null);
    setSubmitting(true);
    try {
      const validComponents = components
        .map((c) => ({
          name: c.name.trim(),
          default_branch: c.default_branch.trim() || 'main',
        }))
        .filter((c) => c.name.length > 0);

      const project = await api.createProject({
        name: name.trim(),
        description: description.trim(),
        create_default_component: validComponents.length === 0,
        components: validComponents.length > 0 ? validComponents : undefined,
      });
      await refreshProjects();
      pushToast(t('projectCreatedToast', { name: project.name }), 'success');
      onCreated(project);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('unknownError'));
    } finally {
      setSubmitting(false);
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
        aria-labelledby="create-project-title"
        className="w-full sm:max-w-lg rounded-t-2xl sm:rounded-2xl border max-h-[90vh] flex flex-col overflow-hidden"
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
          <h2 id="create-project-title" className="text-base font-semibold">
            {t('createProjectTitle')}
          </h2>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg transition-colors"
            style={{ color: 'var(--text-muted)' }}
            aria-label={t('close')}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-5 overflow-y-auto space-y-4">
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
              htmlFor="project-name-input"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('projectNameLabel')}
            </label>
            <input
              id="project-name-input"
              type="text"
              required
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t('projectNamePlaceholder')}
              className="w-full rounded-xl border px-3 py-2 text-sm"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          <div>
            <label
              htmlFor="project-desc-input"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('projectDescLabel')}
            </label>
            <textarea
              id="project-desc-input"
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t('projectDescPlaceholder')}
              className="w-full rounded-xl border px-3 py-2 text-sm resize-none"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          <div>
            <div className="flex items-center justify-between mb-1.5">
              <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('initialComponentsLabel')}
              </span>
              <button
                type="button"
                onClick={() => setComponents((prev) => [...prev, { name: '', default_branch: 'main' }])}
                className="inline-flex items-center gap-1 text-xs font-medium"
                style={{ color: 'var(--accent-text)' }}
              >
                <Plus className="w-3.5 h-3.5" />
                {t('addComponentRow')}
              </button>
            </div>
            <p className="text-xs mb-2.5" style={{ color: 'var(--text-muted)' }}>
              {t('initialComponentsHint')}
            </p>

            {components.length > 0 && (
              <div className="space-y-2">
                {components.map((comp, idx) => (
                  <div key={idx} className="flex items-center gap-2">
                    <input
                      type="text"
                      value={comp.name}
                      onChange={(e) =>
                        setComponents((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item))
                        )
                      }
                      placeholder={t('componentNamePlaceholder')}
                      className="flex-1 rounded-lg border px-2.5 py-1.5 text-sm"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                        color: 'var(--text-primary)',
                      }}
                    />
                    <input
                      type="text"
                      value={comp.default_branch}
                      onChange={(e) =>
                        setComponents((prev) =>
                          prev.map((item, i) =>
                            i === idx ? { ...item, default_branch: e.target.value } : item
                          )
                        )
                      }
                      placeholder={t('componentBranchPlaceholder')}
                      className="w-24 rounded-lg border px-2.5 py-1.5 text-sm font-mono"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                        color: 'var(--text-primary)',
                      }}
                    />
                    <button
                      type="button"
                      onClick={() => setComponents((prev) => prev.filter((_, i) => i !== idx))}
                      className="p-1.5 rounded-lg"
                      style={{ color: 'var(--text-muted)' }}
                      aria-label={t('delete')}
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div
            className="flex items-center justify-end gap-2 pt-3 border-t pb-safe"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <button
              type="button"
              onClick={onClose}
              className="rounded-xl border px-3.5 py-2 text-sm font-medium"
              style={{
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              {t('cancel')}
            </button>
            <button
              type="submit"
              disabled={submitting || !name.trim()}
              className="rounded-xl px-4 py-2 text-sm font-medium transition-opacity disabled:opacity-50"
              style={{
                backgroundColor: 'var(--accent)',
                color: 'var(--accent-fg)',
              }}
            >
              {submitting ? t('creating') : t('create')}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
