import { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { useI18n } from '../../i18n';

interface CopyButtonProps {
  value: string;
  label?: string;
  compact?: boolean;
  className?: string;
}

export function CopyButton({ value, label, compact = false, className = '' }: CopyButtonProps) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      // Fallback for non-HTTPS local contexts.
      const ta = document.createElement('textarea');
      ta.value = value;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand('copy');
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1800);
      } finally {
        document.body.removeChild(ta);
      }
    }
  };

  return (
    <button
      type="button"
      onClick={handleCopy}
      className={`inline-flex items-center gap-1.5 rounded-lg border transition-colors ${
        compact ? 'px-2 py-1 text-xs' : 'px-2.5 py-1.5 text-xs font-medium'
      } ${className}`}
      style={{
        backgroundColor: copied ? 'var(--status-review-bg)' : 'var(--bg-surface)',
        borderColor: copied ? 'var(--status-review-border)' : 'var(--border-subtle)',
        color: copied ? 'var(--status-review-text)' : 'var(--text-secondary)',
      }}
      title={copied ? t('copied') : label || t('copy')}
    >
      {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
      {!compact && <span>{copied ? t('copied') : label || t('copy')}</span>}
    </button>
  );
}
