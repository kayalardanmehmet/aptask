package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"aptask/internal/cli/runner"
	"aptask/internal/protocol"
)

func writeExecutableScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-cli.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return path
}

func TestBuildPromptsAndParseOutcome(t *testing.T) {
	sys := runner.BuildSystemPrompt("/tmp/wt/task-1", "main", "aptask/task-1-fix")
	if !strings.Contains(sys, "git push --force") || !strings.Contains(sys, "aptask-result") || !strings.Contains(sys, "short_summary") || !strings.Contains(sys, "brief 1-2 sentence plain-text question") || !strings.Contains(sys, "same language used by the user") {
		t.Fatalf("system prompt missing guardrails, short_summary/question rules, language rule, or result block instructions:\n%s", sys)
	}

	initPrompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task: protocol.Task{
			ID:          "tsk_1",
			SeqNum:      7,
			Title:       "Fix checkout crash",
			Description: "Null pointer when cart is empty",
			Priority:    protocol.PriorityHigh,
		},
		Component:       protocol.Component{Name: "API", Slug: "api"},
		AttachmentPaths: []string{"/tmp/wt/task-1/.aptask/attachments/screen.png"},
		WorktreePath:    "/tmp/wt/task-1",
		BaseBranch:      "main",
		BranchName:      "aptask/task-7-fix-checkout-crash",
	})
	if !strings.Contains(initPrompt, "# aptask Task #7: Fix checkout crash") {
		t.Fatalf("missing task header in initial prompt: %s", initPrompt)
	}
	if !strings.Contains(initPrompt, ".aptask/attachments/screen.png") {
		t.Fatalf("expected relative attachment path in prompt: %s", initPrompt)
	}

	resumePrompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task: protocol.Task{ID: "tsk_1", SeqNum: 7, Title: "Fix checkout crash"},
		Comments: []protocol.TaskComment{
			{AuthorType: protocol.CommentAuthorUser, AuthorName: "Alice", Body: "Initial note"},
			{AuthorType: protocol.CommentAuthorAI, Body: "Should empty carts return 400 or 422?"},
			{AuthorType: protocol.CommentAuthorUser, AuthorName: "Alice", Body: "Return HTTP 400 with code EMPTY_CART.", TriggersResume: true},
		},
		BranchName: "aptask/task-7-fix-checkout-crash",
		IsResume:   true,
	})
	if !strings.Contains(resumePrompt, "Return HTTP 400 with code EMPTY_CART.") {
		t.Fatalf("expected latest reviewer reply in resume prompt: %s", resumePrompt)
	}
	if strings.Contains(resumePrompt, "Initial note") {
		t.Fatalf("resume prompt should only include comments after last AI turn: %s", resumePrompt)
	}

	recoveryResumePrompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task:       protocol.Task{ID: "tsk_1", SeqNum: 7, Title: "Fix checkout crash"},
		BranchName: "aptask/task-7-fix-checkout-crash",
		IsResume:   true,
		IsRecovery: true,
	})
	if !strings.Contains(recoveryResumePrompt, "# aptask Recovery for Task #7") || !strings.Contains(recoveryResumePrompt, "interrupted unexpectedly") {
		t.Fatalf("expected recovery resume prompt instructions, got:\n%s", recoveryResumePrompt)
	}

	recoveryInitialPrompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task:       protocol.Task{ID: "tsk_1", SeqNum: 7, Title: "Fix checkout crash"},
		BranchName: "aptask/task-7-fix-checkout-crash",
		IsResume:   false,
		IsRecovery: true,
	})
	if !strings.Contains(recoveryInitialPrompt, "Recovery Note:") {
		t.Fatalf("expected recovery note in initial recovery prompt, got:\n%s", recoveryInitialPrompt)
	}

	// ParseOutcome: explicit aptask-result block (last block wins), including short_summary and attachments.
	raw := "Thinking...\n```aptask-result\n{\"status\":\"needs_input\",\"question\":\"old\"}\n```\nDone!\n```aptask-result\n{\"status\":\"completed\",\"short_summary\":\"Guarded empty cart to prevent checkout crash.\",\"summary\":\"### Fix\\n- Fixed nil dereference in checkout handler\",\"commit_message\":\"fix: guard empty cart\",\"attachments\":[\".aptask/outputs/after.png\",\"test/golden.png\",\".aptask/outputs/after.png\",\" \"]}\n```"
	out := runner.ParseOutcome(raw, 7, "Fix checkout crash")
	if !out.Structured || out.Status != runner.OutcomeCompleted || out.ShortSummary != "Guarded empty cart to prevent checkout crash." || !strings.Contains(out.Summary, "Fixed nil dereference") || out.CommitMessage != "fix: guard empty cart" {
		t.Fatalf("unexpected parsed outcome: %+v", out)
	}
	if len(out.Attachments) != 2 || out.Attachments[0] != ".aptask/outputs/after.png" || out.Attachments[1] != "test/golden.png" {
		t.Fatalf("unexpected parsed attachments: %+v", out.Attachments)
	}

	// ParseOutcome: completed with only short_summary falls back to populating summary as well.
	shortOnlyRaw := "```aptask-result\n{\"status\":\"completed\",\"short_summary\":\"Updated banner spacing.\"}\n```"
	shortOnlyOut := runner.ParseOutcome(shortOnlyRaw, 7, "Fix checkout crash")
	if !shortOnlyOut.Structured || shortOnlyOut.ShortSummary != "Updated banner spacing." || shortOnlyOut.Summary != "Updated banner spacing." {
		t.Fatalf("unexpected short_summary-only outcome: %+v", shortOnlyOut)
	}

	// ParseOutcome: needs_input.
	needRaw := "I need clarification.\n```aptask-result\n{\"status\":\"needs_input\",\"summary\":\"Blocked\",\"question\":\"Use 400 or 422?\"}\n```"
	needOut := runner.ParseOutcome(needRaw, 7, "Fix checkout crash")
	if !needOut.Structured || needOut.Status != runner.OutcomeNeedsInput || needOut.Question != "Use 400 or 422?" {
		t.Fatalf("unexpected needs_input outcome: %+v", needOut)
	}

	// ParseOutcome: plain-text fallback when model omits JSON fence.
	plainOut := runner.ParseOutcome("Updated handler and added unit tests.", 7, "Fix checkout crash")
	if plainOut.Structured || plainOut.Status != runner.OutcomeCompleted || plainOut.CommitMessage != "feat(task-#7): Fix checkout crash" {
		t.Fatalf("unexpected fallback outcome: %+v", plainOut)
	}
}

func TestAgyRunnerStreamAndResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script mock requires unix")
	}

	argsDump := filepath.Join(t.TempDir(), "args.txt")
	script := writeExecutableScript(t, strings.ReplaceAll(`
printf '%s\n' "$@" > "`+argsDump+`"
printf '%s\n' '{"type":"init","conversation_id":"conv_999","model":"gemini-neon"}'
printf '%s\n' '{"type":"tool_use","tool_name":"Read","input":{"file_path":"main.go"}}'
printf '%s\n' '{"type":"delta","delta":{"text":"Inspecting main.go...\n"}}'
printf '%s\n' '{"type":"result","conversation_id":"conv_999","duration_ms":1200,"result":"All good.\n___aptask-result\n{\"status\":\"completed\",\"summary\":\"Refactored main.go\",\"commit_message\":\"refactor: clean up main\"}\n___"}'
printf '%s\n' 'stderr warning line' >&2
`, "___", "```"))

	r, err := runner.New(protocol.RunnerAntigravity, runner.WithBinaryPath(script))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		logs       []string
		capturedID string
	)
	res, err := r.Run(context.Background(), runner.RunRequest{
		WorkDir:      t.TempDir(),
		Prompt:       "# aptask Task #1: Refactor",
		SystemPrompt: "SAFETY GUARDRAILS",
		Model:        "gemini-neon",
		ExtraArgs:    []string{"--effort", "high"},
		TaskSeq:      1,
		TaskTitle:    "Refactor",
		Log: func(stream, content string) {
			mu.Lock()
			logs = append(logs, stream+":"+content)
			mu.Unlock()
		},
		OnSessionID: func(sid string) {
			mu.Lock()
			capturedID = sid
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("agy run failed: %v", err)
	}

	if res.SessionID != "conv_999" || capturedID != "conv_999" {
		t.Fatalf("expected conversation_id conv_999, got res=%q callback=%q", res.SessionID, capturedID)
	}
	if res.Outcome.Status != runner.OutcomeCompleted || res.Outcome.CommitMessage != "refactor: clean up main" {
		t.Fatalf("unexpected outcome: %+v", res.Outcome)
	}

	rawArgs, err := os.ReadFile(argsDump)
	if err != nil {
		t.Fatal(err)
	}
	argStr := string(rawArgs)
	for _, want := range []string{"-p=", "--output-format", "stream-json", "--dangerously-skip-permissions", "--disable-slash-commands", "--model", "gemini-neon", "--effort", "high", "SAFETY GUARDRAILS"} {
		if !strings.Contains(argStr, want) {
			t.Fatalf("expected arg %q in agy invocation:\n%s", want, argStr)
		}
	}
	// Ensure -p=<prompt> comes after --output-format so agy never treats flags as the prompt.
	if strings.Index(argStr, "--output-format") > strings.Index(argStr, "-p=") {
		t.Fatalf("expected --output-format before -p=<prompt>:\n%s", argStr)
	}

	joinedLogs := strings.Join(logs, "\n")
	if !strings.Contains(joinedLogs, "step:Tool: Read (main.go)") {
		t.Fatalf("expected formatted tool step log, got:\n%s", joinedLogs)
	}
	if !strings.Contains(joinedLogs, "stderr:stderr warning line") {
		t.Fatalf("expected stderr log, got:\n%s", joinedLogs)
	}

	// Verify resume invocation passes --conversation.
	if _, err := r.Run(context.Background(), runner.RunRequest{
		WorkDir:   t.TempDir(),
		Prompt:    "# aptask Follow-Up",
		SessionID: "conv_999",
	}); err != nil {
		t.Fatalf("agy resume run failed: %v", err)
	}
	rawArgs, _ = os.ReadFile(argsDump)
	if !strings.Contains(string(rawArgs), "--conversation\nconv_999") {
		t.Fatalf("expected --conversation conv_999 on resume:\n%s", string(rawArgs))
	}
}

func TestAgyRunnerLiveEventSchema(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script mock requires unix")
	}

	script := writeExecutableScript(t, strings.ReplaceAll(`
printf '%s\n' '{"event":"init","conversation_id":"conv_live_1","init":{"permission_mode":"always-proceed"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv_live_1","step_index":0,"state":"DONE","step_type":"user_input"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv_live_1","step_index":1,"state":"ACTIVE","step_type":"run_command","command":"go test ./..."}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"conv_live_1","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"Updated file.\n"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv_live_1","status":"SUCCESS","response":"Updated file.\n___aptask-result\n{\"status\":\"completed\",\"summary\":\"Created E2E_RESULT.txt\",\"commit_message\":\"feat: add e2e result\"}\n___","duration_seconds":3.4}}'
`, "___", "```"))

	r, err := runner.New(protocol.RunnerAntigravity, runner.WithBinaryPath(script))
	if err != nil {
		t.Fatal(err)
	}

	var logs []string
	res, err := r.Run(context.Background(), runner.RunRequest{
		WorkDir:   t.TempDir(),
		Prompt:    "Create file",
		TaskSeq:   3,
		TaskTitle: "Create file",
		Log: func(stream, content string) {
			logs = append(logs, stream+":"+content)
		},
	})
	if err != nil {
		t.Fatalf("agy live schema run failed: %v", err)
	}
	if res.SessionID != "conv_live_1" {
		t.Fatalf("expected conv_live_1, got %q", res.SessionID)
	}
	if !res.Outcome.Structured || res.Outcome.Status != runner.OutcomeCompleted || res.Outcome.CommitMessage != "feat: add e2e result" {
		t.Fatalf("unexpected parsed outcome: %+v", res.Outcome)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "step:Step: run_command (go test ./...)") {
		t.Fatalf("expected step_update tool step log, got:\n%s", joined)
	}
	if !strings.Contains(joined, "system:agy finished in 3.4s") {
		t.Fatalf("expected duration log, got:\n%s", joined)
	}
}

func TestClaudeRunnerStreamAndResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script mock requires unix")
	}

	argsDump := filepath.Join(t.TempDir(), "args.txt")
	script := writeExecutableScript(t, strings.ReplaceAll(`
printf '%s\n' "$@" > "`+argsDump+`"
printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_claude_42","model":"claude-sonnet"}'
printf '%s\n' '{"type":"assistant","session_id":"sess_claude_42","message":{"content":[{"type":"thinking","thinking":"analyzing"},{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}},{"type":"text","text":"Tests passed!"}]}}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"sess_claude_42","total_cost_usd":0.042,"duration_ms":2500,"result":"Done.\n___aptask-result\n{\"status\":\"needs_input\",\"summary\":\"Need API key format\",\"question\":\"Should token use Bearer prefix?\"}\n___"}'
`, "___", "```"))

	r, err := runner.New(protocol.RunnerClaude, runner.WithBinaryPath(script))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		logs       []string
		capturedID string
	)
	res, err := r.Run(context.Background(), runner.RunRequest{
		WorkDir:      t.TempDir(),
		Prompt:       "# aptask Task #2: Add auth",
		SystemPrompt: "CLAUDE GUARDRAILS",
		Model:        "claude-sonnet",
		TaskSeq:      2,
		TaskTitle:    "Add auth",
		Log: func(stream, content string) {
			mu.Lock()
			logs = append(logs, stream+":"+content)
			mu.Unlock()
		},
		OnSessionID: func(sid string) {
			mu.Lock()
			capturedID = sid
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("claude run failed: %v", err)
	}

	if res.SessionID != "sess_claude_42" || capturedID != "sess_claude_42" {
		t.Fatalf("expected session_id sess_claude_42, got res=%q callback=%q", res.SessionID, capturedID)
	}
	if res.Outcome.Status != runner.OutcomeNeedsInput || res.Outcome.Question != "Should token use Bearer prefix?" {
		t.Fatalf("unexpected claude outcome: %+v", res.Outcome)
	}
	if res.CostUSD < 0.04 {
		t.Fatalf("expected cost_usd captured, got %v", res.CostUSD)
	}

	rawArgs, _ := os.ReadFile(argsDump)
	argStr := string(rawArgs)
	for _, want := range []string{"-p", "--verbose", "--output-format", "stream-json", "--dangerously-skip-permissions", "--append-system-prompt", "CLAUDE GUARDRAILS", "--model", "claude-sonnet"} {
		if !strings.Contains(argStr, want) {
			t.Fatalf("expected arg %q in claude invocation:\n%s", want, argStr)
		}
	}

	joinedLogs := strings.Join(logs, "\n")
	if !strings.Contains(joinedLogs, "step:Tool: Bash (go test ./...)") {
		t.Fatalf("expected Bash tool step in logs, got:\n%s", joinedLogs)
	}

	// Verify resume invocation passes --resume instead of --append-system-prompt.
	if _, err := r.Run(context.Background(), runner.RunRequest{
		WorkDir:      t.TempDir(),
		Prompt:       "# aptask Follow-Up",
		SystemPrompt: "CLAUDE GUARDRAILS",
		SessionID:    "sess_claude_42",
	}); err != nil {
		t.Fatalf("claude resume run failed: %v", err)
	}
	rawArgs, _ = os.ReadFile(argsDump)
	if !strings.Contains(string(rawArgs), "--resume\nsess_claude_42") {
		t.Fatalf("expected --resume sess_claude_42:\n%s", string(rawArgs))
	}
	if strings.Contains(string(rawArgs), "--append-system-prompt") {
		t.Fatalf("did not expect --append-system-prompt on resume:\n%s", string(rawArgs))
	}
}

func TestProcessGroupCancellationAndTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process group test requires unix")
	}

	childPIDFile := filepath.Join(t.TempDir(), "child.pid")
	script := writeExecutableScript(t, `
echo '{"type":"init","conversation_id":"conv_pgid_test"}'
sleep 30 &
CHILD_PID=$!
echo "$CHILD_PID" > "`+childPIDFile+`"
wait $CHILD_PID
`)

	r, err := runner.New(protocol.RunnerAntigravity, runner.WithBinaryPath(script))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Cancellation kills entire process group and preserves session ID.
	ctx, cancel := context.WithCancel(context.Background())
	sessionReady := make(chan string, 1)
	doneCh := make(chan runner.RunResult, 1)
	go func() {
		res, _ := r.Run(ctx, runner.RunRequest{
			WorkDir:     t.TempDir(),
			Prompt:      "long job",
			GracePeriod: 200 * time.Millisecond,
			OnSessionID: func(sid string) {
				select {
				case sessionReady <- sid:
				default:
				}
			},
		})
		doneCh <- res
	}()

	select {
	case sid := <-sessionReady:
		if sid != "conv_pgid_test" {
			t.Fatalf("unexpected session id: %q", sid)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for init event")
	}

	// Wait briefly for child PID file to be written.
	deadline := time.Now().Add(3 * time.Second)
	var childPID int
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil {
				childPID = pid
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("child process did not write its PID")
	}

	cancel()

	select {
	case res := <-doneCh:
		if !res.Cancelled {
			t.Fatalf("expected Cancelled=true, got %+v", res)
		}
		if res.SessionID != "conv_pgid_test" {
			t.Fatalf("expected session ID preserved after cancel, got %q", res.SessionID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not terminate after cancellation")
	}

	// Verify background child process was also killed (signal 0 fails with ESRCH).
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(childPID, 0); err == nil {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("grandchild PID %d survived process-group cancellation", childPID)
	}

	// 2. Timeout sets TimedOut=true.
	tCtx, tCancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer tCancel()
	tRes, tErr := r.Run(tCtx, runner.RunRequest{
		WorkDir:     t.TempDir(),
		Prompt:      "timeout job",
		GracePeriod: 150 * time.Millisecond,
	})
	if tErr == nil || !tRes.TimedOut {
		t.Fatalf("expected TimedOut=true and error, got res=%+v err=%v", tRes, tErr)
	}
}

func TestRunnersEffortFlagsDedupAndModelCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script mock requires unix")
	}

	// 1. agy passes --model + --effort and captures nested init.model via OnModel.
	agyArgsDump := filepath.Join(t.TempDir(), "agy-args.txt")
	agyScript := writeExecutableScript(t, strings.ReplaceAll(`
printf '%s\n' "$@" > "`+agyArgsDump+`"
printf '%s\n' '{"event":"init","conversation_id":"conv_eff_1","init":{"model":"gemini-4-neon-high"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"conv_eff_1","status":"SUCCESS","response":"___aptask-result\n{\"status\":\"completed\",\"summary\":\"Done\"}\n___"}}'
`, "___", "```"))

	agyRunner, err := runner.New(protocol.RunnerAntigravity, runner.WithBinaryPath(agyScript))
	if err != nil {
		t.Fatal(err)
	}
	var agyCapturedModel string
	agyRes, err := agyRunner.Run(context.Background(), runner.RunRequest{
		WorkDir:   t.TempDir(),
		Prompt:    "test agy effort",
		Model:     "gemini-4-neon",
		Effort:    "high",
		ExtraArgs: []string{"--effort", "xhigh"}, // ExtraArgs wins; no duplicate --effort flag
		OnModel: func(m string) {
			agyCapturedModel = m
		},
	})
	if err != nil {
		t.Fatalf("agy run failed: %v", err)
	}
	if agyRes.Model != "gemini-4-neon-high" || agyCapturedModel != "gemini-4-neon-high" {
		t.Fatalf("expected captured agy model gemini-4-neon-high, got res=%q cb=%q", agyRes.Model, agyCapturedModel)
	}
	rawAgyArgs, _ := os.ReadFile(agyArgsDump)
	agyArgStr := string(rawAgyArgs)
	if !strings.Contains(agyArgStr, "--model\ngemini-4-neon") {
		t.Fatalf("expected --model gemini-4-neon in agy args:\n%s", agyArgStr)
	}
	if strings.Count(agyArgStr, "--effort") != 1 || !strings.Contains(agyArgStr, "--effort\nxhigh") {
		t.Fatalf("expected single deduplicated --effort xhigh in agy args:\n%s", agyArgStr)
	}

	// 2. claude passes --model + --effort and captures concrete model from system/init.
	claudeArgsDump := filepath.Join(t.TempDir(), "claude-args.txt")
	claudeScript := writeExecutableScript(t, strings.ReplaceAll(`
printf '%s\n' "$@" > "`+claudeArgsDump+`"
printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess_eff_2","model":"claude-opus-4-6"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"sess_eff_2","result":"___aptask-result\n{\"status\":\"completed\",\"summary\":\"Done\"}\n___"}'
`, "___", "```"))

	claudeRunner, err := runner.New(protocol.RunnerClaude, runner.WithBinaryPath(claudeScript))
	if err != nil {
		t.Fatal(err)
	}
	var claudeCapturedModel string
	claudeRes, err := claudeRunner.Run(context.Background(), runner.RunRequest{
		WorkDir: t.TempDir(),
		Prompt:  "test claude effort",
		Model:   "opus",
		Effort:  "high",
		OnModel: func(m string) {
			claudeCapturedModel = m
		},
	})
	if err != nil {
		t.Fatalf("claude run failed: %v", err)
	}
	if claudeRes.Model != "claude-opus-4-6" || claudeCapturedModel != "claude-opus-4-6" {
		t.Fatalf("expected captured claude model claude-opus-4-6, got res=%q cb=%q", claudeRes.Model, claudeCapturedModel)
	}
	rawClaudeArgs, _ := os.ReadFile(claudeArgsDump)
	claudeArgStr := string(rawClaudeArgs)
	if !strings.Contains(claudeArgStr, "--model\nopus") || !strings.Contains(claudeArgStr, "--effort\nhigh") {
		t.Fatalf("expected --model opus and --effort high in claude args:\n%s", claudeArgStr)
	}
}

func TestBuildResumePromptIncludesMidRunQueuedComments(t *testing.T) {
	t0 := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	run1Start := t0.Add(1 * time.Minute)
	midRunUserTime := t0.Add(2 * time.Minute)
	run1EndAITime := t0.Add(3 * time.Minute)

	prompt := runner.BuildTaskPrompt(runner.PromptInput{
		Task: protocol.Task{
			ID:     "tsk_fu",
			SeqNum: 7,
			Title:  "Build API",
		},
		BranchName:           "aptask/task-7-build-api",
		IsResume:             true,
		PreviousRunStartedAt: &run1Start,
		Comments: []protocol.TaskComment{
			{
				ID:         "cmt_old",
				AuthorType: protocol.CommentAuthorUser,
				AuthorName: "Mehmet",
				Body:       "Old initial note before Run 1",
				CreatedAt:  t0,
			},
			{
				ID:             "cmt_mid",
				AuthorType:     protocol.CommentAuthorUser,
				AuthorName:     "Mehmet",
				Body:           "Please also add rate limiting!",
				TriggersResume: true,
				CreatedAt:      midRunUserTime,
			},
			{
				ID:         "cmt_ai1",
				AuthorType: protocol.CommentAuthorAI,
				Body:       "Implemented base API endpoint.",
				CreatedAt:  run1EndAITime,
			},
		},
	})

	if !strings.Contains(prompt, "Please also add rate limiting!") {
		t.Fatalf("expected mid-run queued user comment in resume prompt, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Old initial note before Run 1") {
		t.Fatalf("did not expect pre-Run-1 comment repeated in resume prompt, got:\n%s", prompt)
	}
	if strings.Contains(prompt, "Implemented base API endpoint.") {
		t.Fatalf("did not expect AI closing comment treated as reviewer feedback, got:\n%s", prompt)
	}
}
