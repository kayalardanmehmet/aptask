import { useEffect, useState, type FormEvent } from 'react';
import { GitBranch, Plus, RotateCcw, Save } from 'lucide-react';
import * as api from '../lib/api';
import { useI18n } from '../i18n';
import { useAppStore } from '../store/AppStore';
import type {
  ComponentItem,
  ConcreteModelTier,
  Project,
  ReasoningEffort,
  RunnerTierMap,
  RunnerType,
  WorkspaceSettings,
} from '../types/api';
import { ModelTierBadge, RunnerBadge } from './ui/Badges';
import { ConfirmInline } from './ui/ConfirmInline';
import { CopyButton } from './ui/CopyButton';

interface ProjectSettingsViewProps {
  project: Project | null;
  onProjectDeleted: () => void;
}

const CONCRETE_TIERS: ConcreteModelTier[] = ['fast', 'balanced', 'deep'];
const RUNNERS: RunnerType[] = ['agy', 'claude'];
const EFFORT_OPTIONS: { value: ReasoningEffort; key: 'effortOption_default' | 'effortOption_none' | 'effortOption_low' | 'effortOption_medium' | 'effortOption_high' | 'effortOption_xhigh' | 'effortOption_max' }[] = [
  { value: '', key: 'effortOption_default' },
  { value: 'none', key: 'effortOption_none' },
  { value: 'low', key: 'effortOption_low' },
  { value: 'medium', key: 'effortOption_medium' },
  { value: 'high', key: 'effortOption_high' },
  { value: 'xhigh', key: 'effortOption_xhigh' },
  { value: 'max', key: 'effortOption_max' },
];

function cloneWorkspaceSettings(ws: WorkspaceSettings): WorkspaceSettings {
  return {
    default_model_tier: ws.default_model_tier,
    runner_tiers: {
      agy: {
        fast: { ...ws.runner_tiers.agy.fast },
        balanced: { ...ws.runner_tiers.agy.balanced },
        deep: { ...ws.runner_tiers.agy.deep },
      },
      claude: {
        fast: { ...ws.runner_tiers.claude.fast },
        balanced: { ...ws.runner_tiers.claude.balanced },
        deep: { ...ws.runner_tiers.claude.deep },
      },
    },
  };
}

export function ProjectSettingsView({ project, onProjectDeleted }: ProjectSettingsViewProps) {
  const { t } = useI18n();
  const {
    user,
    workers,
    workspaceSettings,
    workspaceSettingDefaults,
    setWorkspaceSettingsLocal,
    refreshProjects,
    pushToast,
  } = useAppStore();

  const isAdmin = user?.role === 'admin';
  const [wsDraft, setWsDraft] = useState<WorkspaceSettings>(() =>
    cloneWorkspaceSettings(workspaceSettings)
  );
  const [savingWs, setSavingWs] = useState(false);

  const [projName, setProjName] = useState(project?.name ?? '');
  const [projDesc, setProjDesc] = useState(project?.description ?? '');
  const [savingProj, setSavingProj] = useState(false);

  // Add component form
  const [addingComp, setAddingComp] = useState(false);
  const [newCompName, setNewCompName] = useState('');
  const [newCompSlug, setNewCompSlug] = useState('');
  const [newCompRepo, setNewCompRepo] = useState('');
  const [newCompBranch, setNewCompBranch] = useState('main');
  const [savingNewComp, setSavingNewComp] = useState(false);

  // Edit component state
  const [editingCompId, setEditingCompId] = useState<string | null>(null);
  const [editCompName, setEditCompName] = useState('');
  const [editCompRepo, setEditCompRepo] = useState('');
  const [editCompBranch, setEditCompBranch] = useState('main');
  const [savingEditComp, setSavingEditComp] = useState(false);

  useEffect(() => {
    setWsDraft(cloneWorkspaceSettings(workspaceSettings));
  }, [workspaceSettings]);

  useEffect(() => {
    setProjName(project?.name ?? '');
    setProjDesc(project?.description ?? '');
    setEditingCompId(null);
    setAddingComp(false);
  }, [project?.id, project?.name, project?.description]);

  const updateRunnerTierField = (
    runner: RunnerType,
    tier: ConcreteModelTier,
    field: 'model' | 'effort',
    value: string
  ) => {
    setWsDraft((prev) => ({
      ...prev,
      runner_tiers: {
        ...prev.runner_tiers,
        [runner]: {
          ...prev.runner_tiers[runner],
          [tier]: {
            ...prev.runner_tiers[runner][tier],
            [field]: value,
          },
        } as RunnerTierMap,
      },
    }));
  };

  const handleSaveWorkspaceSettings = async (e: FormEvent) => {
    e.preventDefault();
    if (!isAdmin) return;
    setSavingWs(true);
    try {
      const res = await api.updateWorkspaceSettings({
        default_model_tier: wsDraft.default_model_tier,
        runner_tiers: wsDraft.runner_tiers,
      });
      setWorkspaceSettingsLocal(res.settings);
      pushToast(t('workspaceSettingsSavedToast'), 'success');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingWs(false);
    }
  };

  const handleResetWorkspaceDefaults = async () => {
    if (!isAdmin) return;
    setSavingWs(true);
    try {
      const defaults = cloneWorkspaceSettings(workspaceSettingDefaults);
      const res = await api.updateWorkspaceSettings({
        default_model_tier: defaults.default_model_tier,
        runner_tiers: defaults.runner_tiers,
      });
      setWorkspaceSettingsLocal(res.settings);
      setWsDraft(cloneWorkspaceSettings(res.settings));
      pushToast(t('workspaceSettingsResetToast'), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingWs(false);
    }
  };

  const handleSaveProject = async (e: FormEvent) => {
    e.preventDefault();
    if (!project || !projName.trim()) return;
    setSavingProj(true);
    try {
      await api.updateProject(project.id, {
        name: projName.trim(),
        description: projDesc.trim(),
      });
      await refreshProjects();
      pushToast(t('projectUpdatedToast'), 'success');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingProj(false);
    }
  };

  const handleAddComponent = async (e: FormEvent) => {
    e.preventDefault();
    if (!project || !newCompName.trim()) return;
    setSavingNewComp(true);
    try {
      const comp = await api.createComponent(project.id, {
        name: newCompName.trim(),
        slug: newCompSlug.trim() || undefined,
        repo_url: newCompRepo.trim(),
        default_branch: newCompBranch.trim() || 'main',
      });
      await refreshProjects();
      pushToast(t('componentCreatedToast', { name: comp.name }), 'success');
      setNewCompName('');
      setNewCompSlug('');
      setNewCompRepo('');
      setNewCompBranch('main');
      setAddingComp(false);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingNewComp(false);
    }
  };

  const startEditComponent = (comp: ComponentItem) => {
    setEditingCompId(comp.id);
    setEditCompName(comp.name);
    setEditCompRepo(comp.repo_url);
    setEditCompBranch(comp.default_branch || 'main');
  };

  const handleSaveComponent = async (e: FormEvent, compId: string) => {
    e.preventDefault();
    if (!editCompName.trim()) return;
    setSavingEditComp(true);
    try {
      const updated = await api.updateComponent(compId, {
        name: editCompName.trim(),
        repo_url: editCompRepo.trim(),
        default_branch: editCompBranch.trim() || 'main',
      });
      await refreshProjects();
      pushToast(t('componentUpdatedToast', { name: updated.name }), 'success');
      setEditingCompId(null);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setSavingEditComp(false);
    }
  };

  const handleDeleteComponent = async (comp: ComponentItem) => {
    try {
      await api.deleteComponent(comp.id);
      await refreshProjects();
      pushToast(t('componentDeletedToast', { name: comp.name }), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const handleDeleteProject = async () => {
    if (!project) return;
    const name = project.name;
    try {
      await api.deleteProject(project.id);
      await refreshProjects();
      pushToast(t('projectDeletedToast', { name }), 'info');
      onProjectDeleted();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    }
  };

  const boundCountFor = (compId: string) =>
    workers.filter((w) => w.bindings.some((b) => b.component_id === compId)).length;

  return (
    <div className="max-w-3xl mx-auto px-4 sm:px-6 py-6 pb-24 lg:pb-12 space-y-8">
      {/* Workspace Settings (Global, above Project Settings) */}
      <section className="space-y-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('workspaceSettingsHeading')}</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--text-secondary)' }}>
            {t('workspaceSettingsSubtitle')}
          </p>
        </div>

        <form
          onSubmit={handleSaveWorkspaceSettings}
          className="rounded-2xl border p-5 space-y-5"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          {/* Default Model Tier */}
          <div>
            <span
              className="block text-xs font-semibold mb-2"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('defaultModelTierLabel')}
            </span>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
              {CONCRETE_TIERS.map((tier) => {
                const active = wsDraft.default_model_tier === tier;
                return (
                  <button
                    key={tier}
                    type="button"
                    disabled={!isAdmin || savingWs}
                    onClick={() =>
                      setWsDraft((prev) => ({ ...prev, default_model_tier: tier }))
                    }
                    className="rounded-xl border p-3 text-left transition-colors disabled:cursor-default"
                    style={
                      active
                        ? {
                            backgroundColor: 'var(--accent-soft)',
                            borderColor: 'var(--accent)',
                          }
                        : {
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-subtle)',
                          }
                    }
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span
                        className="text-sm font-semibold"
                        style={{
                          color: active ? 'var(--accent-text)' : 'var(--text-primary)',
                        }}
                      >
                        {t(`modelTier_${tier}`)}
                      </span>
                      <ModelTierBadge tier={tier} compact />
                    </div>
                    <p
                      className="mt-1 text-xs leading-snug"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      {t(`modelTierDesc_${tier}`)}
                    </p>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Runner Model & Effort Mappings */}
          <div className="pt-4 border-t space-y-3" style={{ borderColor: 'var(--border-subtle)' }}>
            <div>
              <h2 className="text-xs font-semibold" style={{ color: 'var(--text-secondary)' }}>
                {t('runnerTierMappingsHeading')}
              </h2>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('runnerTierMappingsHint')}
              </p>
            </div>

            <div className="grid grid-cols-1 gap-3.5">
              {RUNNERS.map((runner) => {
                const tierMap = wsDraft.runner_tiers[runner];
                return (
                  <div
                    key={runner}
                    className="rounded-xl border p-3.5 space-y-2.5"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <RunnerBadge runner={runner} />
                      <div
                        className="hidden sm:grid sm:grid-cols-[96px_1fr_132px] gap-2 flex-1 max-w-xl text-[11px] font-medium"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        <span />
                        <span>{t('modelColumnLabel')}</span>
                        <span>{t('effortColumnLabel')}</span>
                      </div>
                    </div>

                    <div className="space-y-2">
                      {CONCRETE_TIERS.map((tier) => {
                        const spec = tierMap[tier];
                        return (
                          <div
                            key={tier}
                            className="grid grid-cols-1 sm:grid-cols-[96px_1fr_132px] gap-2 items-center"
                          >
                            <div>
                              <ModelTierBadge tier={tier} />
                            </div>
                            <input
                              type="text"
                              aria-label={`${runner} ${tier} ${t('modelColumnLabel')}`}
                              disabled={!isAdmin || savingWs}
                              value={spec.model}
                              onChange={(e) =>
                                updateRunnerTierField(runner, tier, 'model', e.target.value)
                              }
                              className="w-full rounded-lg border px-2.5 py-1.5 font-mono text-xs disabled:opacity-75"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-primary)',
                              }}
                            />
                            <select
                              aria-label={`${runner} ${tier} ${t('effortColumnLabel')}`}
                              disabled={!isAdmin || savingWs}
                              value={spec.effort}
                              onChange={(e) =>
                                updateRunnerTierField(runner, tier, 'effort', e.target.value)
                              }
                              className="w-full rounded-lg border px-2 py-1.5 text-xs font-medium disabled:opacity-75"
                              style={{
                                backgroundColor: 'var(--bg-surface)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-primary)',
                              }}
                            >
                              {EFFORT_OPTIONS.filter(
                                (opt) => !(runner === 'claude' && opt.value === 'none')
                              ).map((opt) => (
                                <option key={opt.value || 'default'} value={opt.value}>
                                  {t(opt.key)}
                                </option>
                              ))}
                            </select>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>

          {isAdmin ? (
            <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
              <button
                type="button"
                disabled={savingWs}
                onClick={handleResetWorkspaceDefaults}
                className="inline-flex items-center gap-1.5 rounded-xl border px-3 py-2 text-xs font-medium disabled:opacity-50"
                style={{
                  borderColor: 'var(--border-strong)',
                  color: 'var(--text-secondary)',
                  backgroundColor: 'var(--bg-surface)',
                }}
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span>{t('resetDefaultsButton')}</span>
              </button>
              <button
                type="submit"
                disabled={savingWs}
                className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium disabled:opacity-50"
                style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
              >
                <Save className="w-4 h-4" />
                <span>{savingWs ? t('saving') : t('save')}</span>
              </button>
            </div>
          ) : (
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('workspaceSettingsAdminHint')}
            </p>
          )}
        </form>
      </section>

      {project && (
        <>
          <div className="pt-4 border-t" style={{ borderColor: 'var(--border-subtle)' }}>
            <h2 className="text-lg font-semibold tracking-tight">{t('settingsTitle')}</h2>
            <p className="mt-1 text-sm" style={{ color: 'var(--text-secondary)' }}>
              {t('settingsSubtitle')}
            </p>
          </div>

      {/* Project Details */}
      <section className="space-y-3">
        <h2 className="text-sm font-semibold">{t('projectDetailsHeading')}</h2>
        <form
          onSubmit={handleSaveProject}
          className="rounded-2xl border p-5 space-y-4"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          <div>
            <label
              htmlFor="settings-proj-name"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('projectNameLabel')}
            </label>
            <input
              id="settings-proj-name"
              type="text"
              required
              value={projName}
              onChange={(e) => setProjName(e.target.value)}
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
              htmlFor="settings-proj-desc"
              className="block text-xs font-medium mb-1.5"
              style={{ color: 'var(--text-secondary)' }}
            >
              {t('projectDescLabel')}
            </label>
            <textarea
              id="settings-proj-desc"
              rows={2}
              value={projDesc}
              onChange={(e) => setProjDesc(e.target.value)}
              className="w-full rounded-xl border px-3 py-2 text-sm resize-none"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            />
          </div>

          <div className="flex items-center justify-between pt-1">
            <span className="font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
              slug: {project.slug}
            </span>
            <button
              type="submit"
              disabled={savingProj || !projName.trim()}
              className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2 text-sm font-medium disabled:opacity-50"
              style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
            >
              <Save className="w-4 h-4" />
              <span>{savingProj ? t('saving') : t('save')}</span>
            </button>
          </div>
        </form>
      </section>

      {/* Components */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold">{t('componentsHeading')}</h2>
            <p className="text-xs mt-0.5" style={{ color: 'var(--text-muted)' }}>
              {t('componentsHint')}
            </p>
          </div>
          {!addingComp && (
            <button
              type="button"
              onClick={() => setAddingComp(true)}
              className="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-xs font-medium"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-strong)',
                color: 'var(--text-primary)',
              }}
            >
              <Plus className="w-3.5 h-3.5" />
              <span>{t('addComponentButton')}</span>
            </button>
          )}
        </div>

        {addingComp && (
          <form
            onSubmit={handleAddComponent}
            className="rounded-2xl border p-4 space-y-3"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--accent-soft-border)' }}
          >
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                  {t('componentNameLabel')}
                </label>
                <input
                  type="text"
                  required
                  autoFocus
                  value={newCompName}
                  onChange={(e) => setNewCompName(e.target.value)}
                  placeholder={t('componentNamePlaceholder')}
                  className="w-full rounded-lg border px-3 py-1.5 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
              <div>
                <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                  {t('componentSlugLabel')}
                </label>
                <input
                  type="text"
                  value={newCompSlug}
                  onChange={(e) => setNewCompSlug(e.target.value)}
                  placeholder="backend"
                  className="w-full rounded-lg border px-3 py-1.5 text-sm font-mono"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
              <div>
                <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                  {t('componentRepoLabel')}
                </label>
                <input
                  type="text"
                  value={newCompRepo}
                  onChange={(e) => setNewCompRepo(e.target.value)}
                  placeholder={t('componentRepoPlaceholder')}
                  className="w-full rounded-lg border px-3 py-1.5 text-sm"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
              <div>
                <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                  {t('componentBranchLabel')}
                </label>
                <input
                  type="text"
                  value={newCompBranch}
                  onChange={(e) => setNewCompBranch(e.target.value)}
                  placeholder="main"
                  className="w-full rounded-lg border px-3 py-1.5 text-sm font-mono"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                />
              </div>
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setAddingComp(false)}
                className="rounded-lg px-3 py-1.5 text-xs font-medium"
                style={{ color: 'var(--text-secondary)' }}
              >
                {t('cancel')}
              </button>
              <button
                type="submit"
                disabled={savingNewComp || !newCompName.trim()}
                className="rounded-lg px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
                style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
              >
                {savingNewComp ? t('creating') : t('addComponentButton')}
              </button>
            </div>
          </form>
        )}

        <div
          className="rounded-2xl border divide-y overflow-hidden"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          {project.components.map((comp) => {
            const isEditing = editingCompId === comp.id;
            const boundCount = boundCountFor(comp.id);

            if (isEditing) {
              return (
                <form
                  key={comp.id}
                  onSubmit={(e) => handleSaveComponent(e, comp.id)}
                  className="p-4 space-y-3"
                  style={{ borderColor: 'var(--border-subtle)' }}
                >
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                    <div>
                      <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                        {t('componentNameLabel')}
                      </label>
                      <input
                        type="text"
                        required
                        autoFocus
                        value={editCompName}
                        onChange={(e) => setEditCompName(e.target.value)}
                        className="w-full rounded-lg border px-2.5 py-1.5 text-sm"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                        {t('componentRepoLabel')}
                      </label>
                      <input
                        type="text"
                        value={editCompRepo}
                        onChange={(e) => setEditCompRepo(e.target.value)}
                        className="w-full rounded-lg border px-2.5 py-1.5 text-sm"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium mb-1" style={{ color: 'var(--text-secondary)' }}>
                        {t('componentBranchLabel')}
                      </label>
                      <input
                        type="text"
                        value={editCompBranch}
                        onChange={(e) => setEditCompBranch(e.target.value)}
                        className="w-full rounded-lg border px-2.5 py-1.5 text-sm font-mono"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      />
                    </div>
                  </div>
                  <div className="flex justify-end gap-2">
                    <button
                      type="button"
                      onClick={() => setEditingCompId(null)}
                      className="rounded-lg px-3 py-1.5 text-xs font-medium"
                      style={{ color: 'var(--text-secondary)' }}
                    >
                      {t('cancel')}
                    </button>
                    <button
                      type="submit"
                      disabled={savingEditComp || !editCompName.trim()}
                      className="rounded-lg px-3 py-1.5 text-xs font-medium"
                      style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
                    >
                      {savingEditComp ? t('saving') : t('save')}
                    </button>
                  </div>
                </form>
              );
            }

            return (
              <div
                key={comp.id}
                className="p-4 flex flex-wrap items-center justify-between gap-3"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <div className="space-y-1 min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-semibold">{comp.name}</span>
                    <span
                      className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[11px]"
                      style={{
                        backgroundColor: 'var(--bg-subtle)',
                        borderColor: 'var(--border-subtle)',
                        color: 'var(--text-secondary)',
                      }}
                    >
                      <GitBranch className="w-3 h-3" />
                      {comp.default_branch}
                    </span>
                    <span className="text-xs tabular-nums" style={{ color: 'var(--text-muted)' }}>
                      {t('componentBoundWorkers', { count: boundCount })}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
                    <code className="font-mono">{comp.id}</code>
                    {comp.repo_url && (
                      <>
                        <span>·</span>
                        <span className="truncate max-w-xs">{comp.repo_url}</span>
                      </>
                    )}
                  </div>
                </div>

                <div className="flex items-center gap-1.5">
                  <CopyButton value={comp.id} compact />
                  <button
                    type="button"
                    onClick={() => startEditComponent(comp)}
                    className="rounded-lg border px-2.5 py-1.5 text-xs font-medium"
                    style={{
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-secondary)',
                    }}
                  >
                    {t('edit')}
                  </button>
                  <ConfirmInline
                    prompt={t('componentDeleteConfirm', { name: comp.name })}
                    onConfirm={() => handleDeleteComponent(comp)}
                    iconOnly
                  />
                </div>
              </div>
            );
          })}
        </div>
      </section>

      {/* Danger Zone */}
      <section className="space-y-3">
        <h2 className="text-sm font-semibold" style={{ color: 'var(--status-danger-text)' }}>
          {t('dangerZoneHeading')}
        </h2>
        <div
          className="rounded-2xl border p-4 sm:p-5 flex flex-wrap items-center justify-between gap-4"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--status-danger-border)',
          }}
        >
          <p className="text-sm max-w-lg" style={{ color: 'var(--text-secondary)' }}>
            {t('deleteProjectDescription')}
          </p>
          <ConfirmInline
            prompt={t('deleteProjectConfirm', { name: project.name })}
            triggerLabel={t('deleteProjectButton')}
            onConfirm={handleDeleteProject}
          />
        </div>
      </section>
        </>
      )}
    </div>
  );
}
