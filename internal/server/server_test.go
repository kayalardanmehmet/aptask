package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/store"
)

func setupTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "aptask-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "supersecretpassword",
	}
	srv := server.New(cfg, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapAdmin: %v", err)
	}
	// Running BootstrapAdmin a second time must be idempotent.
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapAdmin idempotency: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

func doJSON(t *testing.T, method, url, token string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s %s): %v", method, url, err)
	}
	return resp
}

func decodeResp(t *testing.T, resp *http.Response, dst any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatalf("decode response: %v", err)
	}
}

func TestPhase1EndToEndFlow(t *testing.T) {
	ts, _ := setupTestServer(t)

	// 1. Health endpoint
	resp := doJSON(t, http.MethodGet, ts.URL+"/api/health", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on health, got %d", resp.StatusCode)
	}
	var health map[string]any
	decodeResp(t, resp, &health)
	if health["db"] != "ok" {
		t.Fatalf("expected db=ok, got %v", health["db"])
	}

	// 2. Unauthenticated request is rejected
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/projects", "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// 3. Admin login
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email":    "admin@example.com",
		"password": "supersecretpassword",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on admin login, got %d", resp.StatusCode)
	}
	var loginRes struct {
		User  protocol.User `json:"user"`
		Token string        `json:"token"`
	}
	decodeResp(t, resp, &loginRes)
	if loginRes.Token == "" || loginRes.User.Role != protocol.RoleAdmin {
		t.Fatalf("unexpected login result: %+v", loginRes)
	}
	adminToken := loginRes.Token

	// 4. Admin creates a partner member account
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/users", adminToken, map[string]string{
		"email":    "partner@example.com",
		"name":     "Partner",
		"password": "partnerpassword123",
		"role":     "member",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating member, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Member logs in and cannot create another user (403)
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email":    "partner@example.com",
		"password": "partnerpassword123",
	})
	var memberLogin struct {
		Token string `json:"token"`
	}
	decodeResp(t, resp, &memberLogin)

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/users", memberLogin.Token, map[string]string{
		"email":    "other@example.com",
		"name":     "Other",
		"password": "otherpassword123",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member creating user, got %d", resp.StatusCode)
	}

	// 5. Create a multi-component Project (Backend, Web, Mobile)
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/projects", adminToken, map[string]any{
		"name":        "Core Product",
		"description": "Main platform monorepo/multi-repo",
		"components": []map[string]string{
			{"name": "Backend", "default_branch": "main"},
			{"name": "Web", "default_branch": "main"},
			{"name": "Mobile", "default_branch": "develop"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating project, got %d", resp.StatusCode)
	}
	var projRes struct {
		Project protocol.Project `json:"project"`
	}
	decodeResp(t, resp, &projRes)
	if len(projRes.Project.Components) != 3 {
		t.Fatalf("expected 3 components, got %d", len(projRes.Project.Components))
	}
	mobileComp := projRes.Project.Components[2]

	// 6. Create Worker + mint one-time token -> verify /api/worker/whoami & /api/worker/bindings
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/workers", memberLogin.Token, map[string]any{
		"name":            "Partner MacBook",
		"max_concurrency": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating worker, got %d", resp.StatusCode)
	}
	var workerRes struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	decodeResp(t, resp, &workerRes)
	if workerRes.Token == "" {
		t.Fatalf("expected worker token")
	}

	resp = doJSON(t, http.MethodGet, ts.URL+"/api/worker/whoami", workerRes.Token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on worker whoami, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/bindings", workerRes.Token, map[string]any{
		"component_id": mobileComp.ID,
		"runner_type":  "claude",
		"local_path":   "/Users/dev/repos/mobile-app",
		"hostname":     "partner-mbp.local",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on worker binding upsert, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. Create Tasks and verify sequential numbering (seq_num = 1, 2) + filters
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":   projRes.Project.ID,
		"component_id": mobileComp.ID,
		"title":        "Fix iOS checkout button overlap",
		"description":  "Padding clips on small screens",
		"status":       "ready",
		"priority":     "high",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating task 1, got %d", resp.StatusCode)
	}
	var task1Res struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &task1Res)
	if task1Res.Task.SeqNum != 1 || task1Res.Task.Status != protocol.TaskStatusReady {
		t.Fatalf("unexpected task 1: %+v", task1Res.Task)
	}

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":   projRes.Project.ID,
		"component_id": mobileComp.ID,
		"title":        "Draft dark mode icons",
		"status":       "backlog",
	})
	var task2Res struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &task2Res)
	if task2Res.Task.SeqNum != 2 {
		t.Fatalf("expected seq_num=2, got %d", task2Res.Task.SeqNum)
	}

	// Filter by status=ready should return only task 1
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/tasks?component_id="+mobileComp.ID+"&status=ready", adminToken, nil)
	var listRes struct {
		Tasks []protocol.Task `json:"tasks"`
	}
	decodeResp(t, resp, &listRes)
	if len(listRes.Tasks) != 1 || listRes.Tasks[0].ID != task1Res.Task.ID {
		t.Fatalf("expected 1 ready task, got %+v", listRes.Tasks)
	}

	// 8. Transition task 1 to in_review, then comment with triggers_resume=true -> transitions back to ready
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/tasks/"+task1Res.Task.ID, adminToken, map[string]any{
		"status": "in_review",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating task status, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks/"+task1Res.Task.ID+"/comments", adminToken, map[string]any{
		"body":            "Make the CTA button green instead of blue and re-run tests.",
		"triggers_resume": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating comment, got %d", resp.StatusCode)
	}
	var commentRes struct {
		Comment protocol.TaskComment `json:"comment"`
		Task    protocol.Task        `json:"task"`
	}
	decodeResp(t, resp, &commentRes)
	if commentRes.Task.Status != protocol.TaskStatusReady {
		t.Fatalf("expected triggers_resume comment to re-queue task to 'ready', got %s", commentRes.Task.Status)
	}

	// 9. Logout revokes session
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/auth/logout", adminToken, nil)
	resp.Body.Close()
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/auth/me", adminToken, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", resp.StatusCode)
	}
}

func TestProductionRoutingHealthAndCaching(t *testing.T) {
	webDist := t.TempDir()
	if err := os.MkdirAll(filepath.Join(webDist, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDist, "index.html"), []byte("<!doctype html><title>aptask</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDist, "sw.js"), []byte("// sw"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDist, "assets", "app-abc123.js"), []byte("console.log('ok')"), 0o644); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(t.TempDir(), "aptask-prod.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	srv := server.New(server.Config{
		DBPath:        dbPath,
		WebDist:       webDist,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "secretpassword",
	}, st)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})

	// 1. Unknown /api/* path must return JSON 404, never index.html.
	resp, err := http.Get(ts.URL + "/api/does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api route, got %d (%s)", resp.StatusCode, string(body))
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("expected application/json for 404 api error, got %q", resp.Header.Get("Content-Type"))
	}

	// 2. Hashed asset receives immutable cache header.
	resp, err = http.Get(ts.URL + "/assets/app-abc123.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for hashed asset, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("expected immutable Cache-Control for /assets/*, got %q", got)
	}

	// 3. Service worker and SPA routes receive no-cache.
	for _, path := range []string{"/sw.js", "/projects/prj_123"} {
		resp, err = http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, resp.StatusCode)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("expected no-cache for %s, got %q", path, got)
		}
	}

	// 4. Health returns 503 when database is closed/unavailable.
	_ = st.Close()
	resp, err = http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var health map[string]any
	decodeResp(t, resp, &health)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when db closed, got %d (%+v)", resp.StatusCode, health)
	}
	if health["db"] != "error" || health["status"] != "degraded" {
		t.Fatalf("unexpected degraded health payload: %+v", health)
	}
}
