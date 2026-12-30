import { useEffect, useState } from 'react';
import { Bell, BellRing, X } from 'lucide-react';
import { getPushState, isStandaloneDisplay, subscribeToPush } from '../../lib/push';
import { useI18n } from '../../i18n';
import { useAppStore } from '../../store/AppStore';

const DISMISSED_STORAGE_KEY = 'aptask_push_prompt_dismissed';

function isPromptDismissed(): boolean {
  try {
    return localStorage.getItem(DISMISSED_STORAGE_KEY) === '1';
  } catch {
    return false;
  }
}

function markPromptDismissed(): void {
  try {
    localStorage.setItem(DISMISSED_STORAGE_KEY, '1');
  } catch {
    // Ignore storage quota/privacy mode errors.
  }
}

/**
 * One-time pre-permission dialog shown automatically when the user launches
 * aptask as an installed standalone PWA and has not yet decided on push alerts.
 * Because iOS Safari requires a direct user gesture for Notification.requestPermission(),
 * this modal provides a clear opt-in button that triggers subscribeToPush() cleanly.
 */
export function PushPromptModal() {
  const { t } = useI18n();
  const { pushToast } = useAppStore();

  const [visible, setVisible] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!isStandaloneDisplay() || isPromptDismissed()) {
      return;
    }

    let cancelled = false;
    let timer: number | undefined;

    getPushState()
      .then(({ state }) => {
        if (cancelled) return;
        if (state === 'unsubscribed') {
          timer = window.setTimeout(() => {
            if (!cancelled) setVisible(true);
          }, 550);
        }
      })
      .catch(() => {});

    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, []);

  useEffect(() => {
    if (!visible) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) {
        markPromptDismissed();
        setVisible(false);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [visible, busy]);

  if (!visible) {
    return null;
  }

  const handleDismiss = () => {
    if (busy) return;
    markPromptDismissed();
    setVisible(false);
  };

  const handleEnable = async () => {
    setBusy(true);
    try {
      await subscribeToPush();
      markPromptDismissed();
      setVisible(false);
      pushToast(t('pushEnabledToast'), 'success');
    } catch (err) {
      markPromptDismissed();
      setVisible(false);
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-end sm:items-center justify-center p-3 sm:p-4 bg-black/45 pb-safe"
      onClick={(e) => {
        if (e.target === e.currentTarget) handleDismiss();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="push-prompt-title"
        className="w-full max-w-sm rounded-2xl border p-5 space-y-4"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
          boxShadow: 'var(--shadow-popover)',
        }}
      >
        <div className="flex items-start justify-between gap-3">
          <div
            className="w-10 h-10 rounded-xl flex items-center justify-center shrink-0"
            style={{
              backgroundColor: 'var(--accent-soft)',
              color: 'var(--accent-text)',
            }}
          >
            <BellRing className="w-5 h-5" />
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={handleDismiss}
            aria-label={t('close')}
            className="p-1.5 rounded-lg transition-colors disabled:opacity-50"
            style={{ color: 'var(--text-muted)' }}
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="space-y-1.5">
          <h2
            id="push-prompt-title"
            className="text-base font-semibold tracking-tight"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('pushPromptTitle')}
          </h2>
          <p className="text-sm leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            {t('pushPromptDescription')}
          </p>
        </div>

        <div className="flex flex-col sm:flex-row-reverse gap-2 pt-1">
          <button
            type="button"
            disabled={busy}
            onClick={handleEnable}
            className="w-full sm:w-auto flex-1 inline-flex items-center justify-center gap-1.5 rounded-xl px-4 py-2.5 text-sm font-medium transition-colors disabled:opacity-50"
            style={{
              backgroundColor: 'var(--accent)',
              color: 'var(--accent-fg)',
            }}
          >
            <Bell className="w-4 h-4" />
            <span>{busy ? t('pushEnabling') : t('pushEnable')}</span>
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={handleDismiss}
            className="w-full sm:w-auto rounded-xl border px-4 py-2.5 text-sm font-medium transition-colors disabled:opacity-50"
            style={{
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('pushPromptLater')}
          </button>
        </div>
      </div>
    </div>
  );
}
