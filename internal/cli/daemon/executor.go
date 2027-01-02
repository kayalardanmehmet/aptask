package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	Client               *client.Client
	RunnerFactory        func(protocol.RunnerType) (runner.Runner, error)
	GracePeriod          time.Duration
	ReportRetryWindow    time.Duration
	ReportRetryBaseDelay time.Duration
	GHBinary             string
	GitHubToken          string
	GitHubAPIBase        string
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

	baseBranch := strings.TrimSpace(ec.BaseBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(ec.Task.BaseBranch)
	}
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
		IsResume:             isResume,
		IsRecovery:           ec.PreviousRunInterrupted,
		PreviousRunStartedAt: ec.PreviousRunStartedAt,
	})

	effectiveTier := ec.EffectiveModelTier
	resolvedModel := strings.TrimSpace(ec.Model)
	resolvedEffort := strings.ToLower(strings.TrimSpace(ec.Effort))
	if !effectiveTier.IsConcrete() && resolvedModel == "" && resolvedEffort == "" {
		// Backwards-compatible fallback when talking to an older pre-Phase-7 server.
		defTier, defSpec := protocol.DefaultWorkspaceSettings().Resolve(ec.RepoConfig.Runner, ec.Task.ModelTier)
		effectiveTier = defTier
		resolvedModel = defSpec.Model
		resolvedEffort = defSpec.Effort
	} else if !effectiveTier.IsConcrete() {
		if ec.Task.ModelTier.IsConcrete() {
			effectiveTier = ec.Task.ModelTier
		} else {
			effectiveTier = protocol.ModelTierBalanced
		}
	}

	var capturedSessionID = strings.TrimSpace(ec.Task.AISessionID)
	var capturedModel = resolvedModel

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

	onModel := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" || model == capturedModel {
			return
		}
		capturedModel = model
		if e.Client != nil {
			upCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = e.Client.UpdateTask(upCtx, ec.Task.ID, protocol.WorkerTaskUpdateRequest{
				RunID: ec.Run.ID,
				Model: &model,
			})
		}
	}

	ec.Log("system", fmt.Sprintf("Starting %s runner in %s (branch: %s, tier: %s, model: %s, effort: %s, resume: %v)",
		adapter.Name(), ec.WorktreePath, ec.BranchName, effectiveTier, resolvedModel, resolvedEffort, isResume))

	res, runErr := adapter.Run(ctx, runner.RunRequest{
		WorkDir:      ec.WorktreePath,
		Prompt:       taskPrompt,
		SystemPrompt: systemPrompt,
		SessionID:    ec.Task.AISessionID,
		Model:        resolvedModel,
		Effort:       resolvedEffort,
		ExtraArgs:    ec.RepoConfig.ExtraArgs,
		GracePeriod:  e.GracePeriod,
		TaskSeq:      ec.Task.SeqNum,
		TaskTitle:    ec.Task.Title,
		Log:          ec.Log,
		OnSessionID:  onSessionID,
		OnModel:      onModel,
	})

	finalModel := strings.TrimSpace(res.Model)
	if finalModel == "" {
		finalModel = capturedModel
	}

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
		if e.Client != nil && ((finalSessionID != "" && finalSessionID != ec.Task.AISessionID) || finalModel != "") {
			upCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req := protocol.WorkerTaskUpdateRequest{
				RunID:    ec.Run.ID,
				ExitCode: &res.ExitCode,
			}
			if finalSessionID != "" {
				req.AISessionID = &finalSessionID
			}
			if finalModel != "" {
				req.Model = &finalModel
			}
			if resolvedEffort != "" {
				req.Effort = &resolvedEffort
			}
			if effectiveTier.IsConcrete() {
				t := effectiveTier
				req.ModelTier = &t
			}
			_, _ = e.Client.UpdateTask(upCtx, ec.Task.ID, req)
		}
		return &AlreadyReportedError{Err: context.Canceled}
	}

	// 2. Timed out.
	if res.TimedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		msg := fmt.Sprintf("Execution timed out after %d minute(s). Local worktree and AI session are preserved for inspection or resumption.", ec.RepoConfig.TimeoutMinutes)
		ec.Log("stderr", msg)
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, effectiveTier, finalModel, resolvedEffort, &res.ExitCode, msg)
		return &AlreadyReportedError{Err: context.DeadlineExceeded}
	}

	// 3. Runner error / non-zero exit.
	if runErr != nil {
		msg := fmt.Sprintf("AI runner (%s) failed: %v", adapter.Name(), runErr)
		ec.Log("stderr", msg)
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, effectiveTier, finalModel, resolvedEffort, &res.ExitCode, msg)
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

		uploadedIDs := e.uploadOutcomeAttachments(ec, res.Outcome.Attachments)

		if e.Client != nil {
			st := protocol.TaskStatusNeedsInput
			req := protocol.WorkerTaskUpdateRequest{
				RunID:           ec.Run.ID,
				Status:          &st,
				ResultSummary:   &summary,
				PendingQuestion: &question,
				AIComment:       &comment,
				AttachmentIDs:   uploadedIDs,
				ExitCode:        &res.ExitCode,
				RunStatus:       "needs_input",
			}
			if finalSessionID != "" {
				req.AISessionID = &finalSessionID
			}
			if effectiveTier.IsConcrete() {
				t := effectiveTier
				req.ModelTier = &t
			}
			if finalModel != "" {
				req.Model = &finalModel
			}
			if resolvedEffort != "" {
				req.Effort = &resolvedEffort
			}
			if _, err := e.updateTaskWithRetry(ec.Task.ID, req, ec.Log); err != nil {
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
		e.reportFailure(ec.Task.ID, ec.Run.ID, finalSessionID, effectiveTier, finalModel, resolvedEffort, &res.ExitCode, msg)
		return &AlreadyReportedError{Err: delivErr}
	}

	summary := strings.TrimSpace(res.Outcome.Summary)
	if summary == "" {
		summary = "Completed task changes."
	}
	bannerSummary := strings.TrimSpace(res.Outcome.ShortSummary)
	if bannerSummary == "" {
		bannerSummary = summary
	}
	comment := buildInReviewComment(summary, deliv)
	uploadedIDs := e.uploadOutcomeAttachments(ec, res.Outcome.Attachments)

	if e.Client != nil {
		st := protocol.TaskStatusInReview
		emptyQuestion := ""
		req := protocol.WorkerTaskUpdateRequest{
			RunID:           ec.Run.ID,
			Status:          &st,
			ResultSummary:   &bannerSummary,
			PendingQuestion: &emptyQuestion,
			AIComment:       &comment,
			AttachmentIDs:   uploadedIDs,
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
		if effectiveTier.IsConcrete() {
			t := effectiveTier
			req.ModelTier = &t
		}
		if finalModel != "" {
			req.Model = &finalModel
		}
		if resolvedEffort != "" {
			req.Effort = &resolvedEffort
		}
		if _, err := e.updateTaskWithRetry(ec.Task.ID, req, ec.Log); err != nil {
			return fmt.Errorf("report in_review: %w", err)
		}
	}

	ec.Log("system", "Task transitioned to in_review.")
	return nil
}

func (e *RunnerExecutor) reportFailure(taskID, runID, sessionID string, modelTier protocol.ModelTier, model, effort string, exitCode *int, reason string) {
	if e.Client == nil {
		return
	}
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
	if modelTier.IsConcrete() {
		t := modelTier
		req.ModelTier = &t
	}
	if model != "" {
		req.Model = &model
	}
	if effort != "" {
		req.Effort = &effort
	}
	_, _ = e.updateTaskWithRetry(taskID, req, nil)
}

const (
	defaultReportRetryWindow    = 3 * time.Minute
	defaultReportRetryBaseDelay = 1 * time.Second
	maxReportRetryDelay         = 15 * time.Second
)

// updateTaskWithRetry retries transient network/5xx failures with exponential backoff
// so brief Wi-Fi/internet drops right as an AI run finishes never lose the completed result.
func (e *RunnerExecutor) updateTaskWithRetry(taskID string, req protocol.WorkerTaskUpdateRequest, logFn func(stream, content string)) (protocol.Task, error) {
	window := e.ReportRetryWindow
	if window <= 0 {
		window = defaultReportRetryWindow
	}
	delay := e.ReportRetryBaseDelay
	if delay <= 0 {
		delay = defaultReportRetryBaseDelay
	}

	deadline := time.Now().Add(window)
	var lastErr error
	for attempt := 1; ; attempt++ {
		callCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		task, err := e.Client.UpdateTask(callCtx, taskID, req)
		cancel()
		if err == nil {
			return task, nil
		}
		lastErr = err

		// Do not retry non-transient 4xx responses (e.g. 404/409/400).
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 && apiErr.StatusCode != 429 {
			return protocol.Task{}, err
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return protocol.Task{}, lastErr
		}
		wait := delay
		if wait > remaining {
			wait = remaining
		}
		if logFn != nil {
			logFn("system", fmt.Sprintf("Failed to reach server while reporting task result (attempt %d); retrying in %s...", attempt, wait.Round(time.Millisecond)))
		}
		time.Sleep(wait)
		delay *= 2
		if delay > maxReportRetryDelay {
			delay = maxReportRetryDelay
		}
	}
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

const maxAIOutputAttachments = 10

// uploadOutcomeAttachments collects files referenced in aptask-result.attachments (plus any files
// placed under <worktree>/.aptask/outputs/), validates they remain strictly inside the worktree,
// uploads them to the server, and returns their attachment IDs to link to the AI comment.
// Upload failures log a warning without failing the task to preserve backwards compatibility.
func (e *RunnerExecutor) uploadOutcomeAttachments(ec ExecutionContext, declaredPaths []string) []string {
	if e.Client == nil || strings.TrimSpace(ec.WorktreePath) == "" {
		return nil
	}

	wtAbs, err := filepath.Abs(ec.WorktreePath)
	if err != nil {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(wtAbs); err == nil {
		wtAbs = resolved
	}

	outputsDir := filepath.Join(wtAbs, ".aptask", "outputs")
	inputAttDir := filepath.Join(wtAbs, ".aptask", "attachments")

	type candidate struct {
		absPath    string
		fromOutput bool
	}
	seen := make(map[string]struct{})
	var valid []candidate

	tryAdd := func(rawPath string, fromOutput bool) {
		if len(valid) >= maxAIOutputAttachments {
			return
		}
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(wtAbs, filepath.FromSlash(p))
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}

		// Strictly enforce worktree sandbox (no path traversal outside worktree).
		rel, err := filepath.Rel(wtAbs, abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			ec.Log("stderr", fmt.Sprintf("warning: ignoring AI attachment outside worktree: %s", rawPath))
			return
		}

		// Never re-upload user input attachments synced into .aptask/attachments/.
		if inRel, err := filepath.Rel(inputAttDir, abs); err == nil && inRel != ".." && !strings.HasPrefix(inRel, ".."+string(os.PathSeparator)) {
			return
		}

		if _, dup := seen[abs]; dup {
			return
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() || info.Size() == 0 {
			if !fromOutput {
				ec.Log("stderr", fmt.Sprintf("warning: AI attachment not found or empty: %s", rawPath))
			}
			return
		}
		seen[abs] = struct{}{}
		valid = append(valid, candidate{absPath: abs, fromOutput: fromOutput})
	}

	for _, p := range declaredPaths {
		tryAdd(p, false)
	}

	if entries, err := os.ReadDir(outputsDir); err == nil && len(entries) > 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			tryAdd(filepath.Join(outputsDir, name), true)
		}
	}

	if len(valid) == 0 {
		return nil
	}

	var uploadedIDs []string
	var uploadedOutputFiles []string
	for _, c := range valid {
		upCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		atts, upErr := e.Client.UploadTaskAttachments(upCtx, ec.Task.ID, []string{c.absPath})
		cancel()
		if upErr != nil {
			ec.Log("stderr", fmt.Sprintf("warning: failed to upload AI attachment %s: %v", filepath.Base(c.absPath), upErr))
			continue
		}
		for _, a := range atts {
			if a.ID != "" {
				uploadedIDs = append(uploadedIDs, a.ID)
			}
		}
		if c.fromOutput {
			uploadedOutputFiles = append(uploadedOutputFiles, c.absPath)
		}
	}

	// Clean up consumed .aptask/outputs/ files so subsequent resume turns do not re-upload them.
	for _, p := range uploadedOutputFiles {
		_ = os.Remove(p)
	}

	if len(uploadedIDs) > 0 {
		ec.Log("system", fmt.Sprintf("Uploaded %d AI output attachment(s) to task.", len(uploadedIDs)))
	}
	return uploadedIDs
}
