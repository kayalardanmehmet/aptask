package daemon_test

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aptask/internal/cli/client"
	"aptask/internal/cli/config"
	"aptask/internal/cli/daemon"
	"aptask/internal/cli/runner"
	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/store"
)

type captureRunner struct {
	mu           sync.Mutex
	capturedReqs []runner.RunRequest
	capturedFiles map[string][]byte
}

func (c *captureRunner) Name() protocol.RunnerType { return protocol.RunnerAntigravity }

func (c *captureRunner) AttachCommand(workDir, sessionID string, extraArgs []string) (*exec.Cmd, error) {
	return exec.Command("true"), nil
}

func (c *captureRunner) Run(_ context.Context, req runner.RunRequest) (runner.RunResult, error) {
	attDir := filepath.Join(req.WorkDir, ".aptask", "attachments")
	files := make(map[string][]byte)
	if entries, err := os.ReadDir(attDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				b, _ := os.ReadFile(filepath.Join(attDir, e.Name()))
				files[e.Name()] = b
			}
		}
	}

	// Make a small code change so DeliverChanges commits without committing .aptask/attachments/.
	_ = os.WriteFile(filepath.Join(req.WorkDir, "fix.txt"), []byte("fixed from screenshot\n"), 0o644)

	c.mu.Lock()
	c.capturedReqs = append(c.capturedReqs, req)
	c.capturedFiles = files
	c.mu.Unlock()

	return runner.RunResult{
		SessionID: "conv_att_e2e",
		ExitCode:  0,
		Outcome: runner.ParsedOutcome{
			Status:        runner.OutcomeCompleted,
			Summary:       "Inspected attachment and fixed layout.",
			CommitMessage: "fix: resolve layout issue from screenshot",
			Structured:    true,
		},
	}, nil
}

func TestPhase5DaemonAttachmentSyncEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "e2e-att.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := server.New(server.Config{
		DBPath:        dbPath,
		UploadsDir:    filepath.Join(tmp, "uploads"),
		AdminEmail:    "admin@example.com",
		AdminName:     "Admin",
		AdminPassword: "supersecretpassword",
	}, st)
	t.Cleanup(srv.Shutdown)
	if err := srv.BootstrapAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapAdmin: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Login & create project/component/worker.
	var loginOut struct{ Token string `json:"token"` }
	if code := doAPI(t, http.MethodPost, ts.URL+"/api/auth/login", "", map[string]string{
		"email":    "admin@example.com",
		"password": "supersecretpassword",
	}, &loginOut); code != http.StatusOK {
		t.Fatalf("login failed: %d", code)
	}

	var projOut struct{ Project protocol.Project `json:"project"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/projects", loginOut.Token, map[string]any{"name": "VisualApp"}, &projOut)
	comp := projOut.Project.Components[0]

	var workerOut struct {
		Worker protocol.Worker `json:"worker"`
		Token  string          `json:"token"`
	}
	doAPI(t, http.MethodPost, ts.URL+"/api/workers", loginOut.Token, map[string]any{"name": "AttachWorker"}, &workerOut)

	repoDir := initGitRepo(t)
	if err := config.SaveRepoConfig(repoDir, protocol.RepoBindingConfig{
		ComponentID:    comp.ID,
		Runner:         protocol.RunnerAntigravity,
		BaseBranch:     "main",
		AutoPR:         false,
		TimeoutMinutes: 5,
	}); err != nil {
		t.Fatalf("SaveRepoConfig: %v", err)
	}

	apiClient := client.New(ts.URL, workerOut.Token)
	if _, err := apiClient.UpsertBinding(context.Background(), client.UpsertBindingRequest{
		ComponentID: comp.ID,
		RunnerType:  protocol.RunnerAntigravity,
		LocalPath:   repoDir,
	}); err != nil {
		t.Fatalf("UpsertBinding: %v", err)
	}

	// Create task in backlog, upload a PNG screenshot, then promote to ready (race-free flow).
	var taskOut struct{ Task protocol.Task `json:"task"` }
	doAPI(t, http.MethodPost, ts.URL+"/api/tasks", loginOut.Token, map[string]any{
		"project_id":   projOut.Project.ID,
		"component_id": comp.ID,
		"title":        "Fix misaligned badge",
		"description":  "See attached screenshot.",
		"status":       "backlog",
	}, &taskOut)

	pngBytes := []byte{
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
	var mbuf bytes.Buffer
	mw := multipart.NewWriter(&mbuf)
	part, err := mw.CreateFormFile("file", "badge-bug.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(pngBytes)
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/tasks/"+taskOut.Task.ID+"/attachments", &mbuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+loginOut.Token)
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil || upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload attachment failed: err=%v status=%v", err, upResp)
	}
	upResp.Body.Close()

	// Start daemon with capturing fake runner.
	capRunner := &captureRunner{}
	runnerExec := daemon.NewRunnerExecutor(apiClient)
	runnerExec.RunnerFactory = func(protocol.RunnerType) (runner.Runner, error) {
		return capRunner, nil
	}

	cfg := config.GlobalConfig{
		ServerURL:    ts.URL,
		WorkerToken:  workerOut.Token,
		WorktreesDir: filepath.Join(tmp, "worktrees"),
		Repos: []config.LocalRepoBinding{{
			ComponentID:   comp.ID,
			ComponentSlug: comp.Slug,
			LocalPath:     repoDir,
		}},
	}
	d := daemon.New(daemon.Options{
		Config:            cfg,
		Client:            apiClient,
		Executor:          runnerExec,
		HeartbeatInterval: 200 * time.Millisecond,
		PollInterval:      200 * time.Millisecond,
	})
	dCtx, dCancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- d.Run(dCtx) }()
	t.Cleanup(func() {
		dCancel()
		<-doneCh
	})

	// Promote task to ready so daemon claims and runs it.
	doAPI(t, http.MethodPatch, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, map[string]any{
		"status": "ready",
	}, nil)

	deadline := time.Now().Add(10 * time.Second)
	var detail protocol.TaskDetail
	for {
		doAPI(t, http.MethodGet, ts.URL+"/api/tasks/"+taskOut.Task.ID, loginOut.Token, nil, &detail)
		if detail.Task.Status == protocol.TaskStatusInReview {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never reached in_review; status=%s", detail.Task.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}

	capRunner.mu.Lock()
	defer capRunner.mu.Unlock()
	if len(capRunner.capturedReqs) != 1 {
		t.Fatalf("expected 1 runner invocation, got %d", len(capRunner.capturedReqs))
	}
	if len(capRunner.capturedFiles) != 1 {
		t.Fatalf("expected 1 synced attachment file in .aptask/attachments/, got %d", len(capRunner.capturedFiles))
	}
	var syncedName string
	for name, content := range capRunner.capturedFiles {
		syncedName = name
		if !bytes.Equal(content, pngBytes) {
			t.Fatalf("synced PNG bytes mismatch for %s", name)
		}
	}
	expectedPromptPath := fmt.Sprintf(".aptask/attachments/%s", syncedName)
	if !strings.Contains(capRunner.capturedReqs[0].Prompt, expectedPromptPath) {
		t.Fatalf("expected prompt to reference %q; prompt:\n%s", expectedPromptPath, capRunner.capturedReqs[0].Prompt)
	}

	// Verify .aptask/attachments/ was NOT committed to git!
	showCmd := exec.Command("git", "show", "--stat", "--name-only", "HEAD")
	showCmd.Dir = capRunner.capturedReqs[0].WorkDir
	out, err := showCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git show failed: %v\n%s", err, string(out))
	}
	if strings.Contains(string(out), ".aptask") || !strings.Contains(string(out), "fix.txt") {
		t.Fatalf("unexpected committed files:\n%s", string(out))
	}
}
