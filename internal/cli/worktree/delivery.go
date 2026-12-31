package worktree

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DeliverOptions configures automated git commit, branch push, and GitHub PR creation.
type DeliverOptions struct {
	WorktreePath    string
	BaseBranch      string
	BranchName      string
	ExistingPRURL   string
	TaskID          string
	TaskSeq         int
	TaskTitle       string
	TaskDescription string
	Summary         string
	CommitMessage   string
	AutoPR          bool
	GHBinary        string
	GitHubToken     string
	GitHubAPIBase   string
	HTTPClient      *http.Client
	LogFn           func(stream, line string)
}

// DeliverResult summarizes git & PR delivery actions taken after an AI run completes.
type DeliverResult struct {
	BranchName   string
	CommitSHA    string
	Committed    bool
	CommitsAhead int
	Pushed       bool
	PRURL        string
	PRMethod     string
}

// DeliverChanges commits any uncommitted worktree changes on the task branch, pushes safely
// to origin (never force-pushing, never touching protected branches), and optionally creates a GitHub PR.
func DeliverChanges(ctx context.Context, opts DeliverOptions) (DeliverResult, error) {
	if strings.TrimSpace(opts.WorktreePath) == "" {
		return DeliverResult{}, errors.New("worktree path is required")
	}
	baseBranch := strings.TrimSpace(opts.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}

	if err := ensureGitExclude(ctx, opts.WorktreePath); err != nil {
		logLine(opts.LogFn, "system", fmt.Sprintf("warning: could not refresh git exclude: %v", err))
	}

	// Verify active branch and enforce protected-branch guardrail.
	curBranchOut, err := gitOutput(ctx, opts.WorktreePath, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return DeliverResult{}, fmt.Errorf("detect worktree branch: %w (%s)", err, strings.TrimSpace(curBranchOut))
	}
	branchName := strings.TrimSpace(curBranchOut)
	if branchName == "" || branchName == "HEAD" {
		return DeliverResult{}, errors.New("refusing to deliver from detached HEAD")
	}
	if isProtectedBranch(branchName, baseBranch) {
		return DeliverResult{}, fmt.Errorf("guardrail blocked delivery: refusing to commit/push directly to protected branch %q", branchName)
	}

	res := DeliverResult{BranchName: branchName}

	// Stage and commit any dirty working tree changes.
	statusOut, err := gitOutput(ctx, opts.WorktreePath, "status", "--porcelain")
	if err != nil {
		return res, fmt.Errorf("git status failed: %w (%s)", err, strings.TrimSpace(statusOut))
	}
	if strings.TrimSpace(statusOut) != "" {
		if addOut, err := gitOutput(ctx, opts.WorktreePath, "add", "-A"); err != nil {
			return res, fmt.Errorf("git add -A failed: %w (%s)", err, strings.TrimSpace(addOut))
		}
		// Only commit if something is actually staged.
		if _, diffErr := gitOutput(ctx, opts.WorktreePath, "diff", "--cached", "--quiet"); diffErr != nil {
			commitMsg := strings.TrimSpace(opts.CommitMessage)
			if commitMsg == "" {
				if opts.TaskSeq > 0 {
					commitMsg = fmt.Sprintf("feat(task-#%d): %s", opts.TaskSeq, strings.TrimSpace(opts.TaskTitle))
				} else {
					commitMsg = fmt.Sprintf("feat: %s", strings.TrimSpace(opts.TaskTitle))
				}
			}
			logLine(opts.LogFn, "system", fmt.Sprintf("Committing changes: %s", commitMsg))
			if commitOut, err := gitOutput(ctx, opts.WorktreePath, "commit", "-m", commitMsg); err != nil {
				return res, fmt.Errorf("git commit failed: %w (%s)", err, strings.TrimSpace(commitOut))
			}
			res.Committed = true
		}
	}

	if shaOut, err := gitOutput(ctx, opts.WorktreePath, "rev-parse", "HEAD"); err == nil {
		res.CommitSHA = strings.TrimSpace(shaOut)
	}

	// Count commits ahead of base ref.
	baseRef := resolveBaseRef(ctx, opts.WorktreePath, baseBranch)
	if countOut, err := gitOutput(ctx, opts.WorktreePath, "rev-list", "--count", baseRef+"..HEAD"); err == nil {
		if n, parseErr := strconv.Atoi(strings.TrimSpace(countOut)); parseErr == nil {
			res.CommitsAhead = n
		}
	}

	if !res.Committed && res.CommitsAhead == 0 {
		logLine(opts.LogFn, "system", "No code changes or new commits detected on branch; skipping push and PR.")
		return res, nil
	}

	// Push to origin if remote exists (never --force).
	if !hasOriginRemote(ctx, opts.WorktreePath) {
		logLine(opts.LogFn, "system", "No 'origin' remote configured; local commits preserved on branch "+branchName)
		return res, nil
	}

	logLine(opts.LogFn, "system", fmt.Sprintf("Pushing branch %s to origin...", branchName))
	if pushOut, err := pushBranchWithRetry(ctx, opts.WorktreePath, branchName, opts.LogFn); err != nil {
		return res, fmt.Errorf("git push origin %s failed: %w (%s)", branchName, err, strings.TrimSpace(pushOut))
	}
	res.Pushed = true
	logLine(opts.LogFn, "system", fmt.Sprintf("Pushed branch %s to origin (%s)", branchName, shortSHA(res.CommitSHA)))

	// Optional GitHub PR creation.
	if opts.AutoPR {
		originURL := DetectOriginURL(ctx, opts.WorktreePath)
		prURL, method, prErr := EnsureGitHubPR(ctx, PROptions{
			WorktreePath:  opts.WorktreePath,
			RemoteURL:     originURL,
			BaseBranch:    baseBranch,
			HeadBranch:    branchName,
			Title:         buildPRTitle(opts.TaskSeq, opts.TaskTitle),
			Body:          buildPRBody(opts),
			ExistingPRURL: opts.ExistingPRURL,
			GHBinary:      opts.GHBinary,
			GitHubToken:   opts.GitHubToken,
			GitHubAPIBase: opts.GitHubAPIBase,
			HTTPClient:    opts.HTTPClient,
			LogFn:         opts.LogFn,
		})
		if prErr != nil {
			logLine(opts.LogFn, "system", fmt.Sprintf("warning: PR creation failed: %v", prErr))
		} else {
			res.PRURL = prURL
			res.PRMethod = method
		}
	}

	return res, nil
}

func isProtectedBranch(branch, baseBranch string) bool {
	b := strings.ToLower(strings.TrimSpace(branch))
	base := strings.ToLower(strings.TrimSpace(baseBranch))
	return b == "main" || b == "master" || (base != "" && b == base)
}

func pushBranchWithRetry(ctx context.Context, worktreePath, branchName string, logFn func(stream, line string)) (string, error) {
	retryDelays := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}
	var lastOut string
	var lastErr error
	for attempt := 0; attempt <= len(retryDelays); attempt++ {
		out, err := gitOutput(ctx, worktreePath, "push", "-u", "origin", branchName)
		if err == nil {
			return out, nil
		}
		lastOut, lastErr = out, err
		if attempt == len(retryDelays) || ctx.Err() != nil || !isTransientGitNetworkError(out) {
			break
		}
		wait := retryDelays[attempt]
		logLine(logFn, "system", fmt.Sprintf("Transient network error pushing branch %s; retrying in %s (%d/%d)...",
			branchName, wait, attempt+1, len(retryDelays)))
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastOut, ctx.Err()
		case <-timer.C:
		}
	}
	return lastOut, lastErr
}

func isTransientGitNetworkError(output string) bool {
	lower := strings.ToLower(output)
	for _, perm := range []string{
		"non-fast-forward",
		"rejected",
		"authentication failed",
		"permission denied",
		"repository not found",
		"could not read username",
	} {
		if strings.Contains(lower, perm) {
			return false
		}
	}
	for _, transient := range []string{
		"could not resolve host",
		"failed to connect",
		"connection reset",
		"connection timed out",
		"timed out",
		"network is unreachable",
		"temporary failure",
		"unexpected disconnect",
		"remote end hung up",
		"unable to access",
		"the requested url returned error: 502",
		"the requested url returned error: 503",
		"the requested url returned error: 504",
	} {
		if strings.Contains(lower, transient) {
			return true
		}
	}
	return false
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func buildPRTitle(seq int, title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		t = "aptask changes"
	}
	if seq > 0 {
		return fmt.Sprintf("[#%d] %s", seq, t)
	}
	return t
}

func buildPRBody(opts DeliverOptions) string {
	var sb strings.Builder
	sb.WriteString("## Summary\n\n")
	if s := strings.TrimSpace(opts.Summary); s != "" {
		sb.WriteString(s)
		sb.WriteString("\n\n")
	} else {
		sb.WriteString("Automated changes generated by aptask.\n\n")
	}

	if d := strings.TrimSpace(opts.TaskDescription); d != "" {
		sb.WriteString("## Task Description\n\n")
		sb.WriteString(d)
		sb.WriteString("\n\n")
	}

	sb.WriteString("---\n")
	if opts.TaskSeq > 0 {
		sb.WriteString(fmt.Sprintf("_Generated automatically by **aptask** for Task #%d (`%s`)._\n", opts.TaskSeq, opts.TaskID))
	} else {
		sb.WriteString(fmt.Sprintf("_Generated automatically by **aptask** (`%s`)._\n", opts.TaskID))
	}
	return sb.String()
}
