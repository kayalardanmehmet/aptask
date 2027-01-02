import { useEffect, useMemo, useState } from 'react';
import {
  Cpu,
  FolderKanban,
  LogOut,
  Menu,
  Monitor,
  Moon,
  Plus,
  RefreshCw,
  Settings,
  Sun,
  Users,
  X,
} from 'lucide-react';
import { LOCALES, useI18n } from '../i18n';
import { useTheme } from '../theme';
import { useRoute, type NavSection } from '../lib/router';
import { useAppStore } from '../store/AppStore';
import { BrandMark } from './ui/Badges';
import { PushPromptModal } from './ui/PushPromptModal';
import { PushToggle } from './ui/PushToggle';
import { BoardView } from './BoardView';
import { CreateProjectModal } from './CreateProjectModal';
import { CreateTaskModal } from './CreateTaskModal';
import { ProjectSettingsView } from './ProjectSettingsView';
import { TaskDetailDrawer } from './TaskDetailDrawer';
import { TeamView } from './TeamView';
import { WorkersView } from './WorkersView';

export function AppShell() {
  const { locale, setLocale, t } = useI18n();
  const { preference, cycleTheme } = useTheme();
  const { route, navigate } = useRoute();
  const {
    user,
    workspaceLoading,
    wsState,
    projects,
    activeProjectId,
    setActiveProjectId,
    workers,
    openTask,
    signOut,
    refreshing,
    refreshAll,
  } = useAppStore();

  const [showCreateProject, setShowCreateProject] = useState(false);
  const [createTaskComponentId, setCreateTaskComponentId] = useState<string | null | undefined>(
    undefined
  );
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  // Sync URL route <-> activeProjectId & openTaskId
  useEffect(() => {
    if (route.projectId && projects.some((p) => p.id === route.projectId)) {
      if (activeProjectId !== route.projectId) {
        setActiveProjectId(route.projectId);
      }
    } else if (
      (route.section === 'board' || route.section === 'settings') &&
      !route.projectId &&
      activeProjectId
    ) {
      navigate({ projectId: activeProjectId }, true);
    }
  }, [route.projectId, route.section, projects, activeProjectId, setActiveProjectId, navigate]);

  useEffect(() => {
    openTask(route.taskId);
  }, [route.taskId, openTask]);

  const activeProject = useMemo(
    () => projects.find((p) => p.id === activeProjectId) || projects[0] || null,
    [projects, activeProjectId]
  );

  const onlineWorkerCount = useMemo(
    () => workers.filter((w) => w.status === 'online' || w.status === 'busy').length,
    [workers]
  );

  const selectProject = (id: string, targetSection: NavSection = 'board') => {
    setActiveProjectId(id);
    navigate({ section: targetSection, projectId: id, taskId: null });
    setMobileMenuOpen(false);
  };

  const selectSection = (section: NavSection) => {
    navigate({
      section,
      projectId: section === 'board' || section === 'settings' ? activeProject?.id ?? null : null,
      taskId: null,
    });
    setMobileMenuOpen(false);
  };

  const themeIcon =
    preference === 'light' ? (
      <Sun className="w-4 h-4" />
    ) : preference === 'dark' ? (
      <Moon className="w-4 h-4" />
    ) : (
      <Monitor className="w-4 h-4" />
    );

  const themeLabel =
    preference === 'light'
      ? t('themeLight')
      : preference === 'dark'
        ? t('themeDark')
        : t('themeSystem');

  const wsBadge =
    wsState === 'connected'
      ? { color: 'var(--status-review-dot)', label: t('wsConnected') }
      : wsState === 'reconnecting'
        ? { color: 'var(--status-input-dot)', label: t('wsReconnecting') }
        : { color: 'var(--text-muted)', label: t('wsDisconnected') };

  return (
    <div
      className="h-screen flex flex-col lg:flex-row overflow-hidden"
      style={{ backgroundColor: 'var(--bg-canvas)' }}
    >
      {/* Desktop Sidebar Rail */}
      <aside
        className="hidden lg:flex lg:flex-col w-60 shrink-0 border-r h-full"
        style={{
          backgroundColor: 'var(--bg-rail)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        {/* Brand + Live indicator */}
        <div
          className="h-14 px-4 flex items-center justify-between border-b shrink-0"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <button
            type="button"
            onClick={() => selectSection('board')}
            className="flex items-center gap-2.5 text-left"
          >
            <BrandMark size={26} />
            <span className="text-sm font-semibold tracking-tight">aptask</span>
          </button>

          <div className="flex items-center gap-1.5">
            <span
              className="inline-flex items-center gap-1.5 text-[11px] font-medium"
              style={{ color: 'var(--text-muted)' }}
              title={wsBadge.label}
            >
              <span
                className={`w-1.5 h-1.5 rounded-full ${wsState === 'reconnecting' ? 'animate-pulse-soft' : ''}`}
                style={{ backgroundColor: wsBadge.color }}
              />
              <span>{wsBadge.label}</span>
            </span>
            <button
              type="button"
              onClick={() => refreshAll({ reconnectWS: true })}
              disabled={refreshing}
              className="p-1 rounded-md transition-colors disabled:opacity-60"
              style={{ color: 'var(--text-muted)' }}
              title={t('refresh')}
              aria-label={t('refresh')}
            >
              <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            </button>
          </div>
        </div>

        {/* Navigation + Projects */}
        <div className="flex-1 overflow-y-auto px-3 py-4 space-y-6">
          {/* Projects */}
          <div>
            <div className="flex items-center justify-between px-2 mb-1.5">
              <span className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
                {t('projectsHeading')}
              </span>
              <button
                type="button"
                onClick={() => setShowCreateProject(true)}
                className="p-1 rounded-md transition-colors"
                style={{ color: 'var(--text-muted)' }}
                title={t('newProject')}
                aria-label={t('newProject')}
              >
                <Plus className="w-3.5 h-3.5" />
              </button>
            </div>

            {projects.length === 0 ? (
              <button
                type="button"
                onClick={() => setShowCreateProject(true)}
                className="w-full rounded-xl border border-dashed px-3 py-2 text-xs text-left"
                style={{ borderColor: 'var(--border-strong)', color: 'var(--text-secondary)' }}
              >
                + {t('newProject')}
              </button>
            ) : (
              <nav className="space-y-0.5" aria-label={t('projectsHeading')}>
                {projects.map((p) => {
                  const isActive =
                    activeProject?.id === p.id &&
                    (route.section === 'board' || route.section === 'settings');
                  return (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => selectProject(p.id, 'board')}
                      className="w-full flex items-center justify-between gap-2 rounded-xl px-2.5 py-2 text-sm font-medium transition-colors text-left"
                      style={
                        isActive
                          ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                          : { color: 'var(--text-secondary)' }
                      }
                    >
                      <span className="flex items-center gap-2 min-w-0">
                        <FolderKanban className="w-4 h-4 shrink-0 opacity-80" />
                        <span className="truncate">{p.name}</span>
                      </span>
                      <span className="text-[11px] tabular-nums opacity-70">
                        {p.components.length}
                      </span>
                    </button>
                  );
                })}
              </nav>
            )}
          </div>

          {/* Workspace Links */}
          <nav className="space-y-0.5 pt-3 border-t" style={{ borderColor: 'var(--border-subtle)' }}>
            <button
              type="button"
              onClick={() => selectSection('settings')}
              className="w-full flex items-center gap-2.5 rounded-xl px-2.5 py-2 text-sm font-medium transition-colors text-left"
              style={
                route.section === 'settings'
                  ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                  : { color: 'var(--text-secondary)' }
              }
            >
              <Settings className="w-4 h-4 shrink-0 opacity-80" />
              <span>{t('navSettings')}</span>
            </button>

            <button
              type="button"
              onClick={() => selectSection('workers')}
              className="w-full flex items-center justify-between gap-2 rounded-xl px-2.5 py-2 text-sm font-medium transition-colors text-left"
              style={
                route.section === 'workers'
                  ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                  : { color: 'var(--text-secondary)' }
              }
            >
              <span className="flex items-center gap-2.5">
                <Cpu className="w-4 h-4 shrink-0 opacity-80" />
                <span>{t('navWorkers')}</span>
              </span>
              <span
                className="inline-flex items-center gap-1 rounded-full px-1.5 py-0.5 text-[11px] tabular-nums"
                style={{
                  backgroundColor: onlineWorkerCount > 0 ? 'var(--status-review-bg)' : 'var(--bg-subtle)',
                  color: onlineWorkerCount > 0 ? 'var(--status-review-text)' : 'var(--text-muted)',
                }}
              >
                {onlineWorkerCount}
              </span>
            </button>

            <button
              type="button"
              onClick={() => selectSection('team')}
              className="w-full flex items-center gap-2.5 rounded-xl px-2.5 py-2 text-sm font-medium transition-colors text-left"
              style={
                route.section === 'team'
                  ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                  : { color: 'var(--text-secondary)' }
              }
            >
              <Users className="w-4 h-4 shrink-0 opacity-80" />
              <span>{t('navTeam')}</span>
            </button>
          </nav>
        </div>

        {/* Sidebar Footer: Language, Theme, User */}
        <div
          className="p-3 border-t space-y-2.5 shrink-0"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <div className="flex items-center justify-between gap-1.5">
            <div
              className="inline-flex items-center rounded-lg border p-0.5 text-[11px]"
              style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
            >
              {LOCALES.map((item) => (
                <button
                  key={item.code}
                  type="button"
                  onClick={() => setLocale(item.code)}
                  className="px-1.5 py-0.5 rounded font-medium transition-colors"
                  style={
                    locale === item.code
                      ? { backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }
                      : { color: 'var(--text-muted)' }
                  }
                >
                  {item.label}
                </button>
              ))}
            </div>

            <div className="flex items-center gap-1">
              <PushToggle variant="popover" />
              <button
                type="button"
                onClick={cycleTheme}
                title={themeLabel}
                aria-label={themeLabel}
                className="inline-flex items-center justify-center w-7 h-7 rounded-lg border transition-colors"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-secondary)',
                }}
              >
                {themeIcon}
              </button>
            </div>
          </div>

          {user && (
            <div className="flex items-center justify-between gap-2 pt-1">
              <div className="min-w-0">
                <div className="text-xs font-medium truncate">{user.name}</div>
                <div className="text-[11px] truncate" style={{ color: 'var(--text-muted)' }}>
                  {user.email}
                </div>
              </div>
              <button
                type="button"
                onClick={() => signOut()}
                title={t('signOut')}
                aria-label={t('signOut')}
                className="p-1.5 rounded-lg transition-colors shrink-0"
                style={{ color: 'var(--text-muted)' }}
              >
                <LogOut className="w-4 h-4" />
              </button>
            </div>
          )}
        </div>
      </aside>

      {/* Mobile Top Bar */}
      <header
        className="lg:hidden border-b shrink-0 pt-safe"
        style={{
          backgroundColor: 'var(--bg-rail)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex items-center justify-between gap-2 px-3.5 h-13">
          <div className="flex items-center gap-2 min-w-0">
            <BrandMark size={24} />
            {projects.length > 0 ? (
              <select
                aria-label={t('selectProject')}
                value={activeProject?.id || ''}
                onChange={(e) => selectProject(e.target.value, 'board')}
                className="rounded-lg border px-2 py-1 text-sm font-semibold truncate max-w-[135px] sm:max-w-[200px]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              >
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            ) : (
              <span className="text-sm font-semibold">aptask</span>
            )}
          </div>

          <div className="flex items-center gap-1">
            {activeProject && route.section === 'board' && (
              <button
                type="button"
                onClick={() => setCreateTaskComponentId(null)}
                className="inline-flex items-center gap-1 rounded-lg px-2.5 py-1.5 text-xs font-medium"
                style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{t('newTask')}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => refreshAll({ reconnectWS: true })}
              disabled={refreshing}
              className="p-2 rounded-lg transition-colors disabled:opacity-60"
              style={{ color: 'var(--text-secondary)' }}
              title={t('refresh')}
              aria-label={t('refresh')}
            >
              <RefreshCw className={`w-4 h-4 ${refreshing ? 'animate-spin' : ''}`} />
            </button>
            <button
              type="button"
              onClick={() => setMobileMenuOpen((v) => !v)}
              className="p-2 rounded-lg"
              style={{ color: 'var(--text-secondary)' }}
              aria-label="Menu"
            >
              {mobileMenuOpen ? <X className="w-5 h-5" /> : <Menu className="w-5 h-5" />}
            </button>
          </div>
        </div>
      </header>

      {/* Mobile Dropdown Utility Menu */}
      {mobileMenuOpen && (
        <div
          className="lg:hidden border-b px-4 py-3.5 space-y-3 shrink-0"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              onClick={() => {
                setMobileMenuOpen(false);
                setShowCreateProject(true);
              }}
              className="inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium"
              style={{ borderColor: 'var(--border-strong)', color: 'var(--text-primary)' }}
            >
              <Plus className="w-3.5 h-3.5" />
              <span>{t('newProject')}</span>
            </button>

            <span className="inline-flex items-center gap-1.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              <span
                className="w-2 h-2 rounded-full"
                style={{ backgroundColor: wsBadge.color }}
              />
              {wsBadge.label}
            </span>
          </div>

          <div className="flex items-center justify-between gap-2">
            <div
              className="inline-flex items-center rounded-lg border p-0.5 text-xs"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              {LOCALES.map((item) => (
                <button
                  key={item.code}
                  type="button"
                  onClick={() => setLocale(item.code)}
                  className="px-2 py-1 rounded-md font-medium"
                  style={
                    locale === item.code
                      ? { backgroundColor: 'var(--bg-surface)', color: 'var(--accent-text)' }
                      : { color: 'var(--text-muted)' }
                  }
                >
                  {item.label}
                </button>
              ))}
            </div>

            <button
              type="button"
              onClick={cycleTheme}
              className="inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs font-medium"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
            >
              {themeIcon}
              <span>{themeLabel}</span>
            </button>
          </div>

          <PushToggle variant="inline" />

          {user && (
            <div
              className="flex items-center justify-between pt-2.5 border-t"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="text-xs">
                <div className="font-medium">{user.name}</div>
                <div style={{ color: 'var(--text-muted)' }}>{user.email}</div>
              </div>
              <button
                type="button"
                onClick={() => signOut()}
                className="inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-xs font-medium"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
              >
                <LogOut className="w-3.5 h-3.5" />
                <span>{t('signOut')}</span>
              </button>
            </div>
          )}
        </div>
      )}

      {/* Main Content Workspace */}
      <main className="flex-1 min-w-0 min-h-0 overflow-auto">
        {workspaceLoading && projects.length === 0 ? (
          <div className="p-6 space-y-4 max-w-4xl">
            <div className="h-7 w-48 rounded-lg skeleton" />
            <div className="h-4 w-80 rounded-md skeleton" />
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 pt-4">
              <div className="h-40 rounded-2xl skeleton" />
              <div className="h-40 rounded-2xl skeleton" />
              <div className="h-40 rounded-2xl skeleton" />
            </div>
          </div>
        ) : route.section === 'workers' ? (
          <WorkersView />
        ) : route.section === 'team' ? (
          <TeamView />
        ) : route.section === 'settings' ? (
          <ProjectSettingsView
            project={activeProject}
            onProjectDeleted={() => navigate({ section: 'board', projectId: null, taskId: null })}
          />
        ) : !activeProject ? (
          /* First-Run Empty Workspace Onboarding */
          <div className="h-full flex items-center justify-center p-6">
            <div
              className="max-w-md w-full rounded-2xl border p-6 sm:p-7 text-center space-y-4"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex justify-center">
                <BrandMark size={40} />
              </div>
              <div>
                <h1 className="text-lg font-semibold tracking-tight">{t('onboardingTitle')}</h1>
                <p className="mt-1.5 text-sm leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
                  {t('onboardingSubtitle')}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setShowCreateProject(true)}
                className="inline-flex items-center gap-1.5 rounded-xl px-4 py-2.5 text-sm font-medium"
                style={{ backgroundColor: 'var(--accent)', color: 'var(--accent-fg)' }}
              >
                <Plus className="w-4 h-4" />
                <span>{t('newProject')}</span>
              </button>
            </div>
          </div>
        ) : (
          <BoardView
            project={activeProject}
            onSelectTask={(taskId) => navigate({ taskId })}
            onOpenCreateTask={(compId) => setCreateTaskComponentId(compId)}
          />
        )}
      </main>

      {/* Mobile Bottom Tab Navigation */}
      <nav
        aria-label="Primary"
        className="lg:hidden fixed bottom-0 inset-x-0 z-30 border-t grid grid-cols-4 pb-safe"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        {(
          [
            { id: 'board', label: t('navBoard'), icon: FolderKanban },
            { id: 'workers', label: t('navWorkers'), icon: Cpu, badge: onlineWorkerCount },
            { id: 'settings', label: t('navSettings'), icon: Settings },
            { id: 'team', label: t('navTeam'), icon: Users },
          ] as const
        ).map((item) => {
          const Icon = item.icon;
          const active = route.section === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => selectSection(item.id)}
              className="flex flex-col items-center justify-center gap-0.5 py-2 text-[11px] font-medium relative"
              style={{ color: active ? 'var(--accent-text)' : 'var(--text-muted)' }}
            >
              <div className="relative">
                <Icon className="w-5 h-5" />
                {'badge' in item && item.badge > 0 && (
                  <span
                    className="absolute -top-1 -right-2 min-w-[14px] h-[14px] px-1 rounded-full text-[9px] font-semibold flex items-center justify-center tabular-nums"
                    style={{
                      backgroundColor: 'var(--status-review-dot)',
                      color: '#ffffff',
                    }}
                  >
                    {item.badge}
                  </span>
                )}
              </div>
              <span>{item.label}</span>
            </button>
          );
        })}
      </nav>

      {/* Modals & Task Detail Drawer */}
      {showCreateProject && (
        <CreateProjectModal
          onClose={() => setShowCreateProject(false)}
          onCreated={(proj) => {
            setShowCreateProject(false);
            selectProject(proj.id, 'board');
          }}
        />
      )}

      {createTaskComponentId !== undefined && activeProject && (
        <CreateTaskModal
          project={activeProject}
          initialComponentId={createTaskComponentId}
          onClose={() => setCreateTaskComponentId(undefined)}
          onCreated={() => setCreateTaskComponentId(undefined)}
        />
      )}

      <TaskDetailDrawer
        project={activeProject}
        onClose={() => navigate({ taskId: null })}
        onSelectTask={(taskId) => navigate({ taskId })}
      />

      <PushPromptModal />
    </div>
  );
}
