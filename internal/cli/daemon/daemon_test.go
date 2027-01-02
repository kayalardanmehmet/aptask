package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aptask/internal/cli"
	"aptask/internal/cli/client"
	"aptask/internal/cli/config"
	"aptask/internal/cli/daemon"
	"aptask/internal/cli/runner"
	"aptask/internal/cli/worktree"
	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/store"
)

type testExecutor struct {
	client     *client.Client
	mu         sync.Mutex
	executedCh chan daemon.ExecutionContext
	blockOnRun bool
	cancelled  chan string
}

func (e *testExecutor) Execute(ctx context.Context, ec daemon.ExecutionContext) error {
	ec.Log("step", "executor started inside "+ec.WorktreePath)
	e.executedCh <- ec

	if e.blockOnRun {
		<-ctx.Done()
		e.cancelled <- ec.Task.ID
		return ctx.Err()
	}

	inReview := protocol.TaskStatusInReview
	summary := "Prepared branch " + ec.BranchName
	_, err := e.client.UpdateTask(ctx, ec.Task.ID, protocol.WorkerTaskUpdateRequest{
		RunID:         ec.Run.ID,
		Status:        &inReview,
		ResultSummary: &summary,
		RunStatus:     "completed",
	})
	return err
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev",
			"GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev",
			"GIT_COMMITTER_EMAIL=dev@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Dev")
	run("config", "user.email", "dev@example.com")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("API_KEY=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go")
	run("commit", "-m", "init")
	return dir
}

func doAPI(t *testing.T, method, url, token string, body any, dst any) int {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if dst != nil {
		if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
			t.Fatalf("decode %s %s: %v", method, url, err)
		}
	}
	return resp.StatusCode
}

func TestEndToEndLoginInitDaemonWorktreeAndCleanup(t *testing.T) {
	// 1. Boot real server + SQLite store.
	dbPath := filepath.Join(t.TempDir(), "aptask.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "password1234",
	}, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
	})

	// 2. Admin logs in, creates Project + Component + Worker.
	var loginOut struct{ Token string `json:"token"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "password1234",
	}, &loginOut); code != http.StatusOK {
		t.Fatalf("admin login code = %d", code)
	}

	var projOut struct{ Project protocol.Project `json:"project"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{
		"name": "Commerce",
		"components": []map[string]string{
			{"name": "API", "slug": "api", "default_branch": "main"},
		},
	}, &projOut); code != http.StatusCreated {
		t.Fatalf("create project code = %d", code)
	}
	comp := projOut.Project.Components[0]

	var wrkOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{
		"name": "workstation-1",
	}, &wrkOut); code != http.StatusCreated {
		t.Fatalf("create worker code = %d", code)
	}

	// 3. Test `aptask login` & `aptask init --non-interactive` in a real temp git repo.
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv(config.EnvConfigPathOverride, cfgPath)

	var outBuf bytes.Buffer
	if err := cli.RunLogin([]string{
		"--server", ts.URL,
		"--token", wrkOut.Token,
		"--worktrees-dir", wtDir,
	}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("RunLogin failed: %v", err)
	}
	if info, err := os.Stat(cfgPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json mode 0600, got err=%v mode=%v", err, info.Mode().Perm())
	}

	repoDir := initGitRepo(t)
	origWD, _ := os.Getwd()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	outBuf.Reset()
	if err := cli.RunInit([]string{
		"--non-interactive",
		"--component", comp.ID,
		"--runner", "agy",
		"--copy-files", ".env",
		"--setup", "echo setup-ok > .setup_marker",
	}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("RunInit failed: %v", err)
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(cfg.Repos) != 1 || cfg.Repos[0].ComponentID != comp.ID {
		t.Fatalf("expected 1 bound repo, got %+v", cfg.Repos)
	}

	// 4. Start daemon in background with testExecutor.
	apiClient := client.New(cfg.ServerURL, cfg.WorkerToken)
	execStub := &testExecutor{
		client:     apiClient,
		executedCh: make(chan daemon.ExecutionContext, 4),
		cancelled:  make(chan string, 4),
	}
	d := daemon.New(daemon.Options{
		Config:            cfg,
		Client:            apiClient,
		Worktrees:         worktree.NewManager(cfg.WorktreesDir),
		Executor:          execStub,
		HeartbeatInterval: 200 * time.Millisecond,
		PollInterval:      5 * time.Second,
	})

	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	daemonDone := make(chan error, 1)
	go func() {
		daemonDone <- d.Run(daemonCtx)
	}()
	t.Cleanup(func() {
		daemonCancel()
		<-daemonDone
	})

	// Wait until worker is connected in the Hub.
	deadline := time.Now().Add(5 * time.Second)
	for !srv.Hub().IsWorkerConnected(wrkOut.Worker.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("daemon did not connect to WS hub in time")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 5. Create a 'ready' task -> daemon receives WS task.available, claims, provisions worktree, runs setup & executor.
	var taskOut struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Add Health Metrics",
		"status":       "ready",
	}, &taskOut); code != http.StatusCreated {
		t.Fatalf("create task code = %d", code)
	}

	var ec daemon.ExecutionContext
	select {
	case ec = <-execStub.executedCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for daemon to claim and prepare worktree")
	}

	if ec.Task.ID != taskOut.Task.ID {
		t.Fatalf("expected task %s, got %s", taskOut.Task.ID, ec.Task.ID)
	}
	if !strings.HasPrefix(ec.BranchName, "aptask/task-1-add-health-metrics") {
		t.Fatalf("unexpected branch name: %q", ec.BranchName)
	}
	if _, err := os.Stat(filepath.Join(ec.WorktreePath, ".env")); err != nil {
		t.Fatalf("expected .env copied into worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ec.WorktreePath, ".setup_marker")); err != nil {
		t.Fatalf("expected setup_command output file in worktree: %v", err)
	}

	// Wait briefly for executor status update and log flush.
	deadline = time.Now().Add(5 * time.Second)
	for {
		var detail protocol.TaskDetail
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, nil, &detail)
		if detail.Task.Status == protocol.TaskStatusInReview && detail.Task.BranchName == ec.BranchName {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not reach in_review with branch_name; got %+v", detail.Task)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Verify logs were streamed over WS and persisted in SQLite.
	var logsOut struct{ Logs []protocol.TaskLog `json:"logs"` }
	doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID+"/logs", loginOut.Token, nil, &logsOut)
	if len(logsOut.Logs) == 0 {
		t.Fatalf("expected streamed task logs persisted in SQLite")
	}

	// 6. Mark task 'done' -> server sends WS worktree.cleanup -> daemon removes worktree automatically.
	if code := doAPI(t, http.MethodPatch, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, map[string]string{
		"status": "done",
	}, nil); code != http.StatusOK {
		t.Fatalf("mark task done code = %d", code)
	}

	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ec.WorktreePath); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected daemon to auto-clean worktree %s on Done", ec.WorktreePath)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 7. Test remote cancel stops a running task cleanly.
	execStub.blockOnRun = true
	var task2Out struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Long Running Job",
		"status":       "ready",
	}, &task2Out); code != http.StatusCreated {
		t.Fatalf("create task 2 code = %d", code)
	}

	select {
	case <-execStub.executedCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for task 2 execution")
	}

	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks/"+task2Out.Task.ID+"/cancel", loginOut.Token, nil, nil); code != http.StatusOK {
		t.Fatalf("cancel task 2 code = %d", code)
	}

	select {
	case cancelledID := <-execStub.cancelled:
		if cancelledID != task2Out.Task.ID {
			t.Fatalf("expected cancelled task %s, got %s", task2Out.Task.ID, cancelledID)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for daemon to cancel task 2 context")
	}
}

func TestPhase3EndToEndNeedsInputResumeDeliveryAndCancel(t *testing.T) {
	// 1. Boot real server + SQLite store.
	dbPath := filepath.Join(t.TempDir(), "aptask.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "password1234",
	}, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
	})

	// 2. Setup admin, project, component, worker.
	var loginOut struct{ Token string `json:"token"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "password1234",
	}, &loginOut)

	var projOut struct{ Project protocol.Project `json:"project"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{
		"name": "Platform",
		"components": []map[string]string{
			{"name": "Backend", "slug": "backend", "default_branch": "main"},
		},
	}, &projOut)
	comp := projOut.Project.Components[0]

	var wrkOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{
		"name": "dev-mac",
	}, &wrkOut)

	// 3. Create a bare remote + local repo so real git push works end-to-end.
	bareDir := filepath.Join(t.TempDir(), "remote.git")
	runGitCmd := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev",
			"GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev",
			"GIT_COMMITTER_EMAIL=dev@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGitCmd(filepath.Dir(bareDir), "init", "--bare", "-b", "main", bareDir)

	repoDir := initGitRepo(t)
	runGitCmd(repoDir, "config", "user.name", "Dev")
	runGitCmd(repoDir, "config", "user.email", "dev@example.com")
	runGitCmd(repoDir, "remote", "add", "origin", bareDir)
	runGitCmd(repoDir, "push", "-u", "origin", "main")

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv(config.EnvConfigPathOverride, cfgPath)

	var outBuf bytes.Buffer
	if err := cli.RunLogin([]string{"--server", ts.URL, "--token", wrkOut.Token, "--worktrees-dir", wtDir}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("login: %v", err)
	}
	origWD, _ := os.Getwd()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := cli.RunInit([]string{
		"--non-interactive",
		"--component", comp.ID,
		"--runner", "agy",
		"--auto-pr=false",
	}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}

	// 4. Create a fake `agy` binary:
	//    - If invoked with --conversation conv_e2e_1, creates feature.go and completes.
	//    - If prompt contains "SLEEP_FOREVER", emits session ID and sleeps until killed.
	//    - Otherwise emits conv_e2e_1 and asks a clarifying question (needs_input).
	fakeAgy := filepath.Join(t.TempDir(), "fake-agy.sh")
	script := strings.ReplaceAll(`#!/bin/sh
IS_RESUME=0
IS_SLEEP=0
for arg in "$@"; do
  if [ "$arg" = "conv_e2e_1" ]; then
    IS_RESUME=1
  fi
  case "$arg" in
    *SLEEP_FOREVER*) IS_SLEEP=1 ;;
  esac
done

if [ "$IS_SLEEP" = "1" ]; then
  printf '%s\n' '{"type":"init","conversation_id":"conv_cancel_99"}'
  sleep 30
  exit 0
fi

if [ "$IS_RESUME" = "1" ]; then
  printf '%s\n' '{"type":"init","conversation_id":"conv_e2e_1"}'
  printf '%s\n' '{"type":"tool_use","tool_name":"Write","input":{"file_path":"feature.go"}}'
  printf 'package main\nfunc Feature() string { return "ok" }\n' > feature.go
  printf '%s\n' '{"type":"result","conversation_id":"conv_e2e_1","result":"Implemented feature.\n___aptask-result\n{\"status\":\"completed\",\"summary\":\"Added Feature() in feature.go\",\"commit_message\":\"feat: add Feature helper\"}\n___"}'
  exit 0
fi

printf '%s\n' '{"type":"init","conversation_id":"conv_e2e_1"}'
printf '%s\n' '{"type":"tool_use","tool_name":"Read","input":{"file_path":"main.go"}}'
printf '%s\n' '{"type":"result","conversation_id":"conv_e2e_1","result":"Need choice.\n___aptask-result\n{\"status\":\"needs_input\",\"summary\":\"Clarification needed\",\"question\":\"Should Feature return ok?\"}\n___"}'
`, "___", "```")
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	apiClient := client.New(cfg.ServerURL, cfg.WorkerToken)
	execReal := daemon.NewRunnerExecutor(apiClient)
	execReal.GracePeriod = 200 * time.Millisecond
	execReal.RunnerFactory = func(rt protocol.RunnerType) (runner.Runner, error) {
		return runner.New(rt, runner.WithBinaryPath(fakeAgy))
	}

	d := daemon.New(daemon.Options{
		Config:            cfg,
		Client:            apiClient,
		Worktrees:         worktree.NewManager(cfg.WorktreesDir),
		Executor:          execReal,
		HeartbeatInterval: 200 * time.Millisecond,
		PollInterval:      5 * time.Second,
	})
	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- d.Run(daemonCtx) }()
	t.Cleanup(func() {
		daemonCancel()
		<-daemonDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for !srv.Hub().IsWorkerConnected(wrkOut.Worker.ID) {
		if time.Now().After(deadline) {
			t.Fatal("daemon did not connect to WS hub")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 5. Create ready task -> should reach needs_input with conv_e2e_1 and an AI comment.
	var taskOut struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Implement Feature",
		"status":       "ready",
	}, &taskOut); code != http.StatusCreated {
		t.Fatalf("create task code = %d", code)
	}

	var detail protocol.TaskDetail
	deadline = time.Now().Add(10 * time.Second)
	for {
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, nil, &detail)
		if detail.Task.Status == protocol.TaskStatusNeedsInput {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not reach needs_input; got %+v", detail.Task)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if detail.Task.AISessionID != "conv_e2e_1" {
		t.Fatalf("expected ai_session_id conv_e2e_1, got %q", detail.Task.AISessionID)
	}
	if detail.Task.PendingQuestion != "Should Feature return ok?" {
		t.Fatalf("unexpected pending_question: %q", detail.Task.PendingQuestion)
	}
	if len(detail.Comments) != 1 || detail.Comments[0].AuthorType != protocol.CommentAuthorAI {
		t.Fatalf("expected 1 AI comment on needs_input, got %+v", detail.Comments)
	}

	// Verify GET /api/worker/tasks/{id} works by both task ID and #seq for `aptask attach`.
	lookupBySeq, err := apiClient.GetTask(context.Background(), "#1")
	if err != nil || lookupBySeq.Task.ID != taskOut.Task.ID || lookupBySeq.Task.AISessionID != "conv_e2e_1" {
		t.Fatalf("worker GetTask(#1) failed: resp=%+v err=%v", lookupBySeq, err)
	}

	// 6. Human replies with triggers_resume=true -> daemon resumes --conversation conv_e2e_1, commits, pushes -> in_review.
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks/"+taskOut.Task.ID+"/comments", loginOut.Token, map[string]any{
		"body":            "Yes, return ok.",
		"triggers_resume": true,
	}, nil); code != http.StatusCreated {
		t.Fatalf("post resume comment code = %d", code)
	}

	deadline = time.Now().Add(10 * time.Second)
	for {
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, nil, &detail)
		if detail.Task.Status == protocol.TaskStatusInReview {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("resumed task did not reach in_review; got %+v", detail.Task)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if detail.Task.ResultSummary != "Added Feature() in feature.go" {
		t.Fatalf("unexpected result_summary: %q", detail.Task.ResultSummary)
	}
	if len(detail.Comments) < 3 || detail.Comments[len(detail.Comments)-1].AuthorType != protocol.CommentAuthorAI {
		t.Fatalf("expected AI review comment after resume, got %+v", detail.Comments)
	}

	// Verify the feature branch was pushed to bare remote with feature.go!
	tree := runGitCmd(bareDir, "ls-tree", "-r", "--name-only", detail.Task.BranchName)
	if !strings.Contains(tree, "feature.go") {
		t.Fatalf("expected feature.go pushed to bare remote branch %s; got:\n%s", detail.Task.BranchName, tree)
	}

	// 7. Remote cancel kills running fake agy process cleanly while preserving early ai_session_id.
	var task2Out struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "SLEEP_FOREVER task",
		"status":       "ready",
	}, &task2Out); code != http.StatusCreated {
		t.Fatalf("create task 2 code = %d", code)
	}

	// Wait until early ai_session_id conv_cancel_99 is recorded on server.
	deadline = time.Now().Add(10 * time.Second)
	for {
		var d2 protocol.TaskDetail
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+task2Out.Task.ID, loginOut.Token, nil, &d2)
		if d2.Task.Status == protocol.TaskStatusInProgress && d2.Task.AISessionID == "conv_cancel_99" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task 2 never captured early session id; got %+v", d2.Task)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks/"+task2Out.Task.ID+"/cancel", loginOut.Token, nil, nil); code != http.StatusOK {
		t.Fatalf("cancel task 2 code = %d", code)
	}

	// Verify task stays failed with session preserved and worktree intact.
	time.Sleep(300 * time.Millisecond)
	var d2 protocol.TaskDetail
	doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+task2Out.Task.ID, loginOut.Token, nil, &d2)
	if d2.Task.Status != protocol.TaskStatusFailed || d2.Task.AISessionID != "conv_cancel_99" {
		t.Fatalf("expected failed task with preserved session id, got %+v", d2.Task)
	}
	wtMgr := worktree.NewManager(cfg.WorktreesDir)
	wtInfo, found := wtMgr.FindWorktreeByTaskID(context.Background(), task2Out.Task.ID)
	if !found {
		t.Fatalf("expected worktree preserved after cancel")
	}
	meta, err := worktree.LoadSessionMetadata(wtInfo.Path)
	if err != nil || meta.AISessionID != "conv_cancel_99" {
		t.Fatalf("expected local .aptask/session.json with conv_cancel_99, got meta=%+v err=%v", meta, err)
	}
}

func TestDaemonHotReloadsNewRepoBindingWithoutRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aptask.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "password1234",
	}, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
	})

	var loginOut struct{ Token string `json:"token"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "password1234",
	}, &loginOut)

	var projOut struct{ Project protocol.Project `json:"project"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{
		"name": "Kuyum",
		"components": []map[string]string{
			{"name": "Default", "slug": "default", "default_branch": "main"},
		},
	}, &projOut)
	comp := projOut.Project.Components[0]

	var wrkOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{
		"name": "mac-mini",
	}, &wrkOut)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv(config.EnvConfigPathOverride, cfgPath)

	var outBuf bytes.Buffer
	if err := cli.RunLogin([]string{"--server", ts.URL, "--token", wrkOut.Token, "--worktrees-dir", wtDir}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("login: %v", err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Repos) != 0 {
		t.Fatalf("expected 0 repos initially, got %d", len(cfg.Repos))
	}

	// Start daemon BEFORE running `aptask init` in the repo.
	apiClient := client.New(cfg.ServerURL, cfg.WorkerToken)
	execStub := &testExecutor{
		client:     apiClient,
		executedCh: make(chan daemon.ExecutionContext, 2),
		cancelled:  make(chan string, 2),
	}
	d := daemon.New(daemon.Options{
		Config:               cfg,
		ConfigLoader:         config.LoadGlobal,
		ConfigReloadInterval: 100 * time.Millisecond,
		Client:               apiClient,
		Worktrees:            worktree.NewManager(cfg.WorktreesDir),
		Executor:             execStub,
		HeartbeatInterval:    200 * time.Millisecond,
		PollInterval:         5 * time.Second,
	})
	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- d.Run(daemonCtx) }()
	t.Cleanup(func() {
		daemonCancel()
		<-daemonDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for !srv.Hub().IsWorkerConnected(wrkOut.Worker.ID) {
		if time.Now().After(deadline) {
			t.Fatal("daemon did not connect to WS hub")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Bind a brand new repository while the daemon is already running.
	repoDir := initGitRepo(t)
	origWD, _ := os.Getwd()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	outBuf.Reset()
	if err := cli.RunInit([]string{
		"--non-interactive",
		"--component", comp.ID,
		"--runner", "agy",
	}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("RunInit while daemon running: %v", err)
	}

	// Create a ready task for the newly bound component; daemon should hot-reload & claim it without restart.
	var taskOut struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Picked up after hot reload",
		"status":       "ready",
	}, &taskOut); code != http.StatusCreated {
		t.Fatalf("create task code = %d", code)
	}

	select {
	case ec := <-execStub.executedCh:
		if ec.Task.ID != taskOut.Task.ID {
			t.Fatalf("expected task %s, got %s", taskOut.Task.ID, ec.Task.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for running daemon to hot-reload config and claim task")
	}
}

func TestDaemonRepoConfigLoadTimeoutReportsFailureAndLogs(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aptask.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "password1234",
	}, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
	})

	var loginOut struct{ Token string `json:"token"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "password1234",
	}, &loginOut)

	var projOut struct{ Project protocol.Project `json:"project"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{
		"name": "Stalled",
		"components": []map[string]string{
			{"name": "Default", "slug": "default", "default_branch": "main"},
		},
	}, &projOut)
	comp := projOut.Project.Components[0]

	var wrkOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{
		"name": "mac-mini",
	}, &wrkOut)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv(config.EnvConfigPathOverride, cfgPath)

	var outBuf bytes.Buffer
	if err := cli.RunLogin([]string{"--server", ts.URL, "--token", wrkOut.Token, "--worktrees-dir", wtDir}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("login: %v", err)
	}
	repoDir := initGitRepo(t)
	origWD, _ := os.Getwd()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := cli.RunInit([]string{"--non-interactive", "--component", comp.ID, "--runner", "agy"}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an OS-blocked open() syscall (such as macOS TCC Desktop prompt).
	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })

	apiClient := client.New(cfg.ServerURL, cfg.WorkerToken)
	d := daemon.New(daemon.Options{
		Config: cfg,
		RepoConfigLoader: func(repoPath string) (protocol.RepoBindingConfig, error) {
			<-unblock
			return protocol.RepoBindingConfig{}, context.DeadlineExceeded
		},
		RepoConfigWarnAfter:   80 * time.Millisecond,
		RepoConfigLoadTimeout: 250 * time.Millisecond,
		Client:                apiClient,
		Worktrees:             worktree.NewManager(cfg.WorktreesDir),
		HeartbeatInterval:     200 * time.Millisecond,
		PollInterval:          5 * time.Second,
	})
	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- d.Run(daemonCtx) }()
	t.Cleanup(func() {
		daemonCancel()
		<-daemonDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for !srv.Hub().IsWorkerConnected(wrkOut.Worker.ID) {
		if time.Now().After(deadline) {
			t.Fatal("daemon did not connect to WS hub")
		}
		time.Sleep(25 * time.Millisecond)
	}

	var taskOut struct{ Task protocol.Task `json:"task"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Blocked Repo Open",
		"status":       "ready",
	}, &taskOut); code != http.StatusCreated {
		t.Fatalf("create task code = %d", code)
	}

	// Task should fail cleanly with a timeout error and visible Live Logs instead of hanging forever.
	var detail protocol.TaskDetail
	deadline = time.Now().Add(5 * time.Second)
	for {
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, nil, &detail)
		if detail.Task.Status == protocol.TaskStatusFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected task to fail on blocked repo config load; got status=%s", detail.Task.Status)
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !strings.Contains(detail.Task.ResultSummary, "timed out") {
		t.Fatalf("expected timeout in result_summary, got %q", detail.Task.ResultSummary)
	}

	var logsOut struct{ Logs []protocol.TaskLog `json:"logs"` }
	doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID+"/logs", loginOut.Token, nil, &logsOut)
	if len(logsOut.Logs) < 2 {
		t.Fatalf("expected claim & warning/error logs streamed to Live Logs, got %d log(s)", len(logsOut.Logs))
	}
}

func TestDaemonDynamicConcurrencyUpdateLive(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aptask.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "password1234",
	}, st)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
	})

	var loginOut struct{ Token string `json:"token"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email": "admin@example.com", "password": "password1234",
	}, &loginOut)

	var projOut struct{ Project protocol.Project `json:"project"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{
		"name":       "Parallel",
		"components": []map[string]string{{"name": "API", "slug": "api", "default_branch": "main"}},
	}, &projOut)
	comp := projOut.Project.Components[0]

	var wrkOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{
		"name":            "mac-mini",
		"max_concurrency": 1,
	}, &wrkOut)

	// Validation: invalid max_concurrency rejected with 400.
	if code := doAPI(t, http.MethodPatch, ts.URL+"/api/workers/"+wrkOut.Worker.ID, loginOut.Token, map[string]any{
		"max_concurrency": 0,
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for max_concurrency=0, got %d", code)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	t.Setenv(config.EnvConfigPathOverride, cfgPath)

	var outBuf bytes.Buffer
	if err := cli.RunLogin([]string{"--server", ts.URL, "--token", wrkOut.Token, "--worktrees-dir", wtDir}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("login: %v", err)
	}
	repoDir := initGitRepo(t)
	origWD, _ := os.Getwd()
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := cli.RunInit([]string{"--non-interactive", "--component", comp.ID, "--runner", "agy"}, strings.NewReader(""), &outBuf); err != nil {
		t.Fatalf("init: %v", err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}

	apiClient := client.New(cfg.ServerURL, cfg.WorkerToken)
	execStub := &testExecutor{
		client:     apiClient,
		executedCh: make(chan daemon.ExecutionContext, 4),
		blockOnRun: true,
		cancelled:  make(chan string, 4),
	}
	d := daemon.New(daemon.Options{
		Config:            cfg,
		Client:            apiClient,
		Worktrees:         worktree.NewManager(cfg.WorktreesDir),
		Executor:          execStub,
		HeartbeatInterval: 200 * time.Millisecond,
		PollInterval:      5 * time.Second,
	})
	daemonCtx, daemonCancel := context.WithCancel(context.Background())
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- d.Run(daemonCtx) }()
	t.Cleanup(func() {
		daemonCancel()
		<-daemonDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for !srv.Hub().IsWorkerConnected(wrkOut.Worker.ID) {
		if time.Now().After(deadline) {
			t.Fatal("daemon did not connect to WS hub")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Create 2 ready tasks while concurrency=1 -> only 1 should be claimed.
	var t1, t2 struct{ Task protocol.Task `json:"task"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id": projOut.Project.ID, "component_id": comp.ID, "title": "Task One", "status": "ready",
	}, &t1)
	doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id": projOut.Project.ID, "component_id": comp.ID, "title": "Task Two", "status": "ready",
	}, &t2)

	select {
	case <-execStub.executedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for first task")
	}
	select {
	case ec := <-execStub.executedCh:
		t.Fatalf("did not expect second task claimed while concurrency=1, got %s", ec.Task.ID)
	case <-time.After(250 * time.Millisecond):
	}

	// Bump worker max_concurrency to 2 via PATCH /api/workers/{id} -> daemon immediately claims Task #2!
	var updWrk struct{ Worker protocol.Worker `json:"worker"` }
	if code := doAPI(t, http.MethodPatch, ts.URL+"/api/workers/"+wrkOut.Worker.ID, loginOut.Token, map[string]any{
		"max_concurrency": 2,
	}, &updWrk); code != http.StatusOK || updWrk.Worker.MaxConcurrency != 2 {
		t.Fatalf("PATCH worker failed: code=%d worker=%+v", code, updWrk.Worker)
	}

	select {
	case <-execStub.executedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for daemon to claim second task after live max_concurrency increase")
	}
}
