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

func loginUserToken(t *testing.T, baseURL, email, password string) string {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/api/auth/login", "", map[string]string{
		"email":    email,
		"password": password,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 logging in %s, got %d", email, resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	decodeResp(t, resp, &out)
	if out.Token == "" {
		t.Fatalf("empty token for %s", email)
	}
	return out.Token
}

func TestPhase7WorkspaceSettingsModelTiersAndRunObservability(t *testing.T) {
	ts, _ := setupTestServer(t)

	// 1. Admin login + create non-admin member.
	adminToken := loginUserToken(t, ts.URL, "admin@example.com", "supersecretpassword")
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/users", adminToken, map[string]string{
		"email":    "member@example.com",
		"name":     "Member",
		"password": "memberpassword123",
		"role":     "member",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating member, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	memberToken := loginUserToken(t, ts.URL, "member@example.com", "memberpassword123")

	// 2. GET /api/settings returns built-in defaults for both admin and member.
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/settings", memberToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/settings for member, got %d", resp.StatusCode)
	}
	var settingsResp struct {
		Settings protocol.WorkspaceSettings `json:"settings"`
		Defaults protocol.WorkspaceSettings `json:"defaults"`
	}
	decodeResp(t, resp, &settingsResp)
	if settingsResp.Settings.DefaultModelTier != protocol.ModelTierBalanced {
		t.Fatalf("expected balanced default tier, got %q", settingsResp.Settings.DefaultModelTier)
	}
	if agy := settingsResp.Settings.RunnerTiers[protocol.RunnerAntigravity]; agy.Fast.Model != "gemini-helium" || agy.Balanced.Model != "gemini-4-neon" || agy.Deep.Model != "gemini-4-carbon" || agy.Deep.Effort != "high" {
		t.Fatalf("unexpected built-in agy runner tiers: %+v", agy)
	}
	if claude := settingsResp.Settings.RunnerTiers[protocol.RunnerClaude]; claude.Fast.Model != "haiku" || claude.Balanced.Model != "sonnet" || claude.Deep.Model != "opus" || claude.Fast.Effort != "high" {
		t.Fatalf("unexpected built-in claude runner tiers: %+v", claude)
	}

	// 3. Non-admin member cannot PATCH /api/settings (403).
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/settings", memberToken, map[string]any{
		"default_model_tier": "deep",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member PATCH /api/settings, got %d", resp.StatusCode)
	}

	// 4. Invalid default_model_tier or effort is rejected (400).
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/settings", adminToken, map[string]any{
		"default_model_tier": "default",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-concrete default_model_tier, got %d", resp.StatusCode)
	}

	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/settings", adminToken, map[string]any{
		"runner_tiers": map[string]any{
			"agy": map[string]any{
				"fast": map[string]string{"model": "gemini-helium", "effort": "turbo"},
			},
		},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid effort, got %d", resp.StatusCode)
	}

	// Connect a WS client to verify live settings.updated broadcast.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws/client"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsConn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + memberToken}},
	})
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer wsConn.Close(websocket.StatusNormalClosure, "")

	// 5. Admin updates default_model_tier + custom agy/claude model & effort.
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/settings", adminToken, map[string]any{
		"default_model_tier": "deep",
		"runner_tiers": map[string]any{
			"agy": map[string]any{
				"fast":     map[string]string{"model": "gemini-helium", "effort": "medium"},
				"balanced": map[string]string{"model": "gemini-4-neon", "effort": "high"},
				"deep":     map[string]string{"model": "gemini-4-carbon", "effort": "xhigh"},
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating settings, got %d", resp.StatusCode)
	}
	decodeResp(t, resp, &settingsResp)
	if settingsResp.Settings.DefaultModelTier != protocol.ModelTierDeep ||
		settingsResp.Settings.RunnerTiers[protocol.RunnerAntigravity].Deep.Effort != "xhigh" {
		t.Fatalf("unexpected saved settings: %+v", settingsResp.Settings)
	}

	// Verify WS client receives settings.updated event.
	_, rawFrame, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatalf("failed reading settings.updated WS event: %v", err)
	}
	var env protocol.WSEnvelope
	if err := json.Unmarshal(rawFrame, &env); err != nil {
		t.Fatalf("unmarshal WS envelope: %v", err)
	}
	if env.Type != protocol.EventSettingsUpdated {
		t.Fatalf("expected event %q, got %q", protocol.EventSettingsUpdated, env.Type)
	}

	// 6. Create project with Turkish name -> clean transliterated slug.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/projects", adminToken, map[string]any{
		"name":                     "Ödeme İşlemleri",
		"create_default_component": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating project, got %d", resp.StatusCode)
	}
	var projRes struct {
		Project protocol.Project `json:"project"`
	}
	decodeResp(t, resp, &projRes)
	if projRes.Project.Slug != "odeme-islemleri" {
		t.Fatalf("expected transliterated project slug 'odeme-islemleri', got %q", projRes.Project.Slug)
	}
	if store.Slugify("Çağrı Merkezi") != "cagri-merkezi" {
		t.Fatalf("unexpected store.Slugify output: %q", store.Slugify("Çağrı Merkezi"))
	}
	compID := projRes.Project.Components[0].ID

	// 7. Register an agy worker and a claude worker bound to the component.
	createWorker := func(name string, runnerType protocol.RunnerType) (string, string) {
		r := doJSON(t, http.MethodPost, ts.URL+"/api/workers", adminToken, map[string]any{"name": name})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("expected 201 creating worker %s, got %d", name, r.StatusCode)
		}
		var out struct {
			Worker protocol.Worker `json:"worker"`
			Token  string          `json:"token"`
		}
		decodeResp(t, r, &out)
		rb := doJSON(t, http.MethodPost, ts.URL+"/api/worker/bindings", out.Token, map[string]any{
			"component_id": compID,
			"runner_type":  runnerType,
			"local_path":   "/tmp/" + name,
		})
		if rb.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 binding worker %s, got %d", name, rb.StatusCode)
		}
		rb.Body.Close()
		return out.Worker.ID, out.Token
	}
	agyWorkerID, agyToken := createWorker("agy-worker", protocol.RunnerAntigravity)
	claudeWorkerID, claudeToken := createWorker("claude-worker", protocol.RunnerClaude)

	// Verify /api/worker/whoami returns workspace settings.
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/worker/whoami", agyToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on worker whoami, got %d", resp.StatusCode)
	}
	var whoami struct {
		Settings protocol.WorkspaceSettings `json:"settings"`
	}
	decodeResp(t, resp, &whoami)
	if whoami.Settings.DefaultModelTier != protocol.ModelTierDeep {
		t.Fatalf("expected whoami settings default_model_tier=deep, got %+v", whoami.Settings)
	}

	// 8. Create task #1 omitting model_tier (defaults to 'default' -> resolves to workspace default 'deep').
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":         projRes.Project.ID,
		"component_id":       compID,
		"title":              "Default tier task",
		"status":             "ready",
		"assigned_worker_id": agyWorkerID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating task 1, got %d", resp.StatusCode)
	}
	var task1Res struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &task1Res)
	if task1Res.Task.ModelTier != protocol.ModelTierDefault {
		t.Fatalf("expected model_tier='default', got %q", task1Res.Task.ModelTier)
	}

	// 9. Create task #2 with explicit model_tier='fast' for claude worker, then patch to 'balanced'.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/tasks", adminToken, map[string]any{
		"project_id":         projRes.Project.ID,
		"component_id":       compID,
		"title":              "Claude explicit tier task",
		"status":             "backlog",
		"model_tier":         "fast",
		"assigned_worker_id": claudeWorkerID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating task 2, got %d", resp.StatusCode)
	}
	var task2Res struct {
		Task protocol.Task `json:"task"`
	}
	decodeResp(t, resp, &task2Res)
	if task2Res.Task.ModelTier != protocol.ModelTierFast {
		t.Fatalf("expected model_tier='fast', got %q", task2Res.Task.ModelTier)
	}

	// Patch task 2 to balanced & ready.
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/tasks/"+task2Res.Task.ID, adminToken, map[string]any{
		"model_tier": "balanced",
		"status":     "ready",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 patching task 2, got %d", resp.StatusCode)
	}
	decodeResp(t, resp, &task2Res)
	if task2Res.Task.ModelTier != protocol.ModelTierBalanced {
		t.Fatalf("expected patched model_tier='balanced', got %q", task2Res.Task.ModelTier)
	}

	// 10. agy worker claims task 1 -> gets effective_model_tier='deep', model='gemini-4-carbon', effort='xhigh'.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", agyToken, map[string]any{
		"component_ids": []string{compID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 claiming task 1, got %d", resp.StatusCode)
	}
	var claim1 protocol.ClaimTaskResponse
	decodeResp(t, resp, &claim1)
	if !claim1.Claimed || claim1.EffectiveModelTier != protocol.ModelTierDeep || claim1.Model != "gemini-4-carbon" || claim1.Effort != "xhigh" {
		t.Fatalf("unexpected agy claim response: %+v", claim1)
	}
	if claim1.Run == nil || claim1.Run.ModelTier != protocol.ModelTierDeep || claim1.Run.Model != "gemini-4-carbon" || claim1.Run.Effort != "xhigh" {
		t.Fatalf("unexpected agy run metadata: %+v", claim1.Run)
	}

	// 11. claude worker claims task 2 -> gets effective_model_tier='balanced', model='sonnet', effort='high'.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/worker/tasks/claim", claudeToken, map[string]any{
		"component_ids": []string{compID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 claiming task 2, got %d", resp.StatusCode)
	}
	var claim2 protocol.ClaimTaskResponse
	decodeResp(t, resp, &claim2)
	if !claim2.Claimed || claim2.EffectiveModelTier != protocol.ModelTierBalanced || claim2.Model != "sonnet" || claim2.Effort != "high" {
		t.Fatalf("unexpected claude claim response: %+v", claim2)
	}

	// 12. claude worker refines concrete resolved model ID on PATCH /api/worker/tasks/{id}.
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+claim2.Task.ID, claudeToken, map[string]any{
		"run_id":     claim2.Run.ID,
		"model":      "claude-sonnet-4-6",
		"status":     "in_review",
		"run_status": "completed",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 updating claude task, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Verify GET /api/tasks/{id} returns updated run model/tier/effort.
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/tasks/"+claim2.Task.ID, adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 fetching task detail, got %d", resp.StatusCode)
	}
	var detail protocol.TaskDetail
	decodeResp(t, resp, &detail)
	if len(detail.Runs) != 1 || detail.Runs[0].ModelTier != protocol.ModelTierBalanced || detail.Runs[0].Model != "claude-sonnet-4-6" || detail.Runs[0].Effort != "high" {
		t.Fatalf("unexpected persisted task_runs: %+v", detail.Runs)
	}

	// 13. Backwards compatibility: legacy worker PATCH without model/effort preserves initial run metadata.
	resp = doJSON(t, http.MethodPatch, ts.URL+"/api/worker/tasks/"+claim1.Task.ID, agyToken, map[string]any{
		"run_id":     claim1.Run.ID,
		"status":     "in_review",
		"run_status": "completed",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 legacy worker PATCH, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doJSON(t, http.MethodGet, ts.URL+"/api/tasks/"+claim1.Task.ID, adminToken, nil)
	var detail1 protocol.TaskDetail
	decodeResp(t, resp, &detail1)
	if len(detail1.Runs) != 1 || detail1.Runs[0].Model != "gemini-4-carbon" || detail1.Runs[0].Effort != "xhigh" {
		t.Fatalf("expected initial run model/effort preserved on legacy PATCH, got %+v", detail1.Runs)
	}
}
