package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"aptask/internal/protocol"
	"aptask/internal/server/storage"
	"aptask/internal/server/store"
)

const maxFilesPerUpload = 10

var safeFileNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// safeInlineImages lists raster image MIME types safe to render inline in browsers.
var safeInlineImages = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

var allowedAttachmentMimes = map[string]bool{
	"image/png":                  true,
	"image/jpeg":                 true,
	"image/webp":                 true,
	"image/gif":                  true,
	"application/pdf":            true,
	"text/plain":                 true,
	"text/markdown":              true,
	"text/csv":                   true,
	"application/json":           true,
	"application/xml":            true,
	"text/xml":                   true,
	"application/yaml":           true,
	"text/yaml":                  true,
	"application/x-yaml":         true,
	"application/octet-stream":   false, // only allowed if extension is explicitly allowlisted below
}

var allowedTextExtensions = map[string]string{
	".txt":  "text/plain",
	".log":  "text/plain",
	".md":   "text/markdown",
	".json": "application/json",
	".har":  "application/json",
	".csv":  "text/csv",
	".yaml": "application/yaml",
	".yml":  "application/yaml",
	".xml":  "application/xml",
}

func (s *Server) handleUploadTaskAttachments(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if _, err := s.store.GetTask(r.Context(), taskID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	s.processAttachmentUpload(w, r, taskID)
}

func (s *Server) handleWorkerUploadTaskAttachments(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)
	taskID := r.PathValue("id")
	task, err := s.store.GetTask(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if task.ClaimedByWorkerID == nil || *task.ClaimedByWorkerID != worker.ID {
		writeError(w, http.StatusConflict, "task is not claimed by this worker")
		return
	}
	s.processAttachmentUpload(w, r, taskID)
}

func (s *Server) processAttachmentUpload(w http.ResponseWriter, r *http.Request, taskID string) {

	maxTotal := s.cfg.MaxUploadBytes*maxFilesPerUpload + (2 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "upload exceeds maximum allowed size")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid multipart form data")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	var commentID *string
	if cid := strings.TrimSpace(r.FormValue("comment_id")); cid != "" {
		commentID = &cid
	}

	headers := r.MultipartForm.File["file"]
	if len(headers) == 0 {
		headers = r.MultipartForm.File["files"]
	}
	if len(headers) == 0 {
		writeError(w, http.StatusBadRequest, "at least one file is required in form field 'file'")
		return
	}
	if len(headers) > maxFilesPerUpload {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d files may be uploaded at once", maxFilesPerUpload))
		return
	}

	created := make([]protocol.TaskAttachment, 0, len(headers))
	for _, fh := range headers {
		if fh.Size > s.cfg.MaxUploadBytes {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file %q exceeds max size of %d MB", fh.Filename, s.cfg.MaxUploadBytes>>20))
			return
		}

		f, err := fh.Open()
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed to open uploaded file")
			return
		}
		limited := io.LimitReader(f, s.cfg.MaxUploadBytes+1)
		data, readErr := io.ReadAll(limited)
		_ = f.Close()
		if readErr != nil {
			writeError(w, http.StatusBadRequest, "failed to read uploaded file")
			return
		}
		if int64(len(data)) > s.cfg.MaxUploadBytes {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file %q exceeds max size of %d MB", fh.Filename, s.cfg.MaxUploadBytes>>20))
			return
		}
		if len(data) == 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("file %q is empty", fh.Filename))
			return
		}

		cleanName := sanitizeAttachmentFileName(fh.Filename)
		mimeType, ok := detectSafeMimeType(cleanName, fh.Header.Get("Content-Type"), data)
		if !ok {
			writeError(w, http.StatusUnsupportedMediaType, fmt.Sprintf("unsupported file type for %q (%s)", cleanName, mimeType))
			return
		}

		attID := store.NewID("att")
		storageKey := fmt.Sprintf("tasks/%s/%s-%s", taskID, attID, cleanName)

		if err := s.storage.Put(r.Context(), storageKey, bytes.NewReader(data), int64(len(data)), mimeType); err != nil {
			log.Printf("attachment storage put failed (%s): %v", storageKey, err)
			writeError(w, http.StatusInternalServerError, "failed to store uploaded file")
			return
		}

		att, err := s.store.CreateTaskAttachment(r.Context(), store.CreateAttachmentInput{
			ID:         attID,
			TaskID:     taskID,
			CommentID:  commentID,
			FileName:   cleanName,
			MimeType:   mimeType,
			SizeBytes:  int64(len(data)),
			StorageKey: storageKey,
		})
		if err != nil {
			_ = s.storage.Delete(context.Background(), storageKey)
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "task or comment not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to record attachment")
			return
		}

		created = append(created, att)
		s.hub.BroadcastClients(protocol.EventAttachmentCreated, protocol.AttachmentCreatedPayload{
			TaskID:     taskID,
			Attachment: att,
		})
	}

	resp := map[string]any{"attachments": created}
	if len(created) == 1 {
		resp["attachment"] = created[0]
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	att, err := s.store.GetTaskAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "attachment not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load attachment")
		return
	}
	s.serveAttachmentObject(w, r, att)
}

func (s *Server) handleWorkerDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)
	att, err := s.store.WorkerCanAccessAttachment(r.Context(), worker.ID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "attachment not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load attachment")
		return
	}
	s.serveAttachmentObject(w, r, att)
}

func (s *Server) serveAttachmentObject(w http.ResponseWriter, r *http.Request, att protocol.TaskAttachment) {
	rc, info, err := s.storage.Get(r.Context(), att.StorageKey)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "attachment file missing in storage")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to read attachment")
		return
	}
	defer rc.Close()

	contentType := att.MimeType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	forceDownload := r.URL.Query().Get("download") == "1" || r.URL.Query().Get("download") == "true"
	disposition := "attachment"
	if !forceDownload && safeInlineImages[contentType] {
		disposition = "inline"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{
		"filename": att.FileName,
	}))

	size := info.Size
	if size <= 0 && att.SizeBytes > 0 {
		size = att.SizeBytes
	}
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}

	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (s *Server) handleDeleteAttachment(w http.ResponseWriter, r *http.Request) {
	att, err := s.store.DeleteTaskAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "attachment not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete attachment")
		return
	}

	if err := s.storage.Delete(r.Context(), att.StorageKey); err != nil {
		log.Printf("warning: failed to delete storage object %s: %v", att.StorageKey, err)
	}

	s.hub.BroadcastClients(protocol.EventAttachmentDeleted, protocol.AttachmentDeletedPayload{
		TaskID:       att.TaskID,
		AttachmentID: att.ID,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) deleteStorageKeysAsync(keys []string) {
	if len(keys) == 0 || s.storage == nil {
		return
	}
	for _, k := range keys {
		if err := s.storage.Delete(context.Background(), k); err != nil && !errors.Is(err, storage.ErrNotFound) {
			log.Printf("warning: failed to clean up storage object %s: %v", k, err)
		}
	}
}

func sanitizeAttachmentFileName(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	base = strings.ReplaceAll(base, "\\", "_")
	base = strings.ReplaceAll(base, "/", "_")
	if base == "" || base == "." || base == ".." {
		return "attachment.bin"
	}
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	stem = safeFileNameRe.ReplaceAllString(stem, "-")
	stem = strings.Trim(stem, "-._")
	if stem == "" {
		stem = "file"
	}
	if len(stem) > 64 {
		stem = stem[:64]
	}
	if len(ext) > 12 {
		ext = ""
	}
	ext = safeFileNameRe.ReplaceAllString(ext, "")
	return stem + ext
}

func detectSafeMimeType(fileName, declared string, data []byte) (string, bool) {
	sniffLen := len(data)
	if sniffLen > 512 {
		sniffLen = 512
	}
	detected := http.DetectContentType(data[:sniffLen])
	if mediaType, _, err := mime.ParseMediaType(detected); err == nil {
		detected = strings.ToLower(mediaType)
	}

	// Never allow active HTML or SVG payloads.
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == ".svg" || ext == ".html" || ext == ".htm" || ext == ".xhtml" || detected == "text/html" {
		return detected, false
	}
	if declaredType, _, err := mime.ParseMediaType(declared); err == nil {
		dt := strings.ToLower(declaredType)
		if dt == "image/svg+xml" || dt == "text/html" {
			return dt, false
		}
	}

	if safeInlineImages[detected] || detected == "application/pdf" {
		return detected, true
	}

	if strings.HasPrefix(detected, "text/plain") {
		if mapped, ok := allowedTextExtensions[ext]; ok {
			return mapped, true
		}
		return "text/plain", true
	}

	if detected == "text/xml" || detected == "application/xml" {
		return "application/xml", true
	}

	// Allow known text/structured extensions if sniff returned octet-stream (e.g. non-UTF8 log or JSON with BOM).
	if mapped, ok := allowedTextExtensions[ext]; ok && allowedAttachmentMimes[mapped] {
		return mapped, true
	}

	return detected, allowedAttachmentMimes[detected]
}
