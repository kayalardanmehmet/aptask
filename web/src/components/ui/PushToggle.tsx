import { useCallback, useEffect, useRef, useState } from 'react';
import { Bell, BellOff, BellRing, Send } from 'lucide-react';
import * as api from '../../lib/api';
import {
  getPushState,
  PUSH_STATE_CHANGED_EVENT,
  subscribeToPush,
  unsubscribeFromPush,
  type PushSupportState,
} from '../../lib/push';
import { useI18n } from '../../i18n';
import { useAppStore } from '../../store/AppStore';

interface PushToggleProps {
  /** 'popover' for compact desktop sidebar icon; 'inline' for mobile dropdown menu */
  variant?: 'popover' | 'inline';
}

export function PushToggle({ variant = 'popover' }: PushToggleProps) {
  const { t } = useI18n();
  const { pushToast } = useAppStore();

  const [state, setState] = useState<PushSupportState>('loading');
  const [busy, setBusy] = useState(false);
  const [testing, setTesting] = useState(false);
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);

  const refreshState = useCallback(async () => {
    const res = await getPushState();
    setState(res.state);
  }, []);

  useEffect(() => {
    refreshState().catch(() => setState('unsupported'));
    const onChanged = () => {
      refreshState().catch(() => setState('unsupported'));
    };
    window.addEventListener(PUSH_STATE_CHANGED_EVENT, onChanged);
    return () => window.removeEventListener(PUSH_STATE_CHANGED_EVENT, onChanged);
  }, [refreshState]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    window.addEventListener('mousedown', onDown);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('mousedown', onDown);
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const handleEnable = async () => {
    setBusy(true);
    try {
      await subscribeToPush();
      await refreshState();
      pushToast(t('pushEnabledToast'), 'success');
    } catch (err) {
      await refreshState();
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleDisable = async () => {
    setBusy(true);
    try {
      await unsubscribeFromPush();
      await refreshState();
      pushToast(t('pushDisabledToast'), 'info');
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setBusy(false);
    }
  };

  const handleSendTest = async () => {
    setTesting(true);
    try {
      const report = await api.sendTestPush();
      if (report.attempted === 0) {
        pushToast(t('pushTestNoSubToast'), 'info');
      } else {
        pushToast(t('pushTestSentToast', { count: report.sent || report.attempted }), 'success');
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('unknownError'), 'error');
    } finally {
      setTesting(false);
    }
  };

  const icon =
    state === 'subscribed' ? (
      <BellRing className="w-4 h-4" />
    ) : state === 'denied' || state === 'unsupported' || state === 'insecure' ? (
      <BellOff className="w-4 h-4" />
    ) : (
      <Bell className="w-4 h-4" />
    );

  const renderPanelContent = () => (
    <div className="space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('pushTitle')}
        </span>
        {state === 'subscribed' && (
          <span
            className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[10px] font-medium"
            style={{
              backgroundColor: 'var(--status-review-bg)',
              color: 'var(--status-review-text)',
            }}
          >
            <span
              className="w-1.5 h-1.5 rounded-full"
              style={{ backgroundColor: 'var(--status-review-dot)' }}
            />
            {t('pushActive')}
          </span>
        )}
      </div>

      <p className="text-[11px] leading-relaxed" style={{ color: 'var(--text-muted)' }}>
        {t('pushDescription')}
      </p>

      {state === 'subscribed' ? (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          <button
            type="button"
            disabled={testing || busy}
            onClick={handleSendTest}
            className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium disabled:opacity-50"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-primary)',
            }}
          >
            <Send className="w-3 h-3" />
            <span>{t('pushSendTest')}</span>
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={handleDisable}
            className="rounded-lg border px-2.5 py-1.5 text-xs font-medium disabled:opacity-50"
            style={{
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('pushDisable')}
          </button>
        </div>
      ) : state === 'unsubscribed' ? (
        <button
          type="button"
          disabled={busy}
          onClick={handleEnable}
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium disabled:opacity-50"
          style={{
            backgroundColor: 'var(--accent)',
            color: 'var(--accent-fg)',
          }}
        >
          <Bell className="w-3.5 h-3.5" />
          <span>{busy ? t('pushEnabling') : t('pushEnable')}</span>
        </button>
      ) : state === 'denied' ? (
        <p
          className="rounded-lg border px-2.5 py-2 text-[11px] leading-relaxed"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          {t('pushDeniedHint')}
        </p>
      ) : state === 'ios_install_required' ? (
        <p
          className="rounded-lg border px-2.5 py-2 text-[11px] leading-relaxed"
          style={{
            backgroundColor: 'var(--status-input-bg)',
            borderColor: 'var(--status-input-border)',
            color: 'var(--status-input-text)',
          }}
        >
          {t('pushIosInstallHint')}
        </p>
      ) : state === 'insecure' ? (
        <p
          className="rounded-lg border px-2.5 py-2 text-[11px] leading-relaxed"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('pushInsecureHint')}
        </p>
      ) : state === 'unsupported' ? (
        <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {t('pushUnsupportedHint')}
        </p>
      ) : null}
    </div>
  );

  if (variant === 'inline') {
    return (
      <div
        className="rounded-xl border p-3"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        {renderPanelContent()}
      </div>
    );
  }

  return (
    <div ref={containerRef} className="relative">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        title={t('pushTitle')}
        aria-label={t('pushTitle')}
        aria-expanded={open}
        className="relative inline-flex items-center justify-center w-7 h-7 rounded-lg border transition-colors"
        style={{
          backgroundColor: state === 'subscribed' ? 'var(--accent-soft)' : 'var(--bg-surface)',
          borderColor: state === 'subscribed' ? 'var(--accent-soft-border)' : 'var(--border-subtle)',
          color: state === 'subscribed' ? 'var(--accent-text)' : 'var(--text-secondary)',
        }}
      >
        {icon}
        {state === 'subscribed' && (
          <span
            className="absolute -top-0.5 -right-0.5 w-2 h-2 rounded-full border"
            style={{
              backgroundColor: 'var(--status-review-dot)',
              borderColor: 'var(--bg-rail)',
            }}
          />
        )}
      </button>

      {open && (
        <div
          role="dialog"
          aria-label={t('pushTitle')}
          className="absolute bottom-9 left-0 z-50 w-72 rounded-2xl border p-3.5"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            boxShadow: 'var(--shadow-popover)',
          }}
        >
          {renderPanelContent()}
        </div>
      )}
    </div>
  );
}
