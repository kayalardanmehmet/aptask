package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"aptask/internal/protocol"
)

const attachmentsRelDir = ".aptask/attachments"

var unsafeAttachmentCharRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// SyncedAttachment describes an attachment materialized inside a task worktree.
type SyncedAttachment struct {
	Attachment protocol.TaskAttachment
	AbsPath    string
	RelPath    string // Always forward-slash relative path, e.g. ".aptask/attachments/01-bug-a1b2c3.png"
}

// AttachmentDownloader downloads a single attachment ID to destPath.
type AttachmentDownloader func(ctx context.Context, attachmentID, destPath string) error

// SyncAttachments downloads all task & comment attachments into <worktree>/.aptask/attachments/
// (which is excluded from git via .git/info/exclude). It is idempotent across resumes and
// prunes any stale files removed from the task.
func SyncAttachments(
	ctx context.Context,
	worktreePath string,
	attachments []protocol.TaskAttachment,
	download AttachmentDownloader,
	logFn func(stream, line string),
) ([]SyncedAttachment, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return nil, fmt.Errorf("worktree path is required")
	}

	// Ensure .aptask/ is ignored by git so downloaded attachments are never committed.
	if isValidGitWorktree(ctx, worktreePath) {
		if err := ensureGitExclude(ctx, worktreePath); err != nil {
			logLine(logFn, "system", fmt.Sprintf("warning: failed to refresh git exclude: %v", err))
		}
	}

	attDir := filepath.Join(worktreePath, ".aptask", "attachments")
	if len(attachments) == 0 {
		// Clean up directory if all attachments were deleted before resume.
		if entries, err := os.ReadDir(attDir); err == nil && len(entries) > 0 {
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(attDir, e.Name()))
			}
		}
		return nil, nil
	}

	if err := os.MkdirAll(attDir, 0o755); err != nil {
		return nil, fmt.Errorf("create attachments dir: %w", err)
	}

	expectedFiles := make(map[string]struct{}, len(attachments))
	synced := make([]SyncedAttachment, 0, len(attachments))
	downloadedCount := 0
	reusedCount := 0

	for i, att := range attachments {
		if err := ctx.Err(); err != nil {
			return synced, err
		}
		localName := buildLocalAttachmentName(i+1, att)
		expectedFiles[localName] = struct{}{}

		absPath := filepath.Join(attDir, localName)
		relPath := attachmentsRelDir + "/" + localName

		// Skip re-download on resume if the exact file already exists with matching size.
		if st, err := os.Stat(absPath); err == nil && !st.IsDir() && (att.SizeBytes <= 0 || st.Size() == att.SizeBytes) {
			reusedCount++
			synced = append(synced, SyncedAttachment{
				Attachment: att,
				AbsPath:    absPath,
				RelPath:    relPath,
			})
			continue
		}

		if download == nil {
			logLine(logFn, "stderr", fmt.Sprintf("warning: cannot download attachment %s (%s): no downloader configured", att.ID, att.FileName))
			continue
		}

		var dlErr error
		for attempt := 0; attempt < 2; attempt++ {
			if err := ctx.Err(); err != nil {
				return synced, err
			}
			dlErr = download(ctx, att.ID, absPath)
			if dlErr == nil {
				break
			}
		}
		if dlErr != nil {
			logLine(logFn, "stderr", fmt.Sprintf("warning: failed to download attachment %s (%s): %v", att.ID, att.FileName, dlErr))
			continue
		}

		downloadedCount++
		synced = append(synced, SyncedAttachment{
			Attachment: att,
			AbsPath:    absPath,
			RelPath:    relPath,
		})
	}

	// Remove stale files from prior runs if attachments were deleted.
	if entries, err := os.ReadDir(attDir); err == nil {
		for _, e := range entries {
			if _, keep := expectedFiles[e.Name()]; !keep {
				_ = os.RemoveAll(filepath.Join(attDir, e.Name()))
			}
		}
	}

	if downloadedCount > 0 || reusedCount > 0 {
		logLine(logFn, "system", fmt.Sprintf("Synced %d attachment(s) into %s (%d downloaded, %d cached)",
			len(synced), attachmentsRelDir, downloadedCount, reusedCount))
	}

	return synced, nil
}

func buildLocalAttachmentName(index int, att protocol.TaskAttachment) string {
	base := filepath.Base(strings.TrimSpace(att.FileName))
	base = strings.ReplaceAll(base, "\\", "_")
	base = strings.ReplaceAll(base, "/", "_")
	if base == "" || base == "." || base == ".." {
		base = "attachment"
	}

	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	stem = unsafeAttachmentCharRe.ReplaceAllString(stem, "-")
	stem = strings.Trim(stem, "-._")
	if stem == "" {
		stem = "file"
	}
	if len(stem) > 40 {
		stem = stem[:40]
	}

	ext = unsafeAttachmentCharRe.ReplaceAllString(ext, "")
	if ext == "" {
		ext = extFromMime(att.MimeType)
	}

	shortID := strings.TrimPrefix(strings.TrimSpace(att.ID), "att_")
	if len(shortID) > 6 {
		shortID = shortID[:6]
	}
	if shortID != "" {
		return fmt.Sprintf("%02d-%s-%s%s", index, stem, shortID, ext)
	}
	return fmt.Sprintf("%02d-%s%s", index, stem, ext)
}

func extFromMime(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "application/pdf":
		return ".pdf"
	case "application/json":
		return ".json"
	case "text/markdown":
		return ".md"
	case "text/csv":
		return ".csv"
	case "text/plain":
		return ".txt"
	default:
		return ""
	}
}
