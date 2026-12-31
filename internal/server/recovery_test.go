package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func TestWorkerReconnectAndWatchdogTaskRecovery(t *testing.T) {
	ts, st := setupTestServer(t)

	adminToken := loginUserToken(t, ts.URL, "admin@example.com", "supersecretpassword")

	// Create project + component.
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/projects", adminToken, map[string]any{
		"name":                     "Recovery Test",
		"create_default_component": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project: %d", resp.StatusCode)
	}
	var projRes struct {
		Project protocol.Project `json:"project"`
	}
	decodeResp(t, resp, &projRes)
	compID := projRes.Project.Components[0].ID

	// Register worker & bind component.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/workers", adminToken, map[string]any{"name": "resilient-worker"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create worker: %d", resp.StatusCode)
	}
	var workerRes struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	decodeResp(t, resp, &workerRes)
	workerID := workerRes.Worker.ID
	workerToken := workerRes.Token

	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/bindings", workerToken, map[string]any{
		"component_id": compID,
		"runner_type":  "agy",
		"local_path":   "/tmp/recovery-repo",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bind worker: %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Create a ready task.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":   projRes.Project.ID,
		"component_id": compID,
		"title":        "Long running migration",
		"status":       "ready",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create task: %d", resp.StatusCode)
	}
	var taskRes struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &taskRes)
	taskID := taskRes.Task.ID

	// Claim run #1 and record ai_session_id as if the AI CLI already started.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", workerToken, map[string]any{
		"component_ids": []string{compID},
	})
	var claim1 protocol.ClaimTaskResponse
	decodeResp(t, resp, &claim1)
	if !claim1.Claimed || claim1.PreviousRunInterrupted {
		t.Fatalf("unexpected initial claim: %+v", claim1)
	}

	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+taskID, workerToken, map[string]any{
		"run_id":        claim1.Run.ID,
		"ai_session_id": "conv_recovery_123",
		"branch_name":   "aptask/task-1-long-running-migration",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("record session: %d", resp.StatusCode)
	}
	resp.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws/worker"
	sendWorkerHello := func(activeIDs []string) *websocket.Conn {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + workerToken}},
		})
		if err != nil {
			t.Fatalf("worker ws dial: %v", err)
		}
		env, _ := protocol.NewWSEnvelope(protocol.EventWorkerHello, protocol.WorkerHelloPayload{
			Hostname:      "macbook",
			Version:       "0.2.2",
			ComponentIDs:  []string{compID},
			ActiveTaskIDs: activeIDs,
		})
		raw, _ := json.Marshal(env)
		if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatalf("write worker.hello: %v", err)
		}
		return conn
	}

	// 1. Brief network drop: worker reconnects STILL running taskID -> task MUST remain in_progress.
	conn1 := sendWorkerHello([]string{taskID})
	time.Sleep(150 * time.Millisecond)
	cur, err := st.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Status != protocol.TaskStatusInProgress {
		t.Fatalf("expected task to stay in_progress while active_task_ids includes it, got %q", cur.Status)
	}
	_ = conn1.Close(websocket.StatusNormalClosure, "")

	// 2. Worker restart / host reboot: worker reconnects with empty ActiveTaskIDs -> task auto-requeued to ready!
	conn2 := sendWorkerHello(nil)
	defer conn2.Close(websocket.StatusNormalClosure, "")

	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, frame, err := conn2.Read(readCtx)
	readCancel()
	if err != nil {
		t.Fatalf("expected task.available push after reconnect reconciliation: %v", err)
	}
	var availEnv protocol.WSEnvelope
	if err := json.Unmarshal(frame, &availEnv); err != nil || availEnv.Type != protocol.EventTaskAvailable {
		t.Fatalf("expected task.available envelope, got type=%q err=%v", availEnv.Type, err)
	}

	detail, err := st.GetTaskDetail(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Task.Status != protocol.TaskStatusReady {
		t.Fatalf("expected task re-queued to ready, got %q", detail.Task.Status)
	}
	if detail.Task.AISessionID != "conv_recovery_123" || detail.Task.BranchName != "aptask/task-1-long-running-migration" {
		t.Fatalf("expected session & branch preserved on recovery, got %+v", detail.Task)
	}
	if len(detail.Runs) != 1 || detail.Runs[0].Status != "interrupted" {
		t.Fatalf("expected run #1 marked interrupted, got %+v", detail.Runs)
	}

	// 3. Re-claiming the task sets PreviousRunInterrupted=true.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", workerToken, map[string]any{
		"component_ids": []string{compID},
	})
	var claim2 protocol.ClaimTaskResponse
	decodeResp(t, resp, &claim2)
	if !claim2.Claimed || !claim2.PreviousRunInterrupted || claim2.Task.AISessionID != "conv_recovery_123" {
		t.Fatalf("expected recovery claim with PreviousRunInterrupted=true, got %+v", claim2)
	}

	// 4. Offline worker watchdog reconciles task after grace period.
	_ = conn2.Close(websocket.StatusNormalClosure, "")
	time.Sleep(100 * time.Millisecond)
	oldTime := time.Now().UTC().Add(-10 * time.Minute)
	if _, err := st.DB().Exec(`UPDATE workers SET status = 'offline', last_seen_at = ? WHERE id = ?`, oldTime, workerID); err != nil {
		t.Fatal(err)
	}
	recRes, err := st.ReconcileOfflineWorkerTasks(context.Background(), time.Now().UTC().Add(-5*time.Minute), store.DefaultMaxConsecutiveInterrupts)
	if err != nil {
		t.Fatalf("ReconcileOfflineWorkerTasks: %v", err)
	}
	if len(recRes.Requeued) != 1 || recRes.Requeued[0].ID != taskID {
		t.Fatalf("expected task requeued by offline watchdog (interrupt 2/3), got %+v", recRes)
	}

	// 5. Third consecutive interrupt triggers crash-loop guard -> marks task failed instead of looping forever.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", workerToken, map[string]any{
		"component_ids": []string{compID},
	})
	var claim3 protocol.ClaimTaskResponse
	decodeResp(t, resp, &claim3)
	if !claim3.Claimed || !claim3.PreviousRunInterrupted {
		t.Fatalf("expected 3rd claim to succeed with PreviousRunInterrupted=true, got %+v", claim3)
	}

	recRes3, err := st.ReconcileWorkerActiveTasks(context.Background(), workerID, nil, store.DefaultMaxConsecutiveInterrupts)
	if err != nil {
		t.Fatalf("3rd reconcile: %v", err)
	}
	if len(recRes3.Failed) != 1 || recRes3.Failed[0].ID != taskID || recRes3.Failed[0].Status != protocol.TaskStatusFailed {
		t.Fatalf("expected crash-loop guard to fail task on 3rd consecutive interrupt, got %+v", recRes3)
	}
}
