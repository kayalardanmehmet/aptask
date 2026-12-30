import { AlertCircle, CheckCircle2, Info, X } from 'lucide-react';
import { useAppStore } from '../../store/AppStore';

export function ToastContainer() {
  const { toasts, dismissToast } = useAppStore();
  if (toasts.length === 0) return null;

  return (
    <div
      className="fixed z-50 bottom-20 lg:bottom-5 right-4 left-4 sm:left-auto sm:w-96 flex flex-col gap-2 pointer-events-none"
      role="status"
      aria-live="polite"
    >
      {toasts.map((toast) => {
        const styles =
          toast.tone === 'error'
            ? {
                bg: 'var(--status-danger-bg)',
                border: 'var(--status-danger-border)',
                text: 'var(--status-danger-text)',
                icon: <AlertCircle className="w-4 h-4 shrink-0" />,
              }
            : toast.tone === 'success'
              ? {
                  bg: 'var(--status-review-bg)',
                  border: 'var(--status-review-border)',
                  text: 'var(--status-review-text)',
                  icon: <CheckCircle2 className="w-4 h-4 shrink-0" />,
                }
              : {
                  bg: 'var(--bg-surface)',
                  border: 'var(--border-strong)',
                  text: 'var(--text-primary)',
                  icon: <Info className="w-4 h-4 shrink-0" style={{ color: 'var(--accent-text)' }} />,
                };

        return (
          <div
            key={toast.id}
            className="pointer-events-auto flex items-start gap-2.5 rounded-xl border px-3.5 py-2.5 text-sm"
            style={{
              backgroundColor: styles.bg,
              borderColor: styles.border,
              color: styles.text,
              boxShadow: 'var(--shadow-popover)',
            }}
          >
            <div className="mt-0.5">{styles.icon}</div>
            <p className="flex-1 text-sm leading-snug">{toast.message}</p>
            <button
              type="button"
              onClick={() => dismissToast(toast.id)}
              className="opacity-70 hover:opacity-100 p-0.5 rounded"
              aria-label="Dismiss"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
