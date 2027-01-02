package worktree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"aptask/internal/protocol"
)

const excludeEntry = ".aptask/"

var nonBranchAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

// Manager manages isolated git worktrees under BaseDir (<BaseDir>/<component-slug>/task-<task-id>).
type Manager struct {
	BaseDir string
}

type EnsureOptions struct {
	RepoPath           string
	ComponentSlug      string
	TaskID             string
	TaskSeq            int
	TaskTitle          string
	ExistingBranch     string
	BaseBranch         string
	FallbackBaseBranch string
	CopyFiles          []string
	SetupCommand       string
	LogFn              func(stream, line string)
}

type EnsureResult struct {
	WorktreePath string
	BranchName   string
	Reused       bool
}

type WorktreeInfo struct {
	ComponentSlug string
	TaskID        string
	Path          string
	Branch        string
}

func NewManager(baseDir string) *Manager {
	return &Manager{BaseDir: filepath.Clean(baseDir)}
}

func (m *Manager) WorktreePath(componentSlug, taskID string) string {
	slug := sanitizeSegment(componentSlug)
	if slug == "" {
		slug = "default"
	}
	return filepath.Join(m.BaseDir, slug, "task-"+sanitizeSegment(taskID))
}

// BuildBranchName produces a clean branch name such as "aptask/task-42-fix-login-crash"
// with Latin/Turkish transliteration for readable ASCII slugs.
func BuildBranchName(seq int, title string) string {
	slug := protocol.Slugify(title, 40, "work")
	if seq > 0 {
		return fmt.Sprintf("aptask/task-%d-%s", seq, slug)
	}
	return fmt.Sprintf("aptask/task-%s", slug)
}

func sanitizeSegment(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, string(filepath.Separator), "-")
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, "..", "")
	return s
}

func logLine(fn func(stream, line string), stream, msg string) {
	if fn != nil {
		fn(stream, msg)
	}
}

// EnsureWorktree creates an isolated git worktree for a task, or reuses an existing one when resuming.
func (m *Manager) EnsureWorktree(ctx context.Context, opts EnsureOptions) (EnsureResult, error) {
	if strings.TrimSpace(opts.RepoPath) == "" {
		return EnsureResult{}, errors.New("repo path is required")
	}
	if strings.TrimSpace(opts.TaskID) == "" {
		return EnsureResult{}, errors.New("task id is required")
	}
	baseBranch := strings.TrimSpace(opts.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}

	wtPath := m.WorktreePath(opts.ComponentSlug, opts.TaskID)

	// Resume path: if the worktree already exists and is a valid git checkout, reuse it intact.
	if isValidGitWorktree(ctx, wtPath) {
		branch, _ := gitOutput(ctx, wtPath, "rev-parse", "--abbrev-ref", "HEAD")
		branch = strings.TrimSpace(branch)
		if branch == "" {
			branch = opts.ExistingBranch
		}
		if err := ensureGitExclude(ctx, wtPath); err != nil {
			logLine(opts.LogFn, "system", fmt.Sprintf("warning: failed to update git exclude: %v", err))
		}
		logLine(opts.LogFn, "system", fmt.Sprintf("Reusing existing git worktree at %s (branch: %s)", wtPath, branch))
		return EnsureResult{
			WorktreePath: wtPath,
			BranchName:   branch,
			Reused:       true,
		}, nil
	}

	// Clean any broken leftover directory before creating a fresh worktree.
	if _, err := os.Stat(wtPath); err == nil {
		if err := m.safeRemoveDir(wtPath); err != nil {
			return EnsureResult{}, fmt.Errorf("clean stale worktree dir: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return EnsureResult{}, fmt.Errorf("create worktree parent dir: %w", err)
	}

	// Fetch latest base branch from origin if origin remote exists.
	if hasOriginRemote(ctx, opts.RepoPath) {
		logLine(opts.LogFn, "system", fmt.Sprintf("Fetching origin/%s...", baseBranch))
		if out, err := gitOutput(ctx, opts.RepoPath, "fetch", "origin", baseBranch); err != nil {
			logLine(opts.LogFn, "system", fmt.Sprintf("warning: git fetch origin %s failed (%v): %s", baseBranch, err, strings.TrimSpace(out)))
		}
	}

	baseRef := resolveBaseRef(ctx, opts.RepoPath, baseBranch)
	fallbackBranch := strings.TrimSpace(opts.FallbackBaseBranch)
	if baseRef == "HEAD" && fallbackBranch != "" && fallbackBranch != baseBranch {
		logLine(opts.LogFn, "system", fmt.Sprintf("Base branch %q not found on origin or locally; falling back to %q", baseBranch, fallbackBranch))
		if hasOriginRemote(ctx, opts.RepoPath) {
			if out, err := gitOutput(ctx, opts.RepoPath, "fetch", "origin", fallbackBranch); err != nil {
				logLine(opts.LogFn, "system", fmt.Sprintf("warning: git fetch origin %s failed (%v): %s", fallbackBranch, err, strings.TrimSpace(out)))
			}
		}
		baseRef = resolveBaseRef(ctx, opts.RepoPath, fallbackBranch)
	}
	branchName := strings.TrimSpace(opts.ExistingBranch)
	if branchName == "" {
		branchName = BuildBranchName(opts.TaskSeq, opts.TaskTitle)
	}

	// Prune any stale worktree metadata before adding.
	_, _ = gitOutput(ctx, opts.RepoPath, "worktree", "prune")

	// Avoid git worktree branch-in-use errors if another active worktree already holds this branch.
	if strings.TrimSpace(opts.ExistingBranch) == "" && isBranchCheckedOutElsewhere(ctx, opts.RepoPath, branchName, wtPath) {
		suffix := shortTaskSuffix(opts.TaskID)
		candidate := branchName + "-" + suffix
		if isBranchCheckedOutElsewhere(ctx, opts.RepoPath, candidate, wtPath) {
			candidate = fmt.Sprintf("%s-%s-%d", branchName, suffix, time.Now().Unix()%10000)
		}
		logLine(opts.LogFn, "system", fmt.Sprintf("Branch %s is already checked out by another worktree; using %s instead", branchName, candidate))
		branchName = candidate
	}

	var addArgs []string
	switch {
	case gitRefExists(ctx, opts.RepoPath, "refs/heads/"+branchName):
		addArgs = []string{"worktree", "add", wtPath, branchName}
	case gitRefExists(ctx, opts.RepoPath, "refs/remotes/origin/"+branchName):
		addArgs = []string{"worktree", "add", "-b", branchName, wtPath, "origin/" + branchName}
	default:
		addArgs = []string{"worktree", "add", "-b", branchName, wtPath, baseRef}
	}

	logLine(opts.LogFn, "system", fmt.Sprintf("Creating git worktree at %s (branch: %s, base: %s)", wtPath, branchName, baseRef))
	if out, err := gitOutput(ctx, opts.RepoPath, addArgs...); err != nil {
		return EnsureResult{}, fmt.Errorf("git %s failed: %w (%s)", strings.Join(addArgs, " "), err, strings.TrimSpace(out))
	}

	if err := ensureGitExclude(ctx, wtPath); err != nil {
		logLine(opts.LogFn, "system", fmt.Sprintf("warning: failed to update git exclude: %v", err))
	}

	// Copy configured untracked/env files from the primary checkout into the worktree.
	for _, rel := range opts.CopyFiles {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		if err := copyRelativePath(opts.RepoPath, wtPath, rel); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				logLine(opts.LogFn, "system", fmt.Sprintf("warning: copy_files entry %q not found in repo; skipping", rel))
				continue
			}
			return EnsureResult{}, fmt.Errorf("copy_files %q: %w", rel, err)
		}
		logLine(opts.LogFn, "system", fmt.Sprintf("Copied %s into worktree", rel))
	}

	// Run optional post-creation setup command inside the worktree.
	if cmdStr := strings.TrimSpace(opts.SetupCommand); cmdStr != "" {
		logLine(opts.LogFn, "system", fmt.Sprintf("Running setup command: %s", cmdStr))
		if err := runSetupCommand(ctx, wtPath, cmdStr, opts.LogFn); err != nil {
			// Clean up the incomplete freshly-created worktree so retries re-run setup cleanly
			// and do not leave orphan branches locking the repo.
			cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
			if cleanErr := m.RemoveWorktreePath(cleanCtx, opts.RepoPath, wtPath, branchName); cleanErr != nil {
				logLine(opts.LogFn, "system", fmt.Sprintf("warning: failed to clean up incomplete worktree after setup error: %v", cleanErr))
			} else {
				logLine(opts.LogFn, "system", "Cleaned up incomplete worktree after setup failure")
			}
			cleanCancel()
			return EnsureResult{
				WorktreePath: wtPath,
				BranchName:   branchName,
				Reused:       false,
			}, fmt.Errorf("setup command failed: %w", err)
		}
		logLine(opts.LogFn, "system", "Setup command completed successfully")
	}

	return EnsureResult{
		WorktreePath: wtPath,
		BranchName:   branchName,
		Reused:       false,
	}, nil
}

// RemoveWorktree forcefully removes the git worktree, prunes git metadata,
// removes any leftover directory under BaseDir, and optionally deletes the local branch.
func (m *Manager) RemoveWorktree(ctx context.Context, repoPath, componentSlug, taskID, branchName string) error {
	wtPath := m.WorktreePath(componentSlug, taskID)
	return m.RemoveWorktreePath(ctx, repoPath, wtPath, branchName)
}

func (m *Manager) RemoveWorktreePath(ctx context.Context, repoPath, wtPath, branchName string) error {
	wtPath = filepath.Clean(wtPath)

	if repoPath != "" {
		_, _ = gitOutput(ctx, repoPath, "worktree", "remove", "--force", wtPath)
		_, _ = gitOutput(ctx, repoPath, "worktree", "prune")
	}

	if _, err := os.Stat(wtPath); err == nil {
		if err := m.safeRemoveDir(wtPath); err != nil {
			return fmt.Errorf("remove worktree dir %s: %w", wtPath, err)
		}
	}

	if repoPath != "" && strings.HasPrefix(branchName, "aptask/") {
		_, _ = gitOutput(ctx, repoPath, "branch", "-D", branchName)
	}

	// Clean up empty component parent directory if possible.
	parent := filepath.Dir(wtPath)
	if m.isUnderBaseDir(parent) && parent != m.BaseDir {
		_ = os.Remove(parent) // succeeds only if empty
	}
	return nil
}

// ListWorktrees scans BaseDir for active worktree directories (<slug>/task-<id>).
func (m *Manager) ListWorktrees(ctx context.Context) ([]WorktreeInfo, error) {
	compEntries, err := os.ReadDir(m.BaseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []WorktreeInfo{}, nil
		}
		return nil, err
	}

	result := make([]WorktreeInfo, 0)
	for _, ce := range compEntries {
		if !ce.IsDir() {
			continue
		}
		compSlug := ce.Name()
		compDir := filepath.Join(m.BaseDir, compSlug)
		taskEntries, err := os.ReadDir(compDir)
		if err != nil {
			continue
		}
		for _, te := range taskEntries {
			if !te.IsDir() || !strings.HasPrefix(te.Name(), "task-") {
				continue
			}
			wtPath := filepath.Join(compDir, te.Name())
			branch, _ := gitOutput(ctx, wtPath, "rev-parse", "--abbrev-ref", "HEAD")
			result = append(result, WorktreeInfo{
				ComponentSlug: compSlug,
				TaskID:        strings.TrimPrefix(te.Name(), "task-"),
				Path:          wtPath,
				Branch:        strings.TrimSpace(branch),
			})
		}
	}
	return result, nil
}

// FindWorktreeByTaskID finds an existing worktree directory for a given taskID across all component slugs.
func (m *Manager) FindWorktreeByTaskID(ctx context.Context, taskID string) (WorktreeInfo, bool) {
	list, err := m.ListWorktrees(ctx)
	if err != nil {
		return WorktreeInfo{}, false
	}
	for _, item := range list {
		if item.TaskID == taskID {
			return item, true
		}
	}
	return WorktreeInfo{}, false
}

func (m *Manager) isUnderBaseDir(target string) bool {
	base := filepath.Clean(m.BaseDir)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (m *Manager) safeRemoveDir(target string) error {
	if !m.isUnderBaseDir(target) {
		return fmt.Errorf("refusing to remove path outside worktrees dir: %s", target)
	}
	return os.RemoveAll(target)
}

func isValidGitWorktree(ctx context.Context, dir string) bool {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	out, err := gitOutput(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

func hasOriginRemote(ctx context.Context, repoPath string) bool {
	_, err := gitOutput(ctx, repoPath, "remote", "get-url", "origin")
	return err == nil
}

func isBranchCheckedOutElsewhere(ctx context.Context, repoPath, branchName, targetWtPath string) bool {
	out, err := gitOutput(ctx, repoPath, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	wantRef := "refs/heads/" + strings.TrimSpace(branchName)
	cleanTarget := filepath.Clean(targetWtPath)
	if resolved, err := filepath.EvalSymlinks(cleanTarget); err == nil {
		cleanTarget = resolved
	}

	var curPath string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "worktree "):
			curPath = filepath.Clean(strings.TrimSpace(strings.TrimPrefix(line, "worktree ")))
			if resolved, err := filepath.EvalSymlinks(curPath); err == nil {
				curPath = resolved
			}
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			if ref == wantRef && curPath != "" && curPath != cleanTarget {
				return true
			}
		case line == "":
			curPath = ""
		}
	}
	return false
}

func shortTaskSuffix(taskID string) string {
	s := strings.TrimPrefix(strings.TrimSpace(taskID), "tsk_")
	s = nonBranchAlnumRe.ReplaceAllString(strings.ToLower(s), "")
	if len(s) > 6 {
		s = s[:6]
	}
	if s == "" {
		return "retry"
	}
	return s
}

func gitRefExists(ctx context.Context, repoPath, ref string) bool {
	_, err := gitOutput(ctx, repoPath, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

func resolveBaseRef(ctx context.Context, repoPath, baseBranch string) string {
	if gitRefExists(ctx, repoPath, "refs/remotes/origin/"+baseBranch) {
		return "origin/" + baseBranch
	}
	if gitRefExists(ctx, repoPath, "refs/heads/"+baseBranch) {
		return baseBranch
	}
	return "HEAD"
}

func ensureGitExclude(ctx context.Context, worktreePath string) error {
	out, err := gitOutput(ctx, worktreePath, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	excludePath := strings.TrimSpace(out)
	if !filepath.IsAbs(excludePath) {
		excludePath = filepath.Join(worktreePath, excludePath)
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	existing, err := os.ReadFile(excludePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == excludeEntry {
			return nil
		}
	}
	f, err := os.OpenFile(excludePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	prefix := ""
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		prefix = "\n"
	}
	_, err = fmt.Fprintf(f, "%s# aptask local workspace attachments\n%s\n", prefix, excludeEntry)
	return err
}

func copyRelativePath(srcRoot, dstRoot, relPath string) error {
	if filepath.IsAbs(relPath) {
		return fmt.Errorf("absolute path not allowed: %q", relPath)
	}
	cleaned := filepath.Clean(relPath)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path traversal not allowed: %q", relPath)
	}

	srcPath := filepath.Join(srcRoot, cleaned)
	dstPath := filepath.Join(dstRoot, cleaned)

	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(srcPath, dstPath)
	}
	return copyFile(srcPath, dstPath, info.Mode())
}

func copyDir(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func runSetupCommand(ctx context.Context, dir, command string, logFn func(stream, line string)) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	var wg sync.WaitGroup
	streamPipe := func(r io.Reader, stream string) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			logLine(logFn, stream, sc.Text())
		}
	}

	wg.Add(2)
	go streamPipe(stdout, "stdout")
	go streamPipe(stderr, "stderr")

	wg.Wait()
	return cmd.Wait()
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

// DetectRepoRoot returns the top-level git directory containing dir.
func DetectRepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not inside a git repository: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// DetectOriginURL returns the git origin remote URL, if configured.
func DetectOriginURL(ctx context.Context, repoPath string) string {
	out, err := gitOutput(ctx, repoPath, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// DetectDefaultBranch inspects origin/HEAD or current branch to determine default base branch.
func DetectDefaultBranch(ctx context.Context, repoPath string) string {
	if out, err := gitOutput(ctx, repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		b := strings.TrimPrefix(strings.TrimSpace(out), "origin/")
		if b != "" {
			return b
		}
	}
	if out, err := gitOutput(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		b := strings.TrimSpace(out)
		if b != "" && b != "HEAD" {
			return b
		}
	}
	return "main"
}
