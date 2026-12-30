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

// AgyRunner executes tasks using the Antigravity CLI (`agy`) in stream-json print mode.
type AgyRunner struct {
	Binary string
}

func (r *AgyRunner) Name() protocol.RunnerType {
	return protocol.RunnerAntigravity
}

func (r *AgyRunner) binary() string {
	if strings.TrimSpace(r.Binary) != "" {
		return r.Binary
	}
	return "agy"
}

func (r *AgyRunner) buildArgs(req RunRequest) []string {
	args := []string{
		"--output-format", "stream-json",
		"--dangerously-skip-permissions",
		"--disable-slash-commands",
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		args = append(args, "--conversation", sid)
	}
	if model := strings.TrimSpace(req.Model); model != "" && !hasCLIFlag(req.ExtraArgs, "--model") {
		args = append(args, "--model", model)
	}
	if effort := strings.ToLower(strings.TrimSpace(req.Effort)); effort != "" && !hasCLIFlag(req.ExtraArgs, "--effort") {
		args = append(args, "--effort", effort)
	}
	if len(req.ExtraArgs) > 0 {
		args = append(args, req.ExtraArgs...)
	}

	prompt := req.Prompt
	if strings.TrimSpace(req.SystemPrompt) != "" && strings.TrimSpace(req.SessionID) == "" {
		prompt = "<aptask_system_instructions>\n" + strings.TrimSpace(req.SystemPrompt) + "\n</aptask_system_instructions>\n\n" + prompt
	}
	args = append(args, "-p="+prompt)
	return args
}

func (r *AgyRunner) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	started := time.Now()
	args := r.buildArgs(req)

	cmd := exec.Command(r.binary(), args...)
	cmd.Dir = req.WorkDir
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), req.Env...)
	}

	launchMsg := fmt.Sprintf("Launching agy CLI (resume=%v", strings.TrimSpace(req.SessionID) != "")
	if m := strings.TrimSpace(req.Model); m != "" {
		launchMsg += ", model=" + m
	}
	if e := strings.ToLower(strings.TrimSpace(req.Effort)); e != "" {
		launchMsg += ", effort=" + e
	}
	launchMsg += ")"
	emitLog(req.Log, "system", launchMsg)

	state := &agyStreamState{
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
	if state.streamErr != "" && (proc.Err != nil || state.resultIsError) {
		return res, fmt.Errorf("agy error: %s", state.streamErr)
	}
	if proc.Err != nil {
		return res, fmt.Errorf("agy exited with code %d: %w", proc.ExitCode, proc.Err)
	}
	if state.resultIsError {
		msg := state.streamErr
		if msg == "" {
			msg = finalText
		}
		if msg == "" {
			msg = "agy reported an error result"
		}
		return res, fmt.Errorf("agy error: %s", msg)
	}

	res.Outcome = ParseOutcome(finalText, req.TaskSeq, req.TaskTitle)
	return res, nil
}

func (r *AgyRunner) AttachCommand(workDir, sessionID string, extraArgs []string) (*exec.Cmd, error) {
	binPath, err := exec.LookPath(r.binary())
	if err != nil {
		return nil, fmt.Errorf("agy CLI not found in PATH (%q): %w", r.binary(), err)
	}
	var args []string
	if sid := strings.TrimSpace(sessionID); sid != "" {
		args = append(args, "--conversation", sid)
	}
	if len(extraArgs) > 0 {
		args = append(args, extraArgs...)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Dir = workDir
	return cmd, nil
}

type agyStreamState struct {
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
	seenSteps       map[int]string
}

func (s *agyStreamState) recordModel(model string) {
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

func (s *agyStreamState) recordSession(id string) {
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

func (s *agyStreamState) handleLine(line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}

	var generic map[string]any
	if err := json.Unmarshal([]byte(trimmed), &generic); err != nil {
		// Non-JSON stdout line (banner/warning/plain output): forward safely.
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
		Event      string          `json:"event"`
		Type       string          `json:"type"`
		Subtype    string          `json:"subtype"`
		Model      string          `json:"model"`
		Init       json.RawMessage `json:"init"`
		Text       string          `json:"text"`
		Content    json.RawMessage `json:"content"`
		Delta      json.RawMessage `json:"delta"`
		ToolName   string          `json:"tool_name"`
		Name       string          `json:"name"`
		Input      json.RawMessage `json:"input"`
		Args       json.RawMessage `json:"arguments"`
		Result     json.RawMessage `json:"result"`
		StepUpdate json.RawMessage `json:"step_update"`
		Error      json.RawMessage `json:"error"`
		MessageRaw json.RawMessage `json:"message"`
		IsError    bool            `json:"is_error"`
		CostUSD    float64         `json:"total_cost_usd"`
		DurationMS int64           `json:"duration_ms"`
	}
	_ = json.Unmarshal([]byte(trimmed), &ev)

	evType := strings.ToLower(strings.TrimSpace(ev.Event))
	if evType == "" {
		evType = strings.ToLower(strings.TrimSpace(ev.Type))
	}
	switch evType {
	case "init", "system":
		model := strings.TrimSpace(ev.Model)
		if model == "" && len(ev.Init) > 0 {
			var initObj struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(ev.Init, &initObj); err == nil {
				model = strings.TrimSpace(initObj.Model)
			}
		}
		if model != "" {
			s.recordModel(model)
		}
		if ev.Subtype == "" || ev.Subtype == "init" {
			info := "agy session initialized"
			if s.sessionID != "" {
				info += " (" + s.sessionID + ")"
			}
			if model != "" {
				info += " model=" + model
			}
			emitLog(s.logFn, "system", info)
		}

	case "step_update":
		s.handleStepUpdate(ev.StepUpdate)

	case "assistant", "message":
		s.handleAssistantPayload(ev.MessageRaw, ev.Text, ev.Content)

	case "text", "text_delta", "content_block_delta", "delta":
		chunk := ev.Text
		if chunk == "" {
			chunk = extractDeltaText(ev.Delta)
		}
		if chunk == "" {
			chunk = extractRawString(ev.Content)
		}
		if chunk != "" {
			s.accumulatedText.WriteString(chunk)
			s.textBuf.Write(chunk)
		}

	case "tool_use", "tool_call", "action":
		s.textBuf.Flush()
		toolName := ev.ToolName
		if toolName == "" {
			toolName = ev.Name
		}
		input := ev.Input
		if len(input) == 0 {
			input = ev.Args
		}
		emitLog(s.logFn, "step", summarizeToolCall(toolName, input))

	case "tool_result":
		if ev.IsError {
			msg := extractRawString(ev.Content)
			if msg == "" {
				msg = extractRawString(ev.Result)
			}
			emitLog(s.logFn, "stderr", fmt.Sprintf("Tool error: %s", truncateSingleLine(msg, 200)))
		}

	case "result", "done", "complete":
		s.textBuf.Flush()
		if ev.CostUSD > 0 {
			s.costUSD = ev.CostUSD
		}
		if ev.IsError {
			s.resultIsError = true
		}
		durationSec := float64(ev.DurationMS) / 1000.0
		if resText := extractRawString(ev.Result); resText != "" {
			s.finalResultText = resText
		} else if len(ev.Result) > 0 {
			var resObj struct {
				ConversationID  string          `json:"conversation_id"`
				Model           string          `json:"model"`
				Status          string          `json:"status"`
				Response        string          `json:"response"`
				Text            string          `json:"text"`
				Result          string          `json:"result"`
				Error           json.RawMessage `json:"error"`
				IsError         bool            `json:"is_error"`
				DurationSeconds float64         `json:"duration_seconds"`
				DurationMS      int64           `json:"duration_ms"`
				CostUSD         float64         `json:"total_cost_usd"`
			}
			if err := json.Unmarshal(ev.Result, &resObj); err == nil {
				if resObj.ConversationID != "" {
					s.recordSession(resObj.ConversationID)
				}
				if resObj.Model != "" {
					s.recordModel(resObj.Model)
				}
				if resObj.CostUSD > 0 {
					s.costUSD = resObj.CostUSD
				}
				if resObj.DurationSeconds > 0 {
					durationSec = resObj.DurationSeconds
				} else if resObj.DurationMS > 0 {
					durationSec = float64(resObj.DurationMS) / 1000.0
				}
				if resObj.Response != "" {
					s.finalResultText = resObj.Response
				} else if resObj.Text != "" {
					s.finalResultText = resObj.Text
				} else if resObj.Result != "" {
					s.finalResultText = resObj.Result
				}
				statusUpper := strings.ToUpper(strings.TrimSpace(resObj.Status))
				if resObj.IsError || statusUpper == "ERROR" || statusUpper == "FAILED" {
					s.resultIsError = true
					if errMsg := extractErrorText(resObj.Error); errMsg != "" {
						s.streamErr = errMsg
					}
				}
			}
		} else if ev.Text != "" {
			s.finalResultText = ev.Text
		}
		if s.resultIsError && s.streamErr == "" {
			if errMsg := extractErrorText(ev.Error); errMsg != "" {
				s.streamErr = errMsg
			} else if s.finalResultText != "" {
				s.streamErr = s.finalResultText
			}
		}
		if durationSec > 0 {
			emitLog(s.logFn, "system", fmt.Sprintf("agy finished in %.1fs", durationSec))
		}

	case "error":
		s.textBuf.Flush()
		errMsg := extractErrorText(ev.Error)
		if errMsg == "" {
			errMsg = extractRawString(ev.MessageRaw)
		}
		if errMsg == "" {
			errMsg = ev.Text
		}
		if errMsg != "" {
			s.streamErr = errMsg
			emitLog(s.logFn, "stderr", "agy error: "+errMsg)
		}
	}
}

func (s *agyStreamState) handleStepUpdate(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var su struct {
		ConversationID string          `json:"conversation_id"`
		StepIndex      int             `json:"step_index"`
		State          string          `json:"state"`
		StepType       string          `json:"step_type"`
		TextDelta      string          `json:"text_delta"`
		ToolName       string          `json:"tool_name"`
		Name           string          `json:"name"`
		Input          json.RawMessage `json:"input"`
		Args           json.RawMessage `json:"arguments"`
		Command        string          `json:"command"`
		Summary        string          `json:"summary"`
		Error          json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &su); err != nil {
		return
	}
	if su.ConversationID != "" {
		s.recordSession(su.ConversationID)
	}
	if su.TextDelta != "" {
		s.accumulatedText.WriteString(su.TextDelta)
		s.textBuf.Write(su.TextDelta)
	}
	if errMsg := extractErrorText(su.Error); errMsg != "" {
		s.textBuf.Flush()
		emitLog(s.logFn, "stderr", "Step error: "+truncateSingleLine(errMsg, 200))
	}

	stepType := strings.ToLower(strings.TrimSpace(su.StepType))
	if stepType == "" || stepType == "user_input" || stepType == "agent_response" {
		return
	}
	if s.seenSteps == nil {
		s.seenSteps = make(map[int]string)
	}
	label := su.ToolName
	if label == "" {
		label = su.Name
	}
	if label == "" {
		label = su.StepType
	}
	if s.seenSteps[su.StepIndex] == label {
		return
	}
	s.seenSteps[su.StepIndex] = label
	s.textBuf.Flush()
	if su.ToolName != "" || su.Name != "" {
		input := su.Input
		if len(input) == 0 {
			input = su.Args
		}
		emitLog(s.logFn, "step", summarizeToolCall(label, input))
		return
	}
	if su.Command != "" {
		emitLog(s.logFn, "step", fmt.Sprintf("Step: %s (%s)", label, truncateSingleLine(su.Command, 110)))
		return
	}
	if su.Summary != "" {
		emitLog(s.logFn, "step", fmt.Sprintf("Step: %s (%s)", label, truncateSingleLine(su.Summary, 110)))
		return
	}
	emitLog(s.logFn, "step", fmt.Sprintf("Step: %s", label))
}

func (s *agyStreamState) handleAssistantPayload(msgRaw json.RawMessage, topText string, topContent json.RawMessage) {
	if topText != "" {
		s.appendTextBlock(topText)
		return
	}

	// Structured Claude/Anthropic-style assistant message with content blocks.
	if len(msgRaw) > 0 {
		var msg struct {
			Content []struct {
				Type     string          `json:"type"`
				Text     string          `json:"text"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
				Thinking string          `json:"thinking"`
			} `json:"content"`
		}
		if err := json.Unmarshal(msgRaw, &msg); err == nil && len(msg.Content) > 0 {
			for _, blk := range msg.Content {
				switch blk.Type {
				case "text":
					if blk.Text != "" {
						s.appendTextBlock(blk.Text)
					}
				case "tool_use", "tool_call":
					s.textBuf.Flush()
					emitLog(s.logFn, "step", summarizeToolCall(blk.Name, blk.Input))
				case "thinking":
					if strings.TrimSpace(blk.Thinking) != "" {
						emitLog(s.logFn, "step", "Thinking...")
					}
				}
			}
			return
		}
		if plain := extractRawString(msgRaw); plain != "" {
			s.appendTextBlock(plain)
			return
		}
	}

	if plain := extractRawString(topContent); plain != "" {
		s.appendTextBlock(plain)
	}
}

func (s *agyStreamState) appendTextBlock(text string) {
	if s.accumulatedText.Len() > 0 && !strings.HasSuffix(s.accumulatedText.String(), "\n") {
		s.accumulatedText.WriteByte('\n')
	}
	s.accumulatedText.WriteString(text)
	s.textBuf.Write(text)
	if !strings.HasSuffix(text, "\n") {
		s.textBuf.Flush()
	}
}

func extractRawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str
	}
	return ""
}

func extractDeltaText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if str := extractRawString(raw); str != "" {
		return str
	}
	var d struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &d); err == nil {
		return d.Text
	}
	return ""
}

func extractErrorText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if str := extractRawString(raw); str != "" {
		return str
	}
	var e struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &e); err == nil {
		if e.Message != "" {
			return e.Message
		}
		return e.Error
	}
	return ""
}
