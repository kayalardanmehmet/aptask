import { useEffect, useMemo, useRef, useState, type ClipboardEvent, type DragEvent } from 'react';
import { Camera, FileText, Paperclip, X } from 'lucide-react';
import { useI18n } from '../../i18n';

export const MAX_ATTACHMENT_BYTES = 20 * 1024 * 1024; // 20 MiB
const ACCEPT_FILES = 'image/png,image/jpeg,image/webp,image/gif,.pdf,.txt,.md,.json,.log,.csv,.yaml,.yml,.xml,.har';

export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function isImageFile(file: { type?: string; mime_type?: string }): boolean {
  const mt = (file.type || file.mime_type || '').toLowerCase();
  return mt.startsWith('image/') && mt !== 'image/svg+xml';
}

/**
 * Extracts pasted image/file items from a ClipboardEvent, giving unnamed screenshots
 * a readable timestamped PNG filename.
 */
export function extractFilesFromClipboard(e: ClipboardEvent): File[] {
  const items = e.clipboardData?.items;
  if (!items || items.length === 0) return [];

  const result: File[] = [];
  const stamp = new Date()
    .toISOString()
    .replace(/[-:T]/g, '')
    .slice(0, 14);

  for (let i = 0; i < items.length; i += 1) {
    const item = items[i];
    if (item.kind !== 'file') continue;
    const file = item.getAsFile();
    if (!file) continue;

    if (!file.name || file.name === 'image.png' || file.name === 'blob') {
      const ext = file.type === 'image/jpeg' ? 'jpg' : file.type === 'image/webp' ? 'webp' : 'png';
      const renamed = new File([file], `screenshot-${stamp}-${i + 1}.${ext}`, {
        type: file.type || 'image/png',
        lastModified: Date.now(),
      });
      result.push(renamed);
    } else {
      result.push(file);
    }
  }
  return result;
}

interface AttachmentPickerProps {
  files: File[];
  onChange: (next: File[]) => void;
  onError?: (msg: string) => void;
  compact?: boolean;
  disabled?: boolean;
}

export function AttachmentPicker({
  files,
  onChange,
  onError,
  compact = false,
  disabled = false,
}: AttachmentPickerProps) {
  const { t } = useI18n();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const cameraInputRef = useRef<HTMLInputElement | null>(null);
  const [dragging, setDragging] = useState(false);

  const previews = useMemo(
    () =>
      files.map((file) => ({
        file,
        isImage: isImageFile(file),
        url: isImageFile(file) ? URL.createObjectURL(file) : null,
      })),
    [files]
  );

  useEffect(() => {
    return () => {
      for (const p of previews) {
        if (p.url) URL.revokeObjectURL(p.url);
      }
    };
  }, [previews]);

  const addFiles = (incoming: FileList | File[]) => {
    const list = Array.from(incoming);
    if (list.length === 0) return;

    const valid: File[] = [];
    for (const f of list) {
      if (f.size > MAX_ATTACHMENT_BYTES) {
        onError?.(t('attachmentTooLarge', { name: f.name }));
        continue;
      }
      if (f.size === 0) continue;
      valid.push(f);
    }
    if (valid.length > 0) {
      onChange([...files, ...valid]);
    }
  };

  const removeAt = (idx: number) => {
    onChange(files.filter((_, i) => i !== idx));
  };

  const handleDrop = (e: DragEvent) => {
    e.preventDefault();
    setDragging(false);
    if (disabled) return;
    if (e.dataTransfer.files?.length) {
      addFiles(e.dataTransfer.files);
    }
  };

  return (
    <div className="space-y-2">
      <input
        ref={fileInputRef}
        type="file"
        multiple
        accept={ACCEPT_FILES}
        className="hidden"
        disabled={disabled}
        onChange={(e) => {
          if (e.target.files) addFiles(e.target.files);
          e.target.value = '';
        }}
      />
      <input
        ref={cameraInputRef}
        type="file"
        accept="image/*"
        capture="environment"
        className="hidden"
        disabled={disabled}
        onChange={(e) => {
          if (e.target.files) addFiles(e.target.files);
          e.target.value = '';
        }}
      />

      {compact ? (
        <div
          onDragOver={(e) => {
            e.preventDefault();
            if (!disabled) setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
          className="flex flex-wrap items-center gap-1.5"
        >
          <button
            type="button"
            disabled={disabled}
            onClick={() => fileInputRef.current?.click()}
            className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium transition-colors disabled:opacity-50"
            style={{
              backgroundColor: dragging ? 'var(--accent-soft)' : 'var(--bg-surface)',
              borderColor: dragging ? 'var(--accent)' : 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            <Paperclip className="w-3.5 h-3.5" />
            <span>{t('attachFilesButton')}</span>
          </button>

          <button
            type="button"
            disabled={disabled}
            onClick={() => cameraInputRef.current?.click()}
            className="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium transition-colors disabled:opacity-50 sm:hidden"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            <Camera className="w-3.5 h-3.5" />
            <span>{t('attachCameraButton')}</span>
          </button>

          <span className="hidden sm:inline text-[11px]" style={{ color: 'var(--text-muted)' }}>
            {t('attachCompactHint')}
          </span>
        </div>
      ) : (
        <div
          onDragOver={(e) => {
            e.preventDefault();
            if (!disabled) setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={handleDrop}
          className="rounded-xl border border-dashed px-3.5 py-3 flex flex-wrap items-center justify-between gap-2.5 transition-colors"
          style={{
            backgroundColor: dragging ? 'var(--accent-soft)' : 'var(--bg-subtle)',
            borderColor: dragging ? 'var(--accent)' : 'var(--border-strong)',
          }}
        >
          <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('attachDropHint')}
          </span>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              disabled={disabled}
              onClick={() => fileInputRef.current?.click()}
              className="inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors disabled:opacity-50"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              <Paperclip className="w-3.5 h-3.5" />
              <span>{t('attachFilesButton')}</span>
            </button>
            <button
              type="button"
              disabled={disabled}
              onClick={() => cameraInputRef.current?.click()}
              className="inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors disabled:opacity-50"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              <Camera className="w-3.5 h-3.5" />
              <span>{t('attachCameraButton')}</span>
            </button>
          </div>
        </div>
      )}

      {previews.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {previews.map((item, idx) => (
            <div
              key={`${item.file.name}-${item.file.size}-${idx}`}
              className="group relative flex items-center gap-2 rounded-xl border p-1.5 pr-7 max-w-[220px]"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              {item.isImage && item.url ? (
                <img
                  src={item.url}
                  alt={item.file.name}
                  className="w-10 h-10 rounded-lg object-cover shrink-0 border"
                  style={{ borderColor: 'var(--border-subtle)' }}
                />
              ) : (
                <div
                  className="w-10 h-10 rounded-lg flex items-center justify-center shrink-0"
                  style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-muted)' }}
                >
                  <FileText className="w-4 h-4" />
                </div>
              )}

              <div className="min-w-0">
                <div className="text-xs font-medium truncate" style={{ color: 'var(--text-primary)' }}>
                  {item.file.name}
                </div>
                <div className="text-[11px] tabular-nums" style={{ color: 'var(--text-muted)' }}>
                  {formatFileSize(item.file.size)}
                </div>
              </div>

              <button
                type="button"
                disabled={disabled}
                onClick={() => removeAt(idx)}
                aria-label={t('removePendingFile')}
                className="absolute top-1.5 right-1.5 p-0.5 rounded-md transition-colors"
                style={{ color: 'var(--text-muted)' }}
              >
                <X className="w-3.5 h-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
