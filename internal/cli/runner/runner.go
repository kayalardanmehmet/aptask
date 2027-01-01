package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"aptask/internal/protocol"
)

const defaultGracePeriod = 5 * time.Second

// OutcomeStatus represents the structured completion state returned by an AI CLI run.
type OutcomeStatus string

const (
	OutcomeCompleted  OutcomeStatus = "completed"
	OutcomeNeedsInput OutcomeStatus = "needs_input"
)

// ParsedOutcome is the structured result extracted from the AI agent's final response.
type ParsedOutcome struct {
	Status        OutcomeStatus `json:"status"`
	ShortSummary  string        `json:"short_summary,omitempty"`
	Summary       string        `json:"summary"`
	Question      string        `json:"question"`
	CommitMessage string        `json:"commit_message"`
	Attachments   []string      `json:"attachments,omitempty"`
	Structured    bool          `json:"-"`
}

// RunRequest configures a single headless AI CLI invocation inside an isolated git worktree.
type RunRequest struct {
	WorkDir      string
	Prompt       string
	SystemPrompt string
	SessionID    string
	Model        string
	Effort       string
	ExtraArgs    []string
	Env          []string
	GracePeriod  time.Duration
	TaskSeq      int
	TaskTitle    string
	Log          func(stream, content string)
	OnSessionID  func(sessionID string)
	OnModel      func(model string)
}

// RunResult captures the outputs, exit metadata, and parsed structured outcome of a CLI run.
type RunResult struct {
	SessionID string
	Model     string
	ExitCode  int
	FinalText string
	Outcome   ParsedOutcome
	Cancelled bool
	TimedOut  bool
	Duration  time.Duration
	CostUSD   float64
}

// Runner is the unified adapter interface implemented by every supported AI coding CLI.
type Runner interface {
	Name() protocol.RunnerType
	Run(ctx context.Context, req RunRequest) (RunResult, error)
	AttachCommand(workDir, sessionID string, extraArgs []string) (*exec.Cmd, error)
}

// Option configures a Runner instance created via New.
type Option func(*runnerConfig)

type runnerConfig struct {
	binaryPath string
}

// WithBinaryPath overrides the CLI executable name or absolute path (useful for custom installs or tests).
func WithBinaryPath(path string) Option {
	return func(c *runnerConfig) {
		c.binaryPath = strings.TrimSpace(path)
	}
}

// New constructs a Runner adapter for the requested RunnerType ("agy" or "claude").
func New(runnerType protocol.RunnerType, opts ...Option) (Runner, error) {
	var cfg runnerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	switch runnerType {
	case protocol.RunnerAntigravity:
		bin := cfg.binaryPath
		if bin == "" {
			bin = "agy"
		}
		return &AgyRunner{Binary: bin}, nil
	case protocol.RunnerClaude:
		bin := cfg.binaryPath
		if bin == "" {
			bin = "claude"
		}
		return &ClaudeRunner{Binary: bin}, nil
	default:
		return nil, fmt.Errorf("unsupported runner type %q (expected %q or %q)",
			runnerType, protocol.RunnerAntigravity, protocol.RunnerClaude)
	}
}

func emitLog(fn func(stream, content string), stream, msg string) {
	if fn == nil {
		return
	}
	msg = strings.TrimRight(msg, "\r\n")
	if strings.TrimSpace(msg) == "" {
		return
	}
	fn(stream, msg)
}

// lineBuffer accumulates incremental text deltas and flushes full lines cleanly to logFn.
type lineBuffer struct {
	stream string
	logFn  func(stream, content string)
	buf    strings.Builder
}

func newLineBuffer(stream string, logFn func(stream, content string)) *lineBuffer {
	return &lineBuffer{stream: stream, logFn: logFn}
}

func (b *lineBuffer) Write(chunk string) {
	if chunk == "" {
		return
	}
	b.buf.WriteString(chunk)
	s := b.buf.String()
	for {
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(s[:idx], "\r")
		if strings.TrimSpace(line) != "" {
			emitLog(b.logFn, b.stream, line)
		}
		s = s[idx+1:]
	}
	b.buf.Reset()
	b.buf.WriteString(s)
}

func (b *lineBuffer) Flush() {
	if b.buf.Len() == 0 {
		return
	}
	rem := strings.TrimSpace(b.buf.String())
	b.buf.Reset()
	if rem != "" {
		emitLog(b.logFn, b.stream, rem)
	}
}

// summarizeToolCall builds a compact, readable log line for a tool invocation without leaking huge payloads.
func summarizeToolCall(name string, rawInput json.RawMessage) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "tool"
	}
	if len(rawInput) == 0 {
		return fmt.Sprintf("Tool: %s", name)
	}

	var m map[string]any
	if err := json.Unmarshal(rawInput, &m); err != nil {
		return fmt.Sprintf("Tool: %s", name)
	}

	priorityKeys := []string{
		"command", "cmd", "file_path", "path", "target_file", "filename",
		"pattern", "query", "url", "description", "DirectoryPath", "AbsolutePath", "CommandLine",
	}
	for _, k := range priorityKeys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return fmt.Sprintf("Tool: %s (%s)", name, truncateSingleLine(s, 110))
			}
		}
	}
	return fmt.Sprintf("Tool: %s", name)
}

func truncateSingleLine(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

func extractSessionIDFromMap(m map[string]any) string {
	if m == nil {
		return ""
	}
	keys := []string{"conversation_id", "session_id", "conversationId", "sessionId"}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	for _, nestedKey := range []string{"metadata", "session", "data", "result"} {
		if sub, ok := m[nestedKey].(map[string]any); ok {
			if id := extractSessionIDFromMap(sub); id != "" {
				return id
			}
		}
	}
	return ""
}

// hasCLIFlag checks whether args already contains flagName (either "--flag" or "--flag=value")
// so runner-managed flags never duplicate explicit extra_args overrides.
func hasCLIFlag(args []string, flagName string) bool {
	prefix := flagName + "="
	for _, a := range args {
		if a == flagName || strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}
