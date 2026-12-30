import { useCallback, useEffect, useState } from 'react';

export type NavSection = 'board' | 'workers' | 'team' | 'settings';

export interface RouteState {
  section: NavSection;
  projectId: string | null;
  taskId: string | null;
}

function parseLocation(): RouteState {
  const path = window.location.pathname.replace(/\/+$/, '') || '/';
  const params = new URLSearchParams(window.location.search);
  const taskId = params.get('task') || null;

  if (path === '/workers') {
    return { section: 'workers', projectId: null, taskId };
  }
  if (path === '/team') {
    return { section: 'team', projectId: null, taskId };
  }
  if (path === '/settings') {
    return { section: 'settings', projectId: null, taskId };
  }

  const settingsMatch = path.match(/^\/projects\/([^/]+)\/settings$/);
  if (settingsMatch) {
    return { section: 'settings', projectId: decodeURIComponent(settingsMatch[1]), taskId };
  }

  const projectMatch = path.match(/^\/projects\/([^/]+)$/);
  if (projectMatch) {
    return { section: 'board', projectId: decodeURIComponent(projectMatch[1]), taskId };
  }

  return { section: 'board', projectId: null, taskId };
}

function buildUrl(next: RouteState): string {
  let pathname = '/';
  if (next.section === 'workers') {
    pathname = '/workers';
  } else if (next.section === 'team') {
    pathname = '/team';
  } else if (next.section === 'settings') {
    pathname = next.projectId
      ? `/projects/${encodeURIComponent(next.projectId)}/settings`
      : '/settings';
  } else if (next.section === 'board' && next.projectId) {
    pathname = `/projects/${encodeURIComponent(next.projectId)}`;
  }

  if (next.taskId) {
    return `${pathname}?task=${encodeURIComponent(next.taskId)}`;
  }
  return pathname;
}

export function useRoute() {
  const [route, setRoute] = useState<RouteState>(parseLocation);

  useEffect(() => {
    const onPop = () => setRoute(parseLocation());
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const navigate = useCallback((next: Partial<RouteState>, replace = false) => {
    setRoute((prev) => {
      const merged: RouteState = {
        section: next.section ?? prev.section,
        projectId: next.projectId !== undefined ? next.projectId : prev.projectId,
        taskId: next.taskId !== undefined ? next.taskId : prev.taskId,
      };
      const url = buildUrl(merged);
      const currentUrl = window.location.pathname + window.location.search;
      if (url !== currentUrl) {
        if (replace) {
          window.history.replaceState(null, '', url);
        } else {
          window.history.pushState(null, '', url);
        }
      }
      return merged;
    });
  }, []);

  return { route, navigate };
}
