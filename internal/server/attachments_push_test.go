package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/push"
	"aptask/internal/server/store"
)

// Minimal valid 1x1 PNG bytes so http.DetectContentType identifies image/png.
var testPNGBytes = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

type capturedPush struct {
	Endpoint string
	Payload  push.NotificationPayload
}

type spyPushSender struct {
	mu      sync.Mutex
	sent    []capturedPush
	notifyC chan capturedPush
}

func newSpyPushSender() *spyPushSender {
	return &spyPushSender{notifyC: make(chan capturedPush, 16)}
}

func (s *spyPushSender) Send(_ context.Context, sub store.PushSubscriptionRecord, payload []byte, _ push.SendOptions) (int, error) {
	var p push.NotificationPayload
	_ = json.Unmarshal(payload, &p)
	item := capturedPush{Endpoint: sub.Endpoint, Payload: p}
	s.mu.Lock()
	s.sent = append(s.sent, item)
	s.mu.Unlock()
	select {
	case s.notifyC <- item:
	default:
	}
	return http.StatusCreated, nil
}

func uploadMultipart(t *testing.T, url, token string, fields map[string]string, files map[string][]byte) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("WriteField %s: %v", k, err)
		}
	}
	for name, data := range files {
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatalf("CreateFormFile %s: %v", name, err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write file %s: %v", name, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do multipart: %v", err)
	}
	return resp
}

func TestAttachmentsAndWebPushEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "phase5.db")
	uploadsDir := filepath.Join(tmp, "uploads")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	spyPush := newSpyPushSender()
	srv := server.New(server.Config{
		DBPath:         dbPath,
		UploadsDir:     uploadsDir,
		MaxUploadBytes: 1024, // 1 KB cap to exercise 413 cleanly
		AdminEmail:     "admin@example.com",
		AdminName:      "Admin",
		AdminPassword:  "supersecretpassword",
	}, st, server.WithPushSender(spyPush))
	t.Cleanup(srv.Shutdown)

	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapAdmin: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	adminToken := loginAdmin(t, ts.URL)

	// 1. Health reports storage driver and push_enabled.
	resp := doJSON(t, http.MethodGet, ts.URL+"/api/health", "", nil)
	var health map[string]any
	decodeResp(t, resp, &health)
	if health["storage"] != "local" || health["push_enabled"] != true {
		t.Fatalf("unexpected health payload: %+v", health)
	}

	// 2. Create project, component, workers (one bound, one unbound), and task.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/projects", adminToken, map[string]any{
		"name": "Phase5 App",
	})
	var projOut struct {
		Project protocol.Project `json:"project"`
	}
	decodeResp(t, resp, &projOut)
	compID := projOut.Project.Components[0].ID

	boundWorker, boundToken := createTestWorker(t, ts.URL, adminToken, "Bound Mac")
	_, unboundToken := createTestWorker(t, ts.URL, adminToken, "Unbound Linux")

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/bindings", boundToken, map[string]any{
		"component_id": compID,
		"runner_type":  "agy",
		"local_path":   "/tmp/repo",
	})
	resp.Body.Close()

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": compID,
		"title":        "Fix screenshot alignment",
		"status":       "backlog",
	})
	var taskOut struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &taskOut)
	taskID := taskOut.Task.ID

	// Connect client WS to verify attachment events.
	clientWS := dialWS(t, wsURL(ts.URL, "/api/ws/client"), adminToken)

	// 3. Reject unsafe SVG upload (415) and oversized upload (413).
	resp = uploadMultipart(t, ts.URL+"/api/tasks/"+taskID+"/attachments", adminToken, nil, map[string][]byte{
		"xss.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for SVG upload, got %d", resp.StatusCode)
	}

	resp = uploadMultipart(t, ts.URL+"/api/tasks/"+taskID+"/attachments", adminToken, nil, map[string][]byte{
		"huge.txt": bytes.Repeat([]byte("A"), 2048),
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d", resp.StatusCode)
	}

	// 4. Upload valid PNG screenshot.
	resp = uploadMultipart(t, ts.URL+"/api/tasks/"+taskID+"/attachments", adminToken, nil, map[string][]byte{
		"bug screen.png": testPNGBytes,
	})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("expected 201 for PNG upload, got %d: %s", resp.StatusCode, string(body))
	}
	var upOut struct {
		Attachment  protocol.TaskAttachment   `json:"attachment"`
		Attachments []protocol.TaskAttachment `json:"attachments"`
	}
	decodeResp(t, resp, &upOut)
	if upOut.Attachment.MimeType != "image/png" || upOut.Attachment.SizeBytes != int64(len(testPNGBytes)) {
		t.Fatalf("unexpected uploaded attachment metadata: %+v", upOut.Attachment)
	}
	attID := upOut.Attachment.ID
	storageFile := filepath.Join(uploadsDir, filepath.FromSlash(upOut.Attachment.StorageKey))
	if _, err := os.Stat(storageFile); err != nil {
		t.Fatalf("expected uploaded file on disk at %s: %v", storageFile, err)
	}

	// Verify WS broadcast for attachment.created.
	ev := readWSEvent(t, clientWS, protocol.EventAttachmentCreated, 3*time.Second)
	var attCreated protocol.AttachmentCreatedPayload
	if err := json.Unmarshal(ev.Payload, &attCreated); err != nil || attCreated.Attachment.ID != attID {
		t.Fatalf("unexpected attachment.created WS payload: %s", string(ev.Payload))
	}

	// 5. User download serves inline PNG with nosniff + sandbox CSP.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/attachments/"+attID, nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET attachment: %v", err)
	}
	gotBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, testPNGBytes) {
		t.Fatalf("user attachment download mismatch (status=%d, len=%d)", resp.StatusCode, len(gotBytes))
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("expected inline disposition for PNG, got %q", resp.Header.Get("Content-Disposition"))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	// 6. Worker download: bound worker succeeds, unbound worker gets 404.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/worker/attachments/"+attID, nil)
	req.Header.Set("Authorization", "Bearer "+boundToken)
	resp, _ = http.DefaultClient.Do(req)
	gotBytes, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, testPNGBytes) {
		t.Fatalf("bound worker attachment download failed (status=%d)", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/worker/attachments/"+attID, nil)
	req.Header.Set("Authorization", "Bearer "+unboundToken)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unbound worker attachment download, got %d", resp.StatusCode)
	}

	// 7. Upload a second attachment and atomically link it to an image-only comment.
	resp = uploadMultipart(t, ts.URL+"/api/tasks/"+taskID+"/attachments", adminToken, nil, map[string][]byte{
		"trace.log": []byte("panic: nil pointer dereference\n"),
	})
	var upOut2 struct {
		Attachment protocol.TaskAttachment `json:"attachment"`
	}
	decodeResp(t, resp, &upOut2)

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks/"+taskID+"/comments", adminToken, map[string]any{
		"body":            "",
		"triggers_resume": false,
		"attachment_ids":  []string{upOut2.Attachment.ID},
	})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("expected 201 for comment with attachment_ids, got %d: %s", resp.StatusCode, string(body))
	}
	var cmtOut struct {
		Comment     protocol.TaskComment      `json:"comment"`
		Attachments []protocol.TaskAttachment `json:"attachments"`
	}
	decodeResp(t, resp, &cmtOut)
	if len(cmtOut.Attachments) != 1 || cmtOut.Attachments[0].CommentID == nil || *cmtOut.Attachments[0].CommentID != cmtOut.Comment.ID {
		t.Fatalf("expected attachment linked to comment %s, got %+v", cmtOut.Comment.ID, cmtOut.Attachments)
	}

	// 8. Register Web Push subscription via REST API and verify VAPID key.
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/push/vapid-key", adminToken, nil)
	var vapidOut struct {
		PublicKey string `json:"public_key"`
		Enabled   bool   `json:"enabled"`
	}
	decodeResp(t, resp, &vapidOut)
	if !vapidOut.Enabled || vapidOut.PublicKey == "" {
		t.Fatalf("expected enabled VAPID key, got %+v", vapidOut)
	}

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/push/subscriptions", adminToken, map[string]any{
		"endpoint": "https://fcm.googleapis.com/fcm/send/test-device-1",
		"keys": map[string]string{
			"p256dh": "test-p256dh-key",
			"auth":   "test-auth-secret",
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for push subscription, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 9. Move task to ready, claim by bound worker, transition to needs_input -> triggers Web Push!
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/tasks/"+taskID, adminToken, map[string]any{
		"status": "ready",
	})
	resp.Body.Close()

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", boundToken, map[string]any{
		"component_ids": []string{compID},
	})
	var claimOut protocol.ClaimTaskResponse
	decodeResp(t, resp, &claimOut)
	if !claimOut.Claimed || len(claimOut.Attachments) != 2 {
		t.Fatalf("expected claimed task with 2 attachments, got claimed=%v att=%d", claimOut.Claimed, len(claimOut.Attachments))
	}
	_ = boundWorker

	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+taskID, boundToken, map[string]any{
		"run_id":           claimOut.Run.ID,
		"status":           "needs_input",
		"pending_question": "Should dark mode invert the screenshot preview border?",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("worker update failed: %d", resp.StatusCode)
	}
	resp.Body.Close()

	select {
	case pushed := <-spyPush.notifyC:
		if pushed.Payload.Status != protocol.TaskStatusNeedsInput {
			t.Fatalf("expected needs_input push, got %+v", pushed.Payload)
		}
		if !strings.Contains(pushed.Payload.URL, taskID) {
			t.Fatalf("expected task deep link URL, got %q", pushed.Payload.URL)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for Web Push dispatch on needs_input")
	}

	// 10. Deleting an attachment removes both DB record and disk file; deleting task cleans up the rest.
	resp = doJSON(t, http.MethodDelete, ts.URL+"/api/attachments/"+attID, adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete attachment status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, err := os.Stat(storageFile); !os.IsNotExist(err) {
		t.Fatalf("expected deleted attachment file to be removed from disk")
	}

	storageFile2 := filepath.Join(uploadsDir, filepath.FromSlash(upOut2.Attachment.StorageKey))
	resp = doJSON(t, http.MethodDelete, ts.URL+"/api/tasks/"+taskID, adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete task status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, err := os.Stat(storageFile2); !os.IsNotExist(err) {
		t.Fatalf("expected cascading task delete to remove storage object %s", storageFile2)
	}
}
