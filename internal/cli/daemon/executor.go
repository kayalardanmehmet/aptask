package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"aptask/internal/cli/client"
	"aptask/internal/cli/runner"
	"aptask/internal/cli/worktree"
	"aptask/internal/protocol"
)

// AlreadyReportedError indicates the executor has already reported the terminal task state
// to the server (with exit_code / ai_session_id), so the daemon should not overwrite it.
type AlreadyReportedError struct {
	Err error
}

func (e *AlreadyReportedError) Error() string {
	if e.Err == nil {
		return "task failed"
	}
	return e.Err.Error()
}

func (e *AlreadyReportedError) Unwrap() error {
	return e.Err
}

// RunnerExecutor runs claimed tasks using the configured AI CLI adapter (agy or claude),
// streams structured logs, persists session IDs early, and delivers commits & GitHub PRs.
type RunnerExecutor struct {
	Client        *client.Client
	RunnerFactory func(protocol.RunnerType) (runner.Runner, error)
	GracePeriod   time.Duration
	GHBinary      string
	GitHubToken   string
	GitHubAPIBase string
}

func NewRunnerExecutor(apiClient *client.Client) *RunnerExecutor {
	return &RunnerExecutor{
		Client: apiClient,
		RunnerFactory: func(rt protocol.RunnerType) (runner.Runner, error) {
			return runner.New(rt)
		},
	}
}

func (e *RunnerExecutor) Execute(ctx context.Context, ec ExecutionContext) error {
	factory := e.RunnerFactory
	if factory == nil {
		factory = func(rt protocol.RunnerType) (runner.Runner, error) {
			return runner.New(rt)
		}
	}

	adapter, err := factory(ec.RepoConfig.Runner)
	if err != nil {
		return err
	}

	baseBranch := strings.TrimSpace(ec.RepoConfig.BaseBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(ec.Component.DefaultBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}

	sessionMeta := worktree.SessionMetadata{
		TaskID:      ec.Task.ID,
		TaskSeq:     ec.Task.SeqNum,
		TaskTitle:   ec.Task.Title,
		ComponentID: ec.Task.ComponentID,
		Runner:      ec.RepoConfig.Runner,
		AISessionID: ec.Task.AISessionID,
		BranchName:  ec.BranchName,
	}
	_ = worktree.SaveSessionMetadata(ec.WorktreePath, sessionMeta)

	var attachmentPaths []string
	if len(ec.Attachments) > 0 {
		var dl worktree.AttachmentDownloader
		if e.Client != nil {
			dl = e.Client.DownloadAttachment
		}
		synced, syncErr := worktree.SyncAttachments(ctx, ec.WorktreePath, ec.Attachments, dl, ec.Log)
		if syncErr != nil {
			ec.Log("stderr", fmt.Sprintf("warning: attachment sync error: %v", syncErr))
		}
		for _, item := range synced {
			attachmentPaths = append(attachmentPaths, item.RelPath)
		}
	}

	isResume := strings.TrimSpace(ec.Task.AISessionID) != ""
	systemPrompt := runner.BuildSystemPrompt(ec.WorktreePath, baseBranch, ec.BranchName)
	taskPrompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task:            ec.Task,
		Component:       ec.Component,
		Comments:        ec.Comments,
		AttachmentPaths: attachmentPaths,
		WorktreePath:    ec.WorktreePath,
		BaseBranch:      baseBranch,
		BranchName:      ec.BranchName,
		IsResume:        isResume,
	})

	var capturedSessionID = strings.TrimSpace(ec.Task.AISessionID)
	onSessionID := func(sid string) {
		sid = strings.TrimSpace(sid)
		if sid == "" || sid == capturedSessionID {
			return
		}
		capturedSessionID = sid
		sessionMeta.AISessionID = sid
		_ = worktree.SaveSessionMetadata(ec.WorktreePath, sessionMeta)

		if e.Client != nil {
			upCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = e.Client.UpdateTask(upCtx, ec.Task.ID, protocol.WorkerTaskUpdateRequest{
				RunID:       ec.Run.ID,
				AISessionID: &sid,
			})
		}
	}

	ec.Log("system", fmt.Sprintf("Starting %s runner in %s (branch: %s, resume: %v)",
		adapter.Name(), ec.WorktreePath, ec.BranchName, isResume))

	res, runErr := adapter.Run(ctx, runner.RunRequest{
		WorkDir:      ec.WorktreePath,
		Prompt:       taskPrompt,
		SystemPrompt: systemPrompt,
		SessionID:    ec.Task.AISessionID,
		Model:        ec.RepoConfig.Model,
		ExtraArgs:    ec.RepoConfig.ExtraArgs,
		GracePeriod:  e.GracePeriod,
		TaskSeq:      ec.Task.SeqNum,
		TaskTitle:    ec.Task.Title,
		Log:          ec.Log,
		OnSessionID:  onSessionID,
	})

	finalSessionID := strings.TrimSpace(res.SessionID)
	if finalSessionID == "" {
		finalSessionID = capturedSessionID
	}
	if finalSessionID != "" {
		sessionMeta.AISessionID = finalSessionID
		_ = worktree.SaveSessionMetadata(ec.WorktreePath, sessionMeta)
	}

	// 1. Cancelled remotely (`task.cancel`) or daemon shutdown.
	if res.Cancelled || errors.Is(ctx.Err(), context.Canceled) {
		ec.Log("system", "Task execution cancelled; worktree and AI session preserved.")
		if e.Client != nil && finalSessionID != "" && finalSessionID != ec.Task.AISessionID {
			upCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = e.Client.UpdateTask(upCtx, ec.Task.ID, protocol.WorkerTaskUpdateRequest{
				RunID:       ec.Run.ID,
				AISessionID: &finalSessionID,
				ExitCode:    &res.ExitCode,
			})
		}
		return &AlreadyReportedError{Err: context.Canceled}
	}

	// 2. Timed out.
	if res.TimedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		msg := fmt.Sprintf("Execution timed out after %d minute(s). Local worktree and AI session are preserved for inspection or resumption.", ec.RepoConfig.TimeoutMinutes)
		ec.Log("stderr", msg)
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, &res.ExitCode, msg)
		return &AlreadyReportedError{Err: context.DeadlineExceeded}
	}

	// 3. Runner error / non-zero exit.
	if runErr != nil {
		msg := fmt.Sprintf("AI runner (%s) failed: %v", adapter.Name(), runErr)
		ec.Log("stderr", msg)
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, &res.ExitCode, msg)
		return &AlreadyReportedError{Err: runErr}
	}

	// 4. AI asked for clarification -> transition to needs_input.
	if res.Outcome.Status == runner.OutcomeNeedsInput {
		question := strings.TrimSpace(res.Outcome.Question)
		summary := strings.TrimSpace(res.Outcome.Summary)
		if summary == "" {
			summary = "AI agent requested clarification."
		}
		comment := buildNeedsInputComment(question, summary)
		ec.Log("system", "AI agent requested input; transitioning task to needs_input.")

		if e.Client != nil {
			upCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			st := protocol.TaskStatusNeedsInput
			req := protocol.WorkerTaskUpdateRequest{
				RunID:           ec.Run.ID,
				Status:          &st,
				ResultSummary:   &summary,
				PendingQuestion: &question,
				AIComment:       &comment,
				ExitCode:        &res.ExitCode,
				RunStatus:       "needs_input",
			}
			if finalSessionID != "" {
				req.AISessionID = &finalSessionID
			}
			if _, err := e.Client.UpdateTask(upCtx, ec.Task.ID, req); err != nil {
				return fmt.Errorf("report needs_input: %w", err)
			}
		}
		return nil
	}

	// 5. Completed -> commit, push branch, optionally create GitHub PR, transition to in_review.
	deliv, delivErr := worktree.DeliverChanges(ctx, worktree.DeliverOptions{
		WorktreePath:    ec.WorktreePath,
		BaseBranch:      baseBranch,
		BranchName:      ec.BranchName,
		ExistingPRURL:   ec.Task.PRURL,
		TaskID:          ec.Task.ID,
		TaskSeq:         ec.Task.SeqNum,
		TaskTitle:       ec.Task.Title,
		TaskDescription: ec.Task.Description,
		Summary:         res.Outcome.Summary,
		CommitMessage:   res.Outcome.CommitMessage,
		AutoPR:          ec.RepoConfig.AutoPR,
		GHBinary:        e.GHBinary,
		GitHubToken:     e.GitHubToken,
		GitHubAPIBase:   e.GitHubAPIBase,
		LogFn:           ec.Log,
	})
	if delivErr != nil {
		msg := fmt.Sprintf("AI run succeeded, but git delivery failed: %v", delivErr)
		ec.Log("stderr", msg)
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, &res.ExitCode, msg)
		return &AlreadyReportedError{Err: delivErr}
	}

	summary := strings.TrimSpace(res.Outcome.Summary)
	if summary == "" {
		summary = "Completed task changes."
	}
	comment := buildInReviewComment(summary, deliv)

	if e.Client != nil {
		upCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		st := protocol.TaskStatusInReview
		emptyQuestion := ""
		req := protocol.WorkerTaskUpdateRequest{
			RunID:           ec.Run.ID,
			Status:          &st,
			ResultSummary:   &summary,
			PendingQuestion: &emptyQuestion,
			AIComment:       &comment,
			ExitCode:        &res.ExitCode,
			RunStatus:       "completed",
		}
		if deliv.BranchName != "" {
			req.BranchName = &deliv.BranchName
		}
		if deliv.PRURL != "" {
			req.PRURL = &deliv.PRURL
		}
		if finalSessionID != "" {
			req.AISessionID = &finalSessionID
		}
		if _, err := e.Client.UpdateTask(upCtx, ec.Task.ID, req); err != nil {
			return fmt.Errorf("report in_review: %w", err)
		}
	}

	ec.Log("system", "Task transitioned to in_review.")
	return nil
}

func (e *RunnerExecutor) reportFailure(taskID, runID, sessionID string, exitCode *int, reason string) {
	if e.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := protocol.TaskStatusFailed
	req := protocol.WorkerTaskUpdateRequest{
		RunID:         runID,
		Status:        &st,
		ResultSummary: &reason,
		ExitCode:      exitCode,
		RunStatus:     "failed",
	}
	if sessionID != "" {
		req.AISessionID = &sessionID
	}
	_, _ = e.Client.UpdateTask(ctx, taskID, req)
}

func buildNeedsInputComment(question, summary string) string {
	var sb strings.Builder
	sb.WriteString("**Needs Input**\n\n")
	sb.WriteString(question)
	if summary != "" && summary != question && summary != "AI agent requested clarification." {
		sb.WriteString("\n\n---\n")
		sb.WriteString(summary)
	}
	return sb.String()
}

func buildInReviewComment(summary string, deliv worktree.DeliverResult) string {
	var sb strings.Builder
	sb.WriteString(summary)
	var meta []string
	if deliv.BranchName != "" {
		meta = append(meta, fmt.Sprintf("**Branch:** `%s`", deliv.BranchName))
	}
	if deliv.PRURL != "" {
		meta = append(meta, fmt.Sprintf("**PR:** %s", deliv.PRURL))
	}
	if len(meta) > 0 {
		sb.WriteString("\n\n")
		sb.WriteString(strings.Join(meta, " • "))
	}
	return sb.String()
}
