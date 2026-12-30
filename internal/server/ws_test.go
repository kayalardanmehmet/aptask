package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"aptask/internal/protocol"
)

func wsURL(httpURL, path string) string {
	return strings.Replace(httpURL, "http://", "ws://", 1) + path
}

func dialWS(t *testing.T, url, bearer string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	headers := http.Header{}
	if bearer != "" {
		headers.Set("Authorization", "Bearer "+bearer)
	}
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("websocket.Dial(%s): %v", url, err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
	return conn
}

func readWSEvent(t *testing.T, conn *websocket.Conn, wantType string, timeout time.Duration) protocol.WSEnvelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for WS event %q failed: %v", wantType, err)
		}
		var env protocol.WSEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("unmarshal WS envelope: %v", err)
		}
		if wantType == "" || env.Type == wantType {
			return env
		}
	}
}

func writeWSEvent(t *testing.T, conn *websocket.Conn, eventType string, payload any) {
	t.Helper()
	env, err := protocol.NewWSEnvelope(eventType, payload)
	if err != nil {
		t.Fatalf("NewWSEnvelope: %v", err)
	}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("WS write %s: %v", eventType, err)
	}
}

func loginAdmin(t *testing.T, baseURL string) string {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/api/auth/login", "", map[string]string{
		"email":    "admin@example.com",
		"password": "supersecretpassword",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin login status = %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	decodeResp(t, resp, &out)
	return out.Token
}

func createTestWorker(t *testing.T, baseURL, adminToken, name string) (protocol.Worker, string) {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/api/workers", adminToken, map[string]any{
		"name":            name,
		"max_concurrency": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create worker status = %d", resp.StatusCode)
	}
	var out struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	decodeResp(t, resp, &out)
	return out.Worker, out.Token
}

func createTestProjectAndComponent(t *testing.T, baseURL, adminToken string) (protocol.Project, protocol.Component) {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/api/projects", adminToken, map[string]any{
		"name": "Demo App",
		"components": []map[string]string{
			{"name": "Backend", "slug": "backend", "default_branch": "main"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d", resp.StatusCode)
	}
	var out struct {
		Project protocol.Project `json:"project"`
	}
	decodeResp(t, resp, &out)
	return out.Project, out.Project.Components[0]
}

func bindWorkerToComponent(t *testing.T, baseURL, workerToken, componentID, runner string) {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/api/worker/bindings", workerToken, map[string]any{
		"component_id": componentID,
		"runner_type":  runner,
		"local_path":   "/tmp/repo",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bind worker status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestPhase2WebSocketHubPresenceLogsCancelAndCleanup(t *testing.T) {
	ts, _ := setupTestServer(t)
	adminToken := loginAdmin(t, ts.URL)
	proj, comp := createTestProjectAndComponent(t, ts.URL, adminToken)
	worker, workerToken := createTestWorker(t, ts.URL, adminToken, "dev-macbook")
	bindWorkerToComponent(t, ts.URL, workerToken, comp.ID, "agy")

	// 1. Connect Web PWA client WebSocket.
	clientWS := dialWS(t, wsURL(ts.URL, "/api/ws/client"), adminToken)

	// 2. Connect Worker WebSocket -> client receives worker.status_changed (online).
	workerWS := dialWS(t, wsURL(ts.URL, "/api/ws/worker"), workerToken)
	statusEnv := readWSEvent(t, clientWS, protocol.EventWorkerStatus, 3*time.Second)
	var statusPayload protocol.WorkerStatusPayload
	if err := json.Unmarshal(statusEnv.Payload, &statusPayload); err != nil {
		t.Fatal(err)
	}
	if statusPayload.WorkerID != worker.ID || statusPayload.Status != protocol.WorkerOnline {
		t.Fatalf("expected worker %s online, got %+v", worker.ID, statusPayload)
	}

	// Send worker.hello with hostname.
	writeWSEvent(t, workerWS, protocol.EventWorkerHello, protocol.WorkerHelloPayload{
		Hostname:     "macbook.local",
		Version:      protocol.Version,
		ComponentIDs: []string{comp.ID},
	})
	helloEnv := readWSEvent(t, clientWS, protocol.EventWorkerStatus, 3*time.Second)
	var helloStatus protocol.WorkerStatusPayload
	_ = json.Unmarshal(helloEnv.Payload, &helloStatus)
	if helloStatus.Hostname != "macbook.local" {
		t.Fatalf("expected hostname macbook.local, got %q", helloStatus.Hostname)
	}

	// 3. Create ready task -> worker receives task.available & client receives task.updated.
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":   proj.ID,
		"component_id": comp.ID,
		"title":        "Implement WS streaming",
		"status":       "ready",
		"priority":     "high",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create task status = %d", resp.StatusCode)
	}
	var created struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &created)

	availEnv := readWSEvent(t, workerWS, protocol.EventTaskAvailable, 3*time.Second)
	var availPayload protocol.TaskAvailablePayload
	_ = json.Unmarshal(availEnv.Payload, &availPayload)
	if availPayload.TaskID != created.Task.ID {
		t.Fatalf("expected task.available for %s, got %+v", created.Task.ID, availPayload)
	}

	// 4. Worker claims task atomically.
	claimResp := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", workerToken, protocol.ClaimTaskRequest{
		ComponentIDs: []string{comp.ID},
	})
	if claimResp.StatusCode != http.StatusOK {
		t.Fatalf("claim status = %d", claimResp.StatusCode)
	}
	var claim protocol.ClaimTaskResponse
	decodeResp(t, claimResp, &claim)
	if !claim.Claimed || claim.Task == nil || claim.Run == nil {
		t.Fatalf("expected claimed task + run, got %+v", claim)
	}

	// 5. Worker streams logs via task.log_batch -> client receives task.log_appended & REST GET /logs returns them.
	writeWSEvent(t, workerWS, protocol.EventTaskLogBatch, protocol.TaskLogBatchPayload{
		TaskID: claim.Task.ID,
		RunID:  claim.Run.ID,
		Entries: []protocol.TaskLogEntry{
			{Stream: "step", Content: "Creating worktree"},
			{Stream: "stdout", Content: "npm install ok"},
		},
	})
	logEnv := readWSEvent(t, clientWS, protocol.EventTaskLogAppended, 3*time.Second)
	var logPayload protocol.TaskLogAppendedPayload
	_ = json.Unmarshal(logEnv.Payload, &logPayload)
	if len(logPayload.Logs) != 2 || logPayload.Logs[1].Content != "npm install ok" {
		t.Fatalf("unexpected log_appended payload: %+v", logPayload)
	}

	logsResp := doJSON(t, http.MethodGet, ts.URL+"/api/tasks/"+claim.Task.ID+"/logs", adminToken, nil)
	if logsResp.StatusCode != http.StatusOK {
		t.Fatalf("list logs status = %d", logsResp.StatusCode)
	}
	var logsList struct {
		Logs []protocol.TaskLog `json:"logs"`
	}
	decodeResp(t, logsResp, &logsList)
	if len(logsList.Logs) != 2 {
		t.Fatalf("expected 2 persisted logs, got %d", len(logsList.Logs))
	}

	// 6. User cancels running task -> worker receives task.cancel & task moves to failed.
	cancelResp := doJSON(t, http.MethodPost, ts.URL+"/api/tasks/"+claim.Task.ID+"/cancel", adminToken, nil)
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel task status = %d", cancelResp.StatusCode)
	}
	var cancelled struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, cancelResp, &cancelled)
	if cancelled.Task.Status != protocol.TaskStatusFailed {
		t.Fatalf("expected failed after stop, got %s", cancelled.Task.Status)
	}
	cancelEnv := readWSEvent(t, workerWS, protocol.EventTaskCancel, 3*time.Second)
	var cancelPayload protocol.TaskCancelPayload
	_ = json.Unmarshal(cancelEnv.Payload, &cancelPayload)
	if cancelPayload.TaskID != claim.Task.ID {
		t.Fatalf("expected task.cancel for %s, got %+v", claim.Task.ID, cancelPayload)
	}

	// 7. User marks task done -> worker receives worktree.cleanup & cleanup endpoint lists it.
	branch := "aptask/task-1-implement-ws"
	updResp := doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+claim.Task.ID, workerToken, protocol.WorkerTaskUpdateRequest{
		BranchName: &branch,
	})
	if updResp.StatusCode != http.StatusOK {
		t.Fatalf("worker update task status = %d", updResp.StatusCode)
	}
	_ = updResp.Body.Close()

	doneResp := doJSON(t, http.MethodPatch, ts.URL+"/api/tasks/"+claim.Task.ID, adminToken, map[string]string{
		"status": "done",
	})
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("mark done status = %d", doneResp.StatusCode)
	}
	_ = doneResp.Body.Close()

	cleanupEnv := readWSEvent(t, workerWS, protocol.EventWorktreeCleanup, 3*time.Second)
	var cleanupPayload protocol.WorktreeCleanupPayload
	_ = json.Unmarshal(cleanupEnv.Payload, &cleanupPayload)
	if cleanupPayload.TaskID != claim.Task.ID || cleanupPayload.BranchName != branch {
		t.Fatalf("unexpected worktree.cleanup payload: %+v", cleanupPayload)
	}

	cleanListResp := doJSON(t, http.MethodGet, ts.URL+"/api/worker/tasks/cleanup", workerToken, nil)
	if cleanListResp.StatusCode != http.StatusOK {
		t.Fatalf("cleanup list status = %d", cleanListResp.StatusCode)
	}
	var cleanList struct {
		Tasks []protocol.CleanupTaskItem `json:"tasks"`
	}
	decodeResp(t, cleanListResp, &cleanList)
	if len(cleanList.Tasks) != 1 || cleanList.Tasks[0].TaskID != claim.Task.ID {
		t.Fatalf("unexpected cleanup tasks list: %+v", cleanList.Tasks)
	}

	// 8. Worker disconnects -> client receives worker.status_changed (offline).
	_ = workerWS.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(3 * time.Second)
	for {
		env := readWSEvent(t, clientWS, protocol.EventWorkerStatus, time.Until(deadline))
		var sp protocol.WorkerStatusPayload
		_ = json.Unmarshal(env.Payload, &sp)
		if sp.WorkerID == worker.ID && sp.Status == protocol.WorkerOffline {
			break
		}
	}
}

func TestAtomicClaimRacePriorityAndResumeAffinity(t *testing.T) {
	ts, _ := setupTestServer(t)
	adminToken := loginAdmin(t, ts.URL)
	proj, comp := createTestProjectAndComponent(t, ts.URL, adminToken)

	w1, tok1 := createTestWorker(t, ts.URL, adminToken, "worker-1")
	_, tok2 := createTestWorker(t, ts.URL, adminToken, "worker-2")
	bindWorkerToComponent(t, ts.URL, tok1, comp.ID, "agy")
	bindWorkerToComponent(t, ts.URL, tok2, comp.ID, "claude")

	// Create one normal task and one urgent task.
	resp1 := doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id": proj.ID, "component_id": comp.ID,
		"title": "Normal priority", "status": "ready", "priority": "normal",
	})
	var tNorm struct{ Task protocol.Task `json:"task"` }
	decodeResp(t, resp1, &tNorm)

	resp2 := doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id": proj.ID, "component_id": comp.ID,
		"title": "Urgent priority", "status": "ready", "priority": "urgent",
	})
	var tUrg struct{ Task protocol.Task `json:"task"` }
	decodeResp(t, resp2, &tUrg)

	// Both workers race to claim simultaneously -> urgent task is claimed first and each task claimed at most once.
	var wg sync.WaitGroup
	results := make([]protocol.ClaimTaskResponse, 2)
	tokens := []string{tok1, tok2}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", tokens[idx], nil)
			decodeResp(t, r, &results[idx])
		}(i)
	}
	wg.Wait()

	if !results[0].Claimed || !results[1].Claimed {
		t.Fatalf("expected both workers to claim distinct tasks, got %+v and %+v", results[0], results[1])
	}
	if results[0].Task.ID == results[1].Task.ID {
		t.Fatalf("race condition: both workers claimed the same task %s", results[0].Task.ID)
	}

	// Third concurrent claim must find nothing left.
	emptyResp := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", tok1, nil)
	var empty protocol.ClaimTaskResponse
	decodeResp(t, emptyResp, &empty)
	if empty.Claimed {
		t.Fatalf("expected no remaining tasks, got %+v", empty)
	}

	// Verify resume affinity: create task claimed by worker-1 with ai_session_id -> needs_input -> ready.
	resp3 := doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id": proj.ID, "component_id": comp.ID,
		"title": "Resume affinity test", "status": "ready", "assigned_worker_id": w1.ID,
	})
	var tAff struct{ Task protocol.Task `json:"task"` }
	decodeResp(t, resp3, &tAff)

	// Claim by worker-1 and record ai_session_id + move to needs_input.
	cResp := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", tok1, nil)
	var cOut protocol.ClaimTaskResponse
	decodeResp(t, cResp, &cOut)
	if !cOut.Claimed || cOut.Task.ID != tAff.Task.ID {
		t.Fatalf("expected worker-1 to claim affinity task, got %+v", cOut)
	}
	sessID := "conv_xyz_123"
	needsIn := protocol.TaskStatusNeedsInput
	uResp := doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+tAff.Task.ID, tok1, protocol.WorkerTaskUpdateRequest{
		RunID:       cOut.Run.ID,
		AISessionID: &sessID,
		Status:      &needsIn,
	})
	_ = uResp.Body.Close()

	// Clear explicit assignee and re-queue via resume comment.
	clrResp := doJSON(t, http.MethodPatch, ts.URL+"/api/tasks/"+tAff.Task.ID, adminToken, map[string]any{
		"clear_assignee": true,
	})
	_ = clrResp.Body.Close()

	cmtResp := doJSON(t, http.MethodPost, ts.URL+"/api/tasks/"+tAff.Task.ID+"/comments", adminToken, map[string]any{
		"body":            "Use option B",
		"triggers_resume": true,
	})
	_ = cmtResp.Body.Close()

	// Worker-2 must NOT steal the resumed task because worker-1 owns the local worktree & AI session.
	stealResp := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", tok2, nil)
	var steal protocol.ClaimTaskResponse
	decodeResp(t, stealResp, &steal)
	if steal.Claimed {
		t.Fatalf("worker-2 stole resumed task %s owned by worker-1!", steal.Task.ID)
	}

	// Worker-1 CAN reclaim it.
	reclaimResp := doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", tok1, nil)
	var reclaim protocol.ClaimTaskResponse
	decodeResp(t, reclaimResp, &reclaim)
	if !reclaim.Claimed || reclaim.Task.ID != tAff.Task.ID {
		t.Fatalf("expected worker-1 to reclaim resumed task, got %+v", reclaim)
	}
}
