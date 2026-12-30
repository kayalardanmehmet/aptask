package worktree_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aptask/internal/cli/worktree"
	"aptask/internal/protocol"
)

func runGit(t *testing.T, dir string, args ...string) string {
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
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestParseGitHubRepo(t *testing.T) {
	cases := []struct {
		url   string
		owner string
		repo  string
		ok    bool
	}{
		{"https://github.com/octocat/hello-world.git", "octocat", "hello-world", true},
		{"https://github.com/octocat/hello-world", "octocat", "hello-world", true},
		{"git@github.com:octocat/hello-world.git", "octocat", "hello-world", true},
		{"ssh://git@github.com/octocat/hello-world.git", "octocat", "hello-world", true},
		{"https://gitlab.com/octocat/hello-world.git", "", "", false},
		{"/tmp/local-bare.git", "", "", false},
	}

	for _, tc := range cases {
		owner, repo, ok := worktree.ParseGitHubRepo(tc.url)
		if ok != tc.ok || owner != tc.owner || repo != tc.repo {
			t.Errorf("ParseGitHubRepo(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.url, owner, repo, ok, tc.owner, tc.repo, tc.ok)
		}
	}
}

func TestDeliverChangesCommitPushAndGuardrail(t *testing.T) {
	ctx := context.Background()

	// Create bare origin remote and local clone.
	bareDir := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, filepath.Dir(bareDir), "init", "--bare", "-b", "main", bareDir)

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.name", "Dev")
	runGit(t, repoDir, "config", "user.email", "dev@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", "README.md")
	runGit(t, repoDir, "commit", "-m", "initial commit")
	runGit(t, repoDir, "remote", "add", "origin", bareDir)
	runGit(t, repoDir, "push", "-u", "origin", "main")

	// Provision isolated worktree.
	mgr := worktree.NewManager(filepath.Join(t.TempDir(), "worktrees"))
	wtRes, err := mgr.EnsureWorktree(ctx, worktree.EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "api",
		TaskID:        "tsk_100",
		TaskSeq:       10,
		TaskTitle:     "Add metrics endpoint",
		BaseBranch:    "main",
	})
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}

	// Write a tracked code change + excluded .aptask/session.json.
	if err := os.WriteFile(filepath.Join(wtRes.WorktreePath, "metrics.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := worktree.SaveSessionMetadata(wtRes.WorktreePath, worktree.SessionMetadata{
		TaskID:      "tsk_100",
		Runner:      protocol.RunnerAntigravity,
		AISessionID: "conv_100",
		BranchName:  wtRes.BranchName,
	}); err != nil {
		t.Fatal(err)
	}

	deliv, err := worktree.DeliverChanges(ctx, worktree.DeliverOptions{
		WorktreePath:  wtRes.WorktreePath,
		BaseBranch:    "main",
		BranchName:    wtRes.BranchName,
		TaskID:        "tsk_100",
		TaskSeq:       10,
		TaskTitle:     "Add metrics endpoint",
		Summary:       "Added metrics.go",
		CommitMessage: "feat: add metrics endpoint",
		AutoPR:        false,
	})
	if err != nil {
		t.Fatalf("DeliverChanges: %v", err)
	}
	if !deliv.Committed || !deliv.Pushed || deliv.CommitSHA == "" {
		t.Fatalf("expected committed+pushed delivery, got %+v", deliv)
	}

	// Verify branch exists in bare remote and .aptask/session.json was NOT committed.
	filesInCommit := runGit(t, bareDir, "ls-tree", "-r", "--name-only", wtRes.BranchName)
	if !strings.Contains(filesInCommit, "metrics.go") {
		t.Fatalf("expected metrics.go pushed to bare remote; tree:\n%s", filesInCommit)
	}
	if strings.Contains(filesInCommit, ".aptask") {
		t.Fatalf(".aptask/ should never be committed to git; tree:\n%s", filesInCommit)
	}

	// Verify guardrail refuses to deliver from main branch.
	_, err = worktree.DeliverChanges(ctx, worktree.DeliverOptions{
		WorktreePath: repoDir,
		BaseBranch:   "main",
		BranchName:   "main",
	})
	if err == nil || !strings.Contains(err.Error(), "guardrail") {
		t.Fatalf("expected protected branch guardrail error, got %v", err)
	}
}

func TestEnsureGitHubPRThreeTiers(t *testing.T) {
	ctx := context.Background()

	// 0. Reuse existing PR URL without external calls.
	u, method, err := worktree.EnsureGitHubPR(ctx, worktree.PROptions{
		RemoteURL:     "git@github.com:acme/app.git",
		BaseBranch:    "main",
		HeadBranch:    "aptask/task-1-demo",
		ExistingPRURL: "https://github.com/acme/app/pull/42",
	})
	if err != nil || method != "existing" || u != "https://github.com/acme/app/pull/42" {
		t.Fatalf("existing PR reuse failed: url=%q method=%q err=%v", u, method, err)
	}

	// 1. Tier 1: mock `gh` CLI.
	if runtime.GOOS != "windows" {
		fakeGH := filepath.Join(t.TempDir(), "gh")
		script := `#!/bin/sh
if [ "$1" = "pr" ] && [ "$2" = "view" ]; then
  exit 1
fi
if [ "$1" = "pr" ] && [ "$2" = "create" ]; then
  echo "https://github.com/acme/app/pull/77"
  exit 0
fi
exit 1
`
		if err := os.WriteFile(fakeGH, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		u, method, err = worktree.EnsureGitHubPR(ctx, worktree.PROptions{
			WorktreePath: t.TempDir(),
			RemoteURL:    "https://github.com/acme/app.git",
			BaseBranch:   "main",
			HeadBranch:   "aptask/task-2-gh",
			Title:        "[#2] Test GH",
			Body:         "Summary",
			GHBinary:     fakeGH,
		})
		if err != nil || method != "gh" || u != "https://github.com/acme/app/pull/77" {
			t.Fatalf("gh CLI tier failed: url=%q method=%q err=%v", u, method, err)
		}
	}

	// 2. Tier 2: GitHub REST API via httptest server.
	created := false
	ghAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-pat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls" {
			if !created {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]string{{"html_url": "https://github.com/acme/app/pull/88"}})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls" {
			created = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"html_url": "https://github.com/acme/app/pull/88"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ghAPI.Close()

	u, method, err = worktree.EnsureGitHubPR(ctx, worktree.PROptions{
		RemoteURL:     "git@github.com:acme/app.git",
		BaseBranch:    "main",
		HeadBranch:    "aptask/task-3-api",
		Title:         "[#3] Test API",
		Body:          "API body",
		GHBinary:      "nonexistent-gh-binary-xyz",
		GitHubToken:   "test-pat",
		GitHubAPIBase: ghAPI.URL,
	})
	if err != nil || method != "github-api" || u != "https://github.com/acme/app/pull/88" {
		t.Fatalf("github api create failed: url=%q method=%q err=%v", u, method, err)
	}

	// Second call finds existing PR via REST API.
	u, method, err = worktree.EnsureGitHubPR(ctx, worktree.PROptions{
		RemoteURL:     "git@github.com:acme/app.git",
		BaseBranch:    "main",
		HeadBranch:    "aptask/task-3-api",
		GHBinary:      "nonexistent-gh-binary-xyz",
		GitHubToken:   "test-pat",
		GitHubAPIBase: ghAPI.URL,
	})
	if err != nil || method != "github-api-existing" || u != "https://github.com/acme/app/pull/88" {
		t.Fatalf("github api existing check failed: url=%q method=%q err=%v", u, method, err)
	}

	// 3. Tier 3: Compare URL fallback when neither gh nor token is present.
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	u, method, err = worktree.EnsureGitHubPR(ctx, worktree.PROptions{
		RemoteURL:  "https://github.com/acme/app.git",
		BaseBranch: "main",
		HeadBranch: "aptask/task-4-fallback",
		GHBinary:   "nonexistent-gh-binary-xyz",
	})
	wantCompare := "https://github.com/acme/app/compare/main...aptask/task-4-fallback?expand=1"
	if err != nil || method != "compare-url" || u != wantCompare {
		t.Fatalf("compare fallback failed: url=%q method=%q err=%v", u, method, err)
	}
}
