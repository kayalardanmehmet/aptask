package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial commit")

	return repoDir
}

func TestBuildBranchNameTransliteration(t *testing.T) {
	tests := []struct {
		seq   int
		title string
		want  string
	}{
		{
			seq:   12,
			title: "Kullanıcı Giriş Çıkış Öğelerini Güncelle",
			want:  "aptask/task-12-kullanici-giris-cikis-ogelerini-guncelle",
		},
		{
			seq:   5,
			title: "İŞLEM IŞIK Şifre Sıfırlama",
			want:  "aptask/task-5-islem-isik-sifre-sifirlama",
		},
		{
			seq:   9,
			title: "Übergröße & Diseño Fix",
			want:  "aptask/task-9-ubergrosse-diseno-fix",
		},
	}
	for _, tc := range tests {
		if got := BuildBranchName(tc.seq, tc.title); got != tc.want {
			t.Fatalf("BuildBranchName(%d, %q) = %q, want %q", tc.seq, tc.title, got, tc.want)
		}
	}
}

func TestWorktreeLifecycleCopySetupResumeAndCleanup(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	wtBase := t.TempDir()

	// Create untracked files to test copy_files (root + nested).
	if err := os.WriteFile(filepath.Join(repoDir, ".env"), []byte("SECRET=42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "config", "local.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(wtBase)

	var mu sync.Mutex
	var logs []string
	logFn := func(stream, line string) {
		mu.Lock()
		logs = append(logs, stream+":"+line)
		mu.Unlock()
	}

	// 1. Fresh worktree creation + copy_files + setup_command.
	res, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "backend",
		TaskID:        "tsk_abc123",
		TaskSeq:       7,
		TaskTitle:     "Fix Auth Token Refresh!",
		BaseBranch:    "main",
		CopyFiles:     []string{".env", "config/local.json", ".env.nonexistent"},
		SetupCommand:  "echo setup-running && touch .setup_done",
		LogFn:         logFn,
	})
	if err != nil {
		t.Fatalf("EnsureWorktree failed: %v", err)
	}
	if res.Reused {
		t.Fatalf("expected Reused=false on initial creation")
	}
	if res.BranchName != "aptask/task-7-fix-auth-token-refresh" {
		t.Fatalf("unexpected branch name: %q", res.BranchName)
	}

	// Verify copied files exist in worktree.
	envBytes, err := os.ReadFile(filepath.Join(res.WorktreePath, ".env"))
	if err != nil || string(envBytes) != "SECRET=42\n" {
		t.Fatalf("expected .env copied, got err=%v content=%q", err, string(envBytes))
	}
	nestedBytes, err := os.ReadFile(filepath.Join(res.WorktreePath, "config", "local.json"))
	if err != nil || string(nestedBytes) != `{"ok":true}` {
		t.Fatalf("expected nested config/local.json copied, got err=%v content=%q", err, string(nestedBytes))
	}

	// Verify setup_command executed and streamed logs.
	if _, err := os.Stat(filepath.Join(res.WorktreePath, ".setup_done")); err != nil {
		t.Fatalf("expected .setup_done created by setup_command: %v", err)
	}
	mu.Lock()
	joinedLogs := strings.Join(logs, "\n")
	mu.Unlock()
	if !strings.Contains(joinedLogs, "stdout:setup-running") {
		t.Fatalf("expected setup stdout streamed, got logs:\n%s", joinedLogs)
	}

	// Verify .aptask/ is ignored by git in the worktree via info/exclude.
	if err := os.MkdirAll(filepath.Join(res.WorktreePath, ".aptask", "attachments"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res.WorktreePath, ".aptask", "attachments", "bug.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	statusOut, err := gitOutput(ctx, res.WorktreePath, "status", "--porcelain")
	if err != nil {
		t.Fatalf("git status failed: %v", err)
	}
	if strings.Contains(statusOut, ".aptask") {
		t.Fatalf("expected .aptask/ to be excluded from git status, got:\n%s", statusOut)
	}

	// 2. Resume path: preserve local work and do NOT re-run setup_command.
	if err := os.WriteFile(filepath.Join(res.WorktreePath, "in_progress.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:       repoDir,
		ComponentSlug:  "backend",
		TaskID:         "tsk_abc123",
		TaskSeq:        7,
		TaskTitle:      "Fix Auth Token Refresh!",
		ExistingBranch: res.BranchName,
		BaseBranch:     "main",
		SetupCommand:   "exit 1", // must not run on reuse
	})
	if err != nil {
		t.Fatalf("EnsureWorktree reuse failed: %v", err)
	}
	if !res2.Reused {
		t.Fatalf("expected Reused=true on second call")
	}
	if _, err := os.Stat(filepath.Join(res2.WorktreePath, "in_progress.txt")); err != nil {
		t.Fatalf("expected existing work preserved on reuse: %v", err)
	}

	// 3. ListWorktrees sees it.
	listed, err := mgr.ListWorktrees(ctx)
	if err != nil || len(listed) != 1 || listed[0].TaskID != "tsk_abc123" {
		t.Fatalf("unexpected ListWorktrees result: %+v err=%v", listed, err)
	}

	// 4. Cleanup removes directory, git worktree entry, and local aptask branch.
	if err := mgr.RemoveWorktree(ctx, repoDir, "backend", "tsk_abc123", res.BranchName); err != nil {
		t.Fatalf("RemoveWorktree failed: %v", err)
	}
	if _, err := os.Stat(res.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir removed, got err=%v", err)
	}
	if gitRefExists(ctx, repoDir, "refs/heads/"+res.BranchName) {
		t.Fatalf("expected local aptask branch %s to be deleted after cleanup", res.BranchName)
	}
	listedAfter, err := mgr.ListWorktrees(ctx)
	if err != nil || len(listedAfter) != 0 {
		t.Fatalf("expected 0 worktrees after cleanup, got %+v err=%v", listedAfter, err)
	}
}

func TestCopyFilesRejectsPathTraversal(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	wtBase := t.TempDir()
	mgr := NewManager(wtBase)

	_, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "web",
		TaskID:        "tsk_sec1",
		TaskSeq:       1,
		TaskTitle:     "Security check",
		BaseBranch:    "main",
		CopyFiles:     []string{"../outside.env"},
	})
	if err == nil || !strings.Contains(err.Error(), "path traversal") {
		t.Fatalf("expected path traversal error, got: %v", err)
	}
}

func TestSetupCommandFailureCleansIncompleteWorktree(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	wtBase := t.TempDir()
	mgr := NewManager(wtBase)

	res, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "mobile",
		TaskID:        "tsk_failsetup1",
		TaskSeq:       1,
		TaskTitle:     "Fix wallet UI",
		BaseBranch:    "main",
		SetupCommand:  "exit 1",
	})
	if err == nil || !strings.Contains(err.Error(), "setup command failed") {
		t.Fatalf("expected setup command failure, got err=%v", err)
	}
	if _, statErr := os.Stat(res.WorktreePath); !os.IsNotExist(statErr) {
		t.Fatalf("expected incomplete worktree %s to be cleaned up after setup failure", res.WorktreePath)
	}
	if gitRefExists(ctx, repoDir, "refs/heads/"+res.BranchName) {
		t.Fatalf("expected orphan branch %s to be removed after setup failure", res.BranchName)
	}
}

func TestBranchCollisionAutoSuffixesNewWorktree(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	wtBase := t.TempDir()
	mgr := NewManager(wtBase)

	// First task checks out aptask/task-1-fix-wallet-ui.
	first, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "mobile",
		TaskID:        "tsk_aaa111222",
		TaskSeq:       1,
		TaskTitle:     "Fix wallet UI",
		BaseBranch:    "main",
	})
	if err != nil {
		t.Fatalf("first EnsureWorktree failed: %v", err)
	}

	// Second distinct task with the same seq/title must auto-suffix instead of failing with git exit 128.
	second, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "mobile",
		TaskID:        "tsk_bbb333444",
		TaskSeq:       1,
		TaskTitle:     "Fix wallet UI",
		BaseBranch:    "main",
	})
	if err != nil {
		t.Fatalf("second EnsureWorktree failed on branch collision: %v", err)
	}
	if second.BranchName == first.BranchName {
		t.Fatalf("expected distinct suffixed branch name, both got %q", second.BranchName)
	}
	if !strings.HasSuffix(second.BranchName, "-bbb333") {
		t.Fatalf("expected branch suffix -bbb333, got %q", second.BranchName)
	}
}

func TestEnsureWorktreeStackedBranchAndFallback(t *testing.T) {
	ctx := context.Background()
	repoDir := initTempGitRepo(t)
	wtBase := t.TempDir()
	mgr := NewManager(wtBase)

	// Create parent task branch with a commit not present on main.
	parent, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repoDir,
		ComponentSlug: "backend",
		TaskID:        "tsk_parent1",
		TaskSeq:       1,
		TaskTitle:     "Add base schema",
		BaseBranch:    "main",
	})
	if err != nil {
		t.Fatalf("parent EnsureWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parent.WorktreePath, "schema.sql"), []byte("CREATE TABLE t(id INT);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := gitOutput(ctx, parent.WorktreePath, "add", "schema.sql"); err != nil {
		t.Fatalf("git add: %v (%s)", err, out)
	}
	if out, err := gitOutput(ctx, parent.WorktreePath, "commit", "-m", "add schema"); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}

	// Stacked child task branches directly off parent.BranchName and inherits schema.sql.
	child, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:           repoDir,
		ComponentSlug:      "backend",
		TaskID:             "tsk_child2",
		TaskSeq:            2,
		TaskTitle:          "Add API using schema",
		BaseBranch:         parent.BranchName,
		FallbackBaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("child EnsureWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(child.WorktreePath, "schema.sql")); err != nil {
		t.Fatalf("expected stacked worktree to inherit parent commit file schema.sql: %v", err)
	}

	// If stacked branch does not exist anywhere, FallbackBaseBranch ("main") is used cleanly.
	fallback, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:           repoDir,
		ComponentSlug:      "backend",
		TaskID:             "tsk_fallback3",
		TaskSeq:            3,
		TaskTitle:          "Fallback branch check",
		BaseBranch:         "aptask/nonexistent-parent-branch",
		FallbackBaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("fallback EnsureWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fallback.WorktreePath, "schema.sql")); !os.IsNotExist(err) {
		t.Fatalf("expected fallback worktree on main not to have schema.sql")
	}
}
