import {
  AlertCircle,
  CheckCircle2,
  Circle,
  CircleDashed,
  Clock,
  Eye,
  Flame,
  HelpCircle,
  Minus,
  ArrowUp,
  ArrowDown,
  SlidersHorizontal,
  Sparkles,
  XCircle,
  Zap,
} from 'lucide-react';
import { useI18n } from '../../i18n';
import type { ConcreteModelTier, ModelTier, TaskPriority, TaskStatus, WorkerStatus } from '../../types/api';

export function BrandMark({ size = 28 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 128 128"
      fill="none"
      aria-hidden="true"
      className="shrink-0"
    >
      <rect width="128" height="128" rx="28" fill="var(--accent)" />
      <rect
        x="10"
        y="10"
        width="108"
        height="108"
        rx="20"
        stroke="var(--accent-fg)"
        strokeOpacity="0.25"
        strokeWidth="3"
      />
      <path
        d="M36 66L54 84L92 44"
        stroke="var(--accent-fg)"
        strokeWidth="11"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function getStatusDotColor(status: TaskStatus): string {
  switch (status) {
    case 'ready':
      return 'var(--status-ready-dot)';
    case 'in_progress':
      return 'var(--status-progress-dot)';
    case 'needs_input':
      return 'var(--status-input-dot)';
    case 'in_review':
      return 'var(--status-review-dot)';
    case 'failed':
      return 'var(--status-danger-dot)';
    case 'done':
      return 'var(--status-review-dot)';
    case 'backlog':
    case 'cancelled':
    default:
      return 'var(--text-muted)';
  }
}

export function StatusBadge({ status, compact = false }: { status: TaskStatus; compact?: boolean }) {
  const { t } = useI18n();
  const label = t(`status_${status}`);

  const styleMap: Record<TaskStatus, { bg: string; border: string; text: string }> = {
    backlog: { bg: 'var(--bg-subtle)', border: 'var(--border-subtle)', text: 'var(--text-secondary)' },
    ready: { bg: 'var(--status-ready-bg)', border: 'var(--status-ready-border)', text: 'var(--status-ready-text)' },
    in_progress: {
      bg: 'var(--status-progress-bg)',
      border: 'var(--status-progress-border)',
      text: 'var(--status-progress-text)',
    },
    needs_input: {
      bg: 'var(--status-input-bg)',
      border: 'var(--status-input-border)',
      text: 'var(--status-input-text)',
    },
    in_review: {
      bg: 'var(--status-review-bg)',
      border: 'var(--status-review-border)',
      text: 'var(--status-review-text)',
    },
    done: { bg: 'var(--bg-subtle)', border: 'var(--border-subtle)', text: 'var(--text-secondary)' },
    failed: {
      bg: 'var(--status-danger-bg)',
      border: 'var(--status-danger-border)',
      text: 'var(--status-danger-text)',
    },
    cancelled: { bg: 'var(--bg-subtle)', border: 'var(--border-subtle)', text: 'var(--text-muted)' },
  };

  const s = styleMap[status];

  const icon = (() => {
    const cls = 'w-3.5 h-3.5 shrink-0';
    switch (status) {
      case 'backlog':
        return <CircleDashed className={cls} />;
      case 'ready':
        return <Clock className={cls} />;
      case 'in_progress':
        return (
          <span
            className="w-2 h-2 rounded-full shrink-0 animate-pulse-soft"
            style={{ backgroundColor: 'var(--status-progress-dot)' }}
          />
        );
      case 'needs_input':
        return <HelpCircle className={cls} />;
      case 'in_review':
        return <Eye className={cls} />;
      case 'done':
        return <CheckCircle2 className={cls} />;
      case 'failed':
        return <AlertCircle className={cls} />;
      case 'cancelled':
        return <XCircle className={cls} />;
    }
  })();

  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-full border font-medium leading-none whitespace-nowrap ${
        compact ? 'px-2 py-0.5 text-[11px]' : 'px-2.5 py-1 text-xs'
      }`}
      style={{ backgroundColor: s.bg, borderColor: s.border, color: s.text }}
    >
      {icon}
      <span>{label}</span>
    </span>
  );
}

export function PriorityBadge({ priority, showLabel = true }: { priority: TaskPriority; showLabel?: boolean }) {
  const { t } = useI18n();
  const label = t(`priority_${priority}`);

  const meta = (() => {
    switch (priority) {
      case 'urgent':
        return {
          color: 'var(--status-danger-text)',
          icon: <Flame className="w-3.5 h-3.5 shrink-0" />,
        };
      case 'high':
        return {
          color: 'var(--status-input-text)',
          icon: <ArrowUp className="w-3.5 h-3.5 shrink-0" />,
        };
      case 'low':
        return {
          color: 'var(--text-muted)',
          icon: <ArrowDown className="w-3.5 h-3.5 shrink-0" />,
        };
      case 'normal':
      default:
        return {
          color: 'var(--text-muted)',
          icon: <Minus className="w-3.5 h-3.5 shrink-0" />,
        };
    }
  })();

  return (
    <span
      className="inline-flex items-center gap-1 text-xs font-medium whitespace-nowrap"
      style={{ color: meta.color }}
      title={label}
    >
      {meta.icon}
      {showLabel && <span>{label}</span>}
    </span>
  );
}

export function WorkerStatusDot({ status }: { status: WorkerStatus }) {
  if (status === 'busy') {
    return (
      <span
        className="inline-block w-2 h-2 rounded-full shrink-0 animate-pulse-soft"
        style={{ backgroundColor: 'var(--status-progress-dot)' }}
      />
    );
  }
  if (status === 'online') {
    return (
      <span
        className="inline-block w-2 h-2 rounded-full shrink-0"
        style={{ backgroundColor: 'var(--status-review-dot)' }}
      />
    );
  }
  return (
    <Circle
      className="w-2 h-2 shrink-0"
      style={{ color: 'var(--text-muted)', fill: 'transparent' }}
      strokeWidth={2.5}
    />
  );
}

export function RunnerBadge({ runner }: { runner: string }) {
  if (!runner) return null;
  return (
    <span
      className="inline-flex items-center rounded-md border px-1.5 py-0.5 font-mono text-[11px] font-medium leading-none"
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
        color: 'var(--text-secondary)',
      }}
    >
      {runner}
    </span>
  );
}

export function ComponentTag({ name }: { name: string }) {
  return (
    <span
      className="inline-flex items-center rounded-md border px-1.5 py-0.5 text-[11px] font-medium leading-none truncate max-w-[140px]"
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
        color: 'var(--text-secondary)',
      }}
    >
      {name}
    </span>
  );
}

export function ModelTierBadge({
  tier,
  compact = false,
}: {
  tier: ConcreteModelTier | ModelTier | '' | undefined;
  compact?: boolean;
}) {
  const { t } = useI18n();
  if (!tier || tier === 'default') return null;

  const meta = (() => {
    switch (tier) {
      case 'fast':
        return {
          bg: 'var(--status-review-bg)',
          border: 'var(--status-review-border)',
          text: 'var(--status-review-text)',
          icon: <Zap className="w-3 h-3 shrink-0" />,
        };
      case 'deep':
        return {
          bg: 'var(--accent-soft)',
          border: 'var(--accent-soft-border)',
          text: 'var(--accent-text)',
          icon: <Sparkles className="w-3 h-3 shrink-0" />,
        };
      case 'balanced':
      default:
        return {
          bg: 'var(--bg-subtle)',
          border: 'var(--border-subtle)',
          text: 'var(--text-secondary)',
          icon: <SlidersHorizontal className="w-3 h-3 shrink-0" />,
        };
    }
  })();

  return (
    <span
      className={`inline-flex items-center gap-1 rounded-md border font-medium leading-none whitespace-nowrap ${
        compact ? 'px-1.5 py-0.5 text-[10px]' : 'px-1.5 py-0.5 text-[11px]'
      }`}
      style={{ backgroundColor: meta.bg, borderColor: meta.border, color: meta.text }}
      title={`${t('modelTierLabel')}: ${t(`modelTier_${tier}`)}`}
    >
      {meta.icon}
      <span>{t(`modelTier_${tier}`)}</span>
    </span>
  );
}
