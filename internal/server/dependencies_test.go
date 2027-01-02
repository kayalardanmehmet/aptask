package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"aptask/internal/protocol"
)

func depAPIReq(t *testing.T, ts *httptest.Server, method, path, token string, body any, dst any) int {
	t.Helper()
	resp := doJSON(t, method, ts.URL+path, token, body)
	if dst != nil {
		decodeResp(t, resp, dst)
	} else {
		_ = resp.Body.Close()
	}
	return resp.StatusCode
}

func TestTaskDependenciesWaitMergeAndStackBranch(t *testing.T) {
	ts, _ := setupTestServer(t)

	var loginResp struct{ Token string `json:"token"` }
	if code := depAPIReq(t, ts, http.MethodPost, "/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "supersecretpassword",
	}, &loginResp); code != http.StatusOK {
		t.Fatalf("admin login code=%d", code)
	}
	adminToken := loginResp.Token

	// Create project with 2 components to also test cross-component validation.
	var projResp struct{ Project protocol.Project `json:"project"` }
	code := depAPIReq(t, ts, http.MethodPost, "/api/projects", adminToken, map[string]any{
		"name": "DepApp",
		"components": []map[string]string{
			{"name": "Backend", "slug": "backend", "default_branch": "main"},
			{"name": "Web", "slug": "web", "default_branch": "main"},
		},
	}, &projResp)
	if code != http.StatusCreated {
		t.Fatalf("create project code=%d", code)
	}
	compA := projResp.Project.Components[0]
	compB := projResp.Project.Components[1]

	// Create and bind a worker to compA.
	var wrkResp struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	code = depAPIReq(t, ts, http.MethodPost, "/api/workers", adminToken, map[string]any{"name": "wrk-1"}, &wrkResp)
	if code != http.StatusCreated {
		t.Fatalf("create worker code=%d", code)
	}
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/bindings", wrkResp.Token, map[string]any{
		"component_id": compA.ID,
		"runner_type":  "agy",
		"local_path":   "/tmp/backend",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("upsert binding code=%d", code)
	}

	// 1. Create parent task (#1) in backlog + two ready children:
	//    - childWait (#2): default wait_merge
	//    - childStack (#3): stack_branch
	var parentResp struct{ Task protocol.Task `json:"task"` }
	code = depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id":   projResp.Project.ID,
		"component_id": compA.ID,
		"title":        "Parent task",
		"status":       "backlog",
	}, &parentResp)
	if code != http.StatusCreated {
		t.Fatalf("create parent code=%d", code)
	}

	var childWaitResp struct{ Task protocol.Task `json:"task"` }
	code = depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id":         projResp.Project.ID,
		"component_id":       compA.ID,
		"title":              "Child wait merge",
		"status":             "ready",
		"depends_on_task_id": parentResp.Task.ID,
	}, &childWaitResp)
	if code != http.StatusCreated {
		t.Fatalf("create childWait code=%d", code)
	}
	if childWaitResp.Task.DependencyMode != protocol.DependencyModeWaitMerge {
		t.Fatalf("expected default dependency_mode wait_merge, got %q", childWaitResp.Task.DependencyMode)
	}

	var childStackResp struct{ Task protocol.Task `json:"task"` }
	code = depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id":         projResp.Project.ID,
		"component_id":       compA.ID,
		"title":              "Child stack branch",
		"status":             "ready",
		"depends_on_task_id": parentResp.Task.ID,
		"dependency_mode":    "stack_branch",
	}, &childStackResp)
	if code != http.StatusCreated {
		t.Fatalf("create childStack code=%d", code)
	}

	// Neither child should be claimable while parent is in backlog.
	var claim protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claim)
	if code != http.StatusOK || claim.Claimed {
		t.Fatalf("expected no claim while parent in backlog; code=%d claimed=%v task=%+v", code, claim.Claimed, claim.Task)
	}

	// Move parent to ready -> worker claims parent (not children).
	code = depAPIReq(t, ts, http.MethodPatch, "/api/tasks/"+parentResp.Task.ID, adminToken, map[string]any{
		"status": "ready",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("queue parent code=%d", code)
	}

	claim = protocol.ClaimTaskResponse{}
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claim)
	if code != http.StatusOK || !claim.Claimed || claim.Task.ID != parentResp.Task.ID {
		t.Fatalf("expected parent to be claimed, got code=%d resp=%+v", code, claim)
	}
	if claim.BaseBranch != "main" {
		t.Fatalf("expected parent base_branch=main, got %q", claim.BaseBranch)
	}

	// While parent is in_progress, still neither child can be claimed.
	var claimBlocked protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claimBlocked)
	if code != http.StatusOK || claimBlocked.Claimed {
		t.Fatalf("expected children blocked while parent in_progress; resp=%+v", claimBlocked)
	}

	// Parent finishes into in_review with branch_name set -> childStack unlocks with base_branch = parent branch!
	parentBranch := "aptask/task-1-parent-task"
	code = depAPIReq(t, ts, http.MethodPatch, "/api/worker/tasks/"+parentResp.Task.ID, wrkResp.Token, map[string]any{
		"run_id":      claim.Run.ID,
		"branch_name": parentBranch,
		"status":      "in_review",
		"run_status":  "completed",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("finish parent code=%d", code)
	}

	var claimStack protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claimStack)
	if code != http.StatusOK || !claimStack.Claimed || claimStack.Task.ID != childStackResp.Task.ID {
		t.Fatalf("expected childStack claimed once parent is in_review; got %+v", claimStack)
	}
	if claimStack.BaseBranch != parentBranch || claimStack.Task.BaseBranch != parentBranch {
		t.Fatalf("expected stacked base_branch=%q, got resp=%q task=%q", parentBranch, claimStack.BaseBranch, claimStack.Task.BaseBranch)
	}

	// childWait MUST still remain blocked while parent is in_review (not done yet).
	var claimStillBlocked protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claimStillBlocked)
	if code != http.StatusOK || claimStillBlocked.Claimed {
		t.Fatalf("expected childWait still blocked while parent in_review; got %+v", claimStillBlocked)
	}

	// Mark parent done -> childWait unlocks with base_branch = main!
	code = depAPIReq(t, ts, http.MethodPatch, "/api/tasks/"+parentResp.Task.ID, adminToken, map[string]any{
		"status": "done",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("mark parent done code=%d", code)
	}

	var claimWait protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claimWait)
	if code != http.StatusOK || !claimWait.Claimed || claimWait.Task.ID != childWaitResp.Task.ID {
		t.Fatalf("expected childWait claimed once parent is done; got %+v", claimWait)
	}
	if claimWait.BaseBranch != "main" {
		t.Fatalf("expected childWait base_branch=main, got %q", claimWait.BaseBranch)
	}

	// 2. Validation: cross-component dependency rejected (400).
	code = depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id":         projResp.Project.ID,
		"component_id":       compB.ID,
		"title":              "Wrong component dep",
		"status":             "backlog",
		"depends_on_task_id": parentResp.Task.ID,
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cross-component dependency, got %d", code)
	}

	// 3. Validation: self-dependency & cycle rejected (400).
	code = depAPIReq(t, ts, http.MethodPatch, "/api/tasks/"+childWaitResp.Task.ID, adminToken, map[string]any{
		"depends_on_task_id": childWaitResp.Task.ID,
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for self-dependency, got %d", code)
	}

	// parent <- childWait; trying to make parent depend on childWait must fail with 400 (cycle).
	code = depAPIReq(t, ts, http.MethodPatch, "/api/tasks/"+parentResp.Task.ID, adminToken, map[string]any{
		"depends_on_task_id": childWaitResp.Task.ID,
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for dependency cycle, got %d", code)
	}

	// 4. Deleting a parent task clears child's depends_on_task_id so child becomes claimable.
	var p2Resp, c2Resp struct{ Task protocol.Task `json:"task"` }
	depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id": projResp.Project.ID, "component_id": compA.ID, "title": "Temp Parent", "status": "backlog",
	}, &p2Resp)
	depAPIReq(t, ts, http.MethodPost, "/api/tasks", adminToken, map[string]any{
		"project_id": projResp.Project.ID, "component_id": compA.ID, "title": "Orphaned Child", "status": "ready",
		"depends_on_task_id": p2Resp.Task.ID,
	}, &c2Resp)

	code = depAPIReq(t, ts, http.MethodDelete, "/api/tasks/"+p2Resp.Task.ID, adminToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("delete temp parent code=%d", code)
	}

	var claimOrphan protocol.ClaimTaskResponse
	code = depAPIReq(t, ts, http.MethodPost, "/api/worker/tasks/claim", wrkResp.Token, map[string]any{
		"component_ids": []string{compA.ID},
	}, &claimOrphan)
	if code != http.StatusOK || !claimOrphan.Claimed || claimOrphan.Task.ID != c2Resp.Task.ID {
		t.Fatalf("expected child unblocked after parent deletion; got %+v", claimOrphan)
	}
	if claimOrphan.Task.DependsOnTaskID != nil {
		t.Fatalf("expected depends_on_task_id cleared on parent deletion, got %v", *claimOrphan.Task.DependsOnTaskID)
	}
}
