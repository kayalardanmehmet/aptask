import { useState } from 'react';
import { Trash2 } from 'lucide-react';
import { useI18n } from '../../i18n';

interface ConfirmInlineProps {
  prompt: string;
  triggerLabel?: string;
  onConfirm: () => Promise<void> | void;
  disabled?: boolean;
  iconOnly?: boolean;
}

export function ConfirmInline({
  prompt,
  triggerLabel,
  onConfirm,
  disabled = false,
  iconOnly = false,
}: ConfirmInlineProps) {
  const { t } = useI18n();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);

  if (confirming) {
    return (
      <div
        className="inline-flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs"
        style={{
          backgroundColor: 'var(--status-danger-bg)',
          borderColor: 'var(--status-danger-border)',
          color: 'var(--status-danger-text)',
        }}
      >
        <span className="font-medium">{prompt}</span>
        <div className="inline-flex items-center gap-1.5">
          <button
            type="button"
            disabled={busy}
            onClick={async () => {
              setBusy(true);
              try {
                await onConfirm();
                setConfirming(false);
              } finally {
                setBusy(false);
              }
            }}
            className="rounded-md px-2 py-1 font-medium transition-opacity disabled:opacity-50"
            style={{
              backgroundColor: 'var(--status-danger-dot)',
              color: '#ffffff',
            }}
          >
            {busy ? t('loading') : t('confirmDelete')}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => setConfirming(false)}
            className="rounded-md px-2 py-1 font-medium transition-colors"
            style={{ color: 'var(--status-danger-sub)' }}
          >
            {t('cancel')}
          </button>
        </div>
      </div>
    );
  }

  return (
    <button
      type="button"
      disabled={disabled}
      onClick={() => setConfirming(true)}
      className={`inline-flex items-center gap-1.5 rounded-lg border text-xs font-medium transition-colors disabled:opacity-40 ${
        iconOnly ? 'p-1.5' : 'px-2.5 py-1.5'
      }`}
      style={{
        backgroundColor: 'transparent',
        borderColor: 'var(--border-subtle)',
        color: 'var(--text-secondary)',
      }}
      onMouseEnter={(e) => {
        if (!disabled) {
          e.currentTarget.style.borderColor = 'var(--status-danger-border)';
          e.currentTarget.style.color = 'var(--status-danger-text)';
          e.currentTarget.style.backgroundColor = 'var(--status-danger-bg)';
        }
      }}
      onMouseLeave={(e) => {
        e.currentTarget.style.borderColor = 'var(--border-subtle)';
        e.currentTarget.style.color = 'var(--text-secondary)';
        e.currentTarget.style.backgroundColor = 'transparent';
      }}
      aria-label={triggerLabel || t('delete')}
      title={triggerLabel || t('delete')}
    >
      <Trash2 className="w-3.5 h-3.5" />
      {!iconOnly && <span>{triggerLabel || t('delete')}</span>}
    </button>
  );
}
