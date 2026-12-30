package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"aptask/internal/protocol"
)

// ClaudeRunner executes tasks using the Claude Code CLI (`claude`) in stream-json print mode.
type ClaudeRunner struct {
	Binary string
}

func (r *ClaudeRunner) Name() protocol.RunnerType {
	return protocol.RunnerClaude
}

func (r *ClaudeRunner) binary() string {
	if strings.TrimSpace(r.Binary) != "" {
		return r.Binary
	}
	return "claude"
}

func (r *ClaudeRunner) buildArgs(req RunRequest) []string {
	args := []string{
		"-p",
		"--verbose",
		"--output-format", "stream-json",
		"--dangerously-skip-permissions",
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		args = append(args, "--resume", sid)
	} else if sys := strings.TrimSpace(req.SystemPrompt); sys != "" {
		args = append(args, "--append-system-prompt", sys)
	}
	if model := strings.TrimSpace(req.Model); model != "" && !hasCLIFlag(req.ExtraArgs, "--model") {
		args = append(args, "--model", model)
	}
	if effort := strings.ToLower(strings.TrimSpace(req.Effort)); effort != "" && effort != "none" && !hasCLIFlag(req.ExtraArgs, "--effort") {
		args = append(args, "--effort", effort)
	}
	if len(req.ExtraArgs) > 0 {
		args = append(args, req.ExtraArgs...)
	}
	args = append(args, req.Prompt)
	return args
}

func (r *ClaudeRunner) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	started := time.Now()
	args := r.buildArgs(req)

	cmd := exec.Command(r.binary(), args...)
	cmd.Dir = req.WorkDir
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), req.Env...)
	}

	launchMsg := fmt.Sprintf("Launching claude CLI (resume=%v", strings.TrimSpace(req.SessionID) != "")
	if m := strings.TrimSpace(req.Model); m != "" {
		launchMsg += ", model=" + m
	}
	if e := strings.ToLower(strings.TrimSpace(req.Effort)); e != "" && e != "none" {
		launchMsg += ", effort=" + e
	}
	launchMsg += ")"
	emitLog(req.Log, "system", launchMsg)

	state := &claudeStreamState{
		sessionID:   strings.TrimSpace(req.SessionID),
		logFn:       req.Log,
		onSessionID: req.OnSessionID,
		onModel:     req.OnModel,
		textBuf:     newLineBuffer("stdout", req.Log),
	}

	proc := runStreamingProcess(ctx, cmd, req.GracePeriod,
		func(line string) {
			state.handleLine(line)
		},
		func(line string) {
			emitLog(req.Log, "stderr", line)
		},
	)
	state.textBuf.Flush()

	finalText := strings.TrimSpace(state.finalResultText)
	if finalText == "" {
		finalText = strings.TrimSpace(state.accumulatedText.String())
	}

	res := RunResult{
		SessionID: state.sessionID,
		Model:     state.model,
		ExitCode:  proc.ExitCode,
		FinalText: finalText,
		Cancelled: proc.Cancelled,
		TimedOut:  proc.TimedOut,
		Duration:  time.Since(started),
		CostUSD:   state.costUSD,
	}

	if proc.Cancelled || proc.TimedOut {
		return res, proc.Err
	}
	if state.resultIsError {
		msg := state.streamErr
		if msg == "" {
			msg = finalText
		}
		if msg == "" {
			msg = "claude reported an error result"
		}
		return res, fmt.Errorf("claude error: %s", msg)
	}
	if proc.Err != nil {
		return res, fmt.Errorf("claude exited with code %d: %w", proc.ExitCode, proc.Err)
	}

	res.Outcome = ParseOutcome(finalText, req.TaskSeq, req.TaskTitle)
	return res, nil
}

func (r *ClaudeRunner) AttachCommand(workDir, sessionID string, extraArgs []string) (*exec.Cmd, error) {
	binPath, err := exec.LookPath(r.binary())
	if err != nil {
		return nil, fmt.Errorf("claude CLI not found in PATH (%q): %w", r.binary(), err)
	}
	var args []string
	if sid := strings.TrimSpace(sessionID); sid != "" {
		args = append(args, "--resume", sid)
	}
	if len(extraArgs) > 0 {
		args = append(args, extraArgs...)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Dir = workDir
	return cmd, nil
}

type claudeStreamState struct {
	sessionID       string
	reportedSession string
	model           string
	reportedModel   string
	logFn           func(stream, content string)
	onSessionID     func(string)
	onModel         func(string)
	textBuf         *lineBuffer
	accumulatedText strings.Builder
	finalResultText string
	resultIsError   bool
	streamErr       string
	costUSD         float64
}

func (s *claudeStreamState) recordModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	s.model = model
	if s.reportedModel != model {
		s.reportedModel = model
		if s.onModel != nil {
			s.onModel(model)
		}
	}
}

func (s *claudeStreamState) recordSession(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	s.sessionID = id
	if s.reportedSession != id {
		s.reportedSession = id
		if s.onSessionID != nil {
			s.onSessionID(id)
		}
	}
}

func (s *claudeStreamState) handleLine(line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}

	var generic map[string]any
	if err := json.Unmarshal([]byte(trimmed), &generic); err != nil {
		emitLog(s.logFn, "stdout", line)
		if s.accumulatedText.Len() > 0 {
			s.accumulatedText.WriteByte('\n')
		}
		s.accumulatedText.WriteString(line)
		return
	}

	if sid := extractSessionIDFromMap(generic); sid != "" {
		s.recordSession(sid)
	}

	var ev struct {
		Type       string `json:"type"`
		Subtype    string `json:"subtype"`
		SessionID  string `json:"session_id"`
		Model      string `json:"model"`
		IsError    bool   `json:"is_error"`
		Result     string `json:"result"`
		CostUSD    float64 `json:"total_cost_usd"`
		DurationMS int64  `json:"duration_ms"`
		Message    *struct {
			Content []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Name      string          `json:"name"`
				Input     json.RawMessage `json:"input"`
				Thinking  string          `json:"thinking"`
				Content   json.RawMessage `json:"content"`
				IsError   bool            `json:"is_error"`
			} `json:"content"`
		} `json:"message"`
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal([]byte(trimmed), &ev)

	if ev.SessionID != "" {
		s.recordSession(ev.SessionID)
	}

	switch ev.Type {
	case "system":
		if ev.Model != "" {
			s.recordModel(ev.Model)
		}
		if ev.Subtype == "init" {
			info := "claude session initialized"
			if s.sessionID != "" {
				info += " (" + s.sessionID + ")"
			}
			if ev.Model != "" {
				info += " model=" + ev.Model
			}
			emitLog(s.logFn, "system", info)
		}

	case "assistant":
		if ev.Message == nil {
			return
		}
		for _, blk := range ev.Message.Content {
			switch blk.Type {
			case "text":
				if blk.Text != "" {
					if s.accumulatedText.Len() > 0 && !strings.HasSuffix(s.accumulatedText.String(), "\n") {
						s.accumulatedText.WriteByte('\n')
					}
					s.accumulatedText.WriteString(blk.Text)
					s.textBuf.Write(blk.Text)
					if !strings.HasSuffix(blk.Text, "\n") {
						s.textBuf.Flush()
					}
				}
			case "tool_use":
				s.textBuf.Flush()
				emitLog(s.logFn, "step", summarizeToolCall(blk.Name, blk.Input))
			case "thinking":
				if strings.TrimSpace(blk.Thinking) != "" {
					emitLog(s.logFn, "step", "Thinking...")
				}
			}
		}

	case "user":
		if ev.Message == nil {
			return
		}
		for _, blk := range ev.Message.Content {
			if blk.Type == "tool_result" && blk.IsError {
				msg := extractRawString(blk.Content)
				if msg == "" {
					msg = "tool call returned an error"
				}
				emitLog(s.logFn, "stderr", "Tool error: "+truncateSingleLine(msg, 200))
			}
		}

	case "result":
		s.textBuf.Flush()
		if ev.CostUSD > 0 {
			s.costUSD = ev.CostUSD
		}
		if ev.Result != "" {
			s.finalResultText = ev.Result
		}
		if ev.IsError {
			s.resultIsError = true
			if errMsg := extractErrorText(ev.Error); errMsg != "" {
				s.streamErr = errMsg
			} else if ev.Result != "" {
				s.streamErr = ev.Result
			}
		}
		if ev.DurationMS > 0 {
			msg := fmt.Sprintf("claude finished in %.1fs", float64(ev.DurationMS)/1000.0)
			if ev.CostUSD > 0 {
				msg += fmt.Sprintf(" ($%.4f)", ev.CostUSD)
			}
			emitLog(s.logFn, "system", msg)
		}

	case "error":
		s.textBuf.Flush()
		if errMsg := extractErrorText(ev.Error); errMsg != "" {
			s.streamErr = errMsg
			emitLog(s.logFn, "stderr", "claude error: "+errMsg)
		}
	}
}
