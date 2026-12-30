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
