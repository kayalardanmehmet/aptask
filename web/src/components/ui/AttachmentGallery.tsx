import { useEffect, useMemo, useState } from 'react';
import { ChevronLeft, ChevronRight, Download, FileText, X } from 'lucide-react';
import * as api from '../../lib/api';
import { useI18n } from '../../i18n';
import type { TaskAttachment } from '../../types/api';
import { ConfirmInline } from './ConfirmInline';
import { formatFileSize, isImageFile } from './AttachmentPicker';

interface AttachmentGalleryProps {
  attachments: TaskAttachment[];
  onDelete?: (attachment: TaskAttachment) => Promise<void>;
  compact?: boolean;
}

export function AttachmentGallery({
  attachments,
  onDelete,
  compact = false,
}: AttachmentGalleryProps) {
  const { t } = useI18n();
  const [lightboxIndex, setLightboxIndex] = useState<number | null>(null);

  const imageAttachments = useMemo(
    () => attachments.filter((a) => isImageFile(a)),
    [attachments]
  );
  const otherAttachments = useMemo(
    () => attachments.filter((a) => !isImageFile(a)),
    [attachments]
  );

  useEffect(() => {
    if (lightboxIndex === null) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        setLightboxIndex(null);
      } else if (e.key === 'ArrowRight' && imageAttachments.length > 1) {
        setLightboxIndex((idx) => (idx === null ? null : (idx + 1) % imageAttachments.length));
      } else if (e.key === 'ArrowLeft' && imageAttachments.length > 1) {
        setLightboxIndex((idx) =>
          idx === null ? null : (idx - 1 + imageAttachments.length) % imageAttachments.length
        );
      }
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [lightboxIndex, imageAttachments.length]);

  if (attachments.length === 0) return null;

  const activeLightbox =
    lightboxIndex !== null && imageAttachments[lightboxIndex]
      ? imageAttachments[lightboxIndex]
      : null;

  return (
    <>
      <div className="space-y-2">
        {imageAttachments.length > 0 && (
          <div className={`grid gap-2 ${compact ? 'grid-cols-2 sm:grid-cols-3' : 'grid-cols-2 sm:grid-cols-3'}`}>
            {imageAttachments.map((att, idx) => (
              <div
                key={att.id}
                className="group relative rounded-xl border overflow-hidden flex flex-col"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <button
                  type="button"
                  onClick={() => setLightboxIndex(idx)}
                  aria-label={`${t('openImagePreview')}: ${att.file_name}`}
                  className="block w-full aspect-[4/3] overflow-hidden text-left"
                  style={{ backgroundColor: 'var(--bg-canvas)' }}
                >
                  <img
                    src={api.attachmentUrl(att.id)}
                    alt={att.file_name}
                    loading="lazy"
                    className="w-full h-full object-cover transition-transform duration-200 group-hover:scale-[1.02]"
                  />
                </button>

                <div
                  className="px-2 py-1.5 flex items-center justify-between gap-1.5 border-t"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
                >
                  <div className="min-w-0">
                    <div className="text-[11px] font-medium truncate" style={{ color: 'var(--text-primary)' }}>
                      {att.file_name}
                    </div>
                    <div className="text-[10px] tabular-nums" style={{ color: 'var(--text-muted)' }}>
                      {formatFileSize(att.size_bytes)}
                    </div>
                  </div>
                  <div className="flex items-center gap-0.5 shrink-0">
                    <a
                      href={api.attachmentUrl(att.id, true)}
                      download={att.file_name}
                      title={t('downloadAttachment')}
                      aria-label={t('downloadAttachment')}
                      className="p-1 rounded-md"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      <Download className="w-3.5 h-3.5" />
                    </a>
                    {onDelete && (
                      <ConfirmInline
                        prompt={t('attachmentDeleteConfirm', { name: att.file_name })}
                        triggerLabel={t('delete')}
                        onConfirm={() => onDelete(att)}
                        iconOnly
                      />
                    )}
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}

        {otherAttachments.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {otherAttachments.map((att) => (
              <div
                key={att.id}
                className="inline-flex items-center gap-2 rounded-xl border px-2.5 py-1.5 max-w-full"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <FileText className="w-3.5 h-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                <a
                  href={api.attachmentUrl(att.id, true)}
                  download={att.file_name}
                  className="text-xs font-medium truncate max-w-[180px] hover:underline"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {att.file_name}
                </a>
                <span className="text-[11px] tabular-nums shrink-0" style={{ color: 'var(--text-muted)' }}>
                  {formatFileSize(att.size_bytes)}
                </span>
                <a
                  href={api.attachmentUrl(att.id, true)}
                  download={att.file_name}
                  title={t('downloadAttachment')}
                  aria-label={t('downloadAttachment')}
                  className="p-0.5 rounded"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <Download className="w-3.5 h-3.5" />
                </a>
                {onDelete && (
                  <ConfirmInline
                    prompt={t('attachmentDeleteConfirm', { name: att.file_name })}
                    triggerLabel={t('delete')}
                    onConfirm={() => onDelete(att)}
                    iconOnly
                  />
                )}
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Fullscreen Image Lightbox */}
      {activeLightbox && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={activeLightbox.file_name}
          className="fixed inset-0 z-50 bg-black/85 flex flex-col items-center justify-center p-4"
          style={{
            paddingTop: 'max(1rem, env(safe-area-inset-top))',
            paddingBottom: 'max(1rem, env(safe-area-inset-bottom))',
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget) setLightboxIndex(null);
          }}
        >
          <div className="w-full max-w-5xl flex items-center justify-between gap-3 pb-3 text-white">
            <div className="min-w-0">
              <div className="text-sm font-medium truncate">{activeLightbox.file_name}</div>
              <div className="text-xs text-stone-300 tabular-nums">
                {formatFileSize(activeLightbox.size_bytes)}
                {imageAttachments.length > 1 && ` · ${(lightboxIndex ?? 0) + 1} / ${imageAttachments.length}`}
              </div>
            </div>

            <div className="flex items-center gap-2 shrink-0">
              <a
                href={api.attachmentUrl(activeLightbox.id, true)}
                download={activeLightbox.file_name}
                className="inline-flex items-center gap-1.5 rounded-lg bg-white/10 hover:bg-white/20 px-3 py-1.5 text-xs font-medium text-white"
              >
                <Download className="w-3.5 h-3.5" />
                <span>{t('downloadAttachment')}</span>
              </a>
              <button
                type="button"
                onClick={() => setLightboxIndex(null)}
                aria-label={t('close')}
                className="p-2 rounded-lg bg-white/10 hover:bg-white/20 text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
          </div>

          <div className="relative w-full max-w-5xl flex-1 min-h-0 flex items-center justify-center">
            {imageAttachments.length > 1 && (
              <button
                type="button"
                onClick={() =>
                  setLightboxIndex((idx) =>
                    idx === null ? null : (idx - 1 + imageAttachments.length) % imageAttachments.length
                  )
                }
                aria-label="Previous"
                className="absolute left-2 p-2.5 rounded-full bg-black/50 hover:bg-black/70 text-white"
              >
                <ChevronLeft className="w-5 h-5" />
              </button>
            )}

            <img
              src={api.attachmentUrl(activeLightbox.id)}
              alt={activeLightbox.file_name}
              className="max-w-full max-h-[80vh] rounded-xl object-contain shadow-2xl"
            />

            {imageAttachments.length > 1 && (
              <button
                type="button"
                onClick={() =>
                  setLightboxIndex((idx) =>
                    idx === null ? null : (idx + 1) % imageAttachments.length
                  )
                }
                aria-label="Next"
                className="absolute right-2 p-2.5 rounded-full bg-black/50 hover:bg-black/70 text-white"
              >
                <ChevronRight className="w-5 h-5" />
              </button>
            )}
          </div>
        </div>
      )}
    </>
  );
}
