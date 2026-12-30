package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aptask/internal/protocol"
)

func initAttTestRepo(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func TestSyncAttachmentsIdempotentAndGitExcluded(t *testing.T) {
	ctx := context.Background()
	repo := initAttTestRepo(t)
	mgr := NewManager(t.TempDir())

	wtRes, err := mgr.EnsureWorktree(ctx, EnsureOptions{
		RepoPath:      repo,
		ComponentSlug: "web",
		TaskID:        "tsk_attach1",
		TaskSeq:       7,
		TaskTitle:     "Fix header overlap",
		BaseBranch:    "main",
	})
	if err != nil {
		t.Fatalf("EnsureWorktree: %v", err)
	}

	att1 := protocol.TaskAttachment{
		ID:        "att_11223344",
		TaskID:    "tsk_attach1",
		FileName:  "../../weird/Bug Screen.PNG",
		MimeType:  "image/png",
		SizeBytes: 12,
	}
	att2 := protocol.TaskAttachment{
		ID:        "att_55667788",
		TaskID:    "tsk_attach1",
		FileName:  "error.log",
		MimeType:  "text/plain",
		SizeBytes: 10,
	}

	downloads := 0
	downloader := func(_ context.Context, id, destPath string) error {
		downloads++
		if id == att1.ID {
			return os.WriteFile(destPath, []byte("123456789012"), 0o644)
		}
		return os.WriteFile(destPath, []byte("0123456789"), 0o644)
	}

	// First sync downloads both files.
	synced, err := SyncAttachments(ctx, wtRes.WorktreePath, []protocol.TaskAttachment{att1, att2}, downloader, nil)
	if err != nil {
		t.Fatalf("SyncAttachments(1): %v", err)
	}
	if len(synced) != 2 || downloads != 2 {
		t.Fatalf("expected 2 synced / 2 downloads, got %d / %d", len(synced), downloads)
	}
	if !strings.HasPrefix(synced[0].RelPath, ".aptask/attachments/01-") || !strings.HasSuffix(synced[0].RelPath, ".png") {
		t.Fatalf("unexpected sanitized rel path: %q", synced[0].RelPath)
	}

	// Git status must NOT show .aptask/attachments files as untracked!
	statusOut, err := gitOutput(ctx, wtRes.WorktreePath, "status", "--porcelain")
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.TrimSpace(statusOut) != "" {
		t.Fatalf("expected clean git status with .aptask excluded, got:\n%s", statusOut)
	}

	// Second sync (resume) with same files must reuse cache (0 new downloads).
	synced2, err := SyncAttachments(ctx, wtRes.WorktreePath, []protocol.TaskAttachment{att1, att2}, downloader, nil)
	if err != nil {
		t.Fatalf("SyncAttachments(2): %v", err)
	}
	if len(synced2) != 2 || downloads != 2 {
		t.Fatalf("expected cached reuse with 0 new downloads, got downloads=%d", downloads)
	}

	// Third sync with att2 removed must prune stale file from .aptask/attachments/.
	staleAbs := synced[1].AbsPath
	synced3, err := SyncAttachments(ctx, wtRes.WorktreePath, []protocol.TaskAttachment{att1}, downloader, nil)
	if err != nil {
		t.Fatalf("SyncAttachments(3): %v", err)
	}
	if len(synced3) != 1 {
		t.Fatalf("expected 1 remaining attachment, got %d", len(synced3))
	}
	if _, err := os.Stat(staleAbs); !os.IsNotExist(err) {
		t.Fatalf("expected stale attachment %s to be pruned", filepath.Base(staleAbs))
	}
}
