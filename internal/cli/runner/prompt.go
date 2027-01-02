package runner

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"aptask/internal/protocol"
)

// PromptInput carries all task context needed to build an initial or resumed prompt.
type PromptInput struct {
	Task                 protocol.Task
	Component            protocol.Component
	Comments             []protocol.TaskComment
	AttachmentPaths      []string
	WorktreePath         string
	BaseBranch           string
	BranchName           string
	IsResume             bool
	IsRecovery           bool
	PreviousRunStartedAt *time.Time
}

const resultContractInstructions = `When you finish your turn, you MUST conclude your final message with a single fenced JSON block using the exact fence tag ` + "`aptask-result`" + `:

` + "```aptask-result" + `
{
  "status": "completed",
  "short_summary": "1-2 plain-text sentences (no markdown) summarizing the outcome for the top review banner",
  "summary": "Concise markdown summary of changes made and tests/checks run",
  "question": "",
  "commit_message": "feat: concise imperative commit message",
  "attachments": []
}
` + "```" + `

Rules for the result block:
- Set "status" to "completed" when the requested work is finished and ready for human review.
- Set "status" to "needs_input" ONLY when a genuine ambiguity or missing decision blocks you from proceeding safely. Put ONLY a brief 1-2 sentence plain-text question (max ~240 characters, no markdown headings, bullets, or backticks) in "question" for the compact top banner and push notification; put any detailed plan, options, or supporting context in markdown inside "summary" (rendered in the discussion comment).
- For "completed" results, write "short_summary" as 1-2 brief plain-text sentences (max ~240 characters, no markdown headings, bullets, or backticks) for the compact review banner and push notification; put full markdown details, file lists, and verification steps in "summary". Leave "short_summary" empty when "status" is "needs_input".
- Write "short_summary", "summary", and "question" in the same language used by the user in the task title, description, and latest user comments (e.g., respond in Turkish if the task/comments are written in Turkish). Keep "commit_message" concise and imperative in English (or matching the repository's git commit convention).
- Keep "commit_message" short, imperative, and single-line (no quotes or shell metacharacters).
- To attach screenshots, golden test images, logs, or output files to your reply so the team can view them directly in the aptask UI, save them inside this worktree (e.g. under ` + "`.aptask/outputs/`" + `, which is gitignored automatically, or any worktree path such as a golden test PNG) and list their worktree-relative paths in "attachments" (e.g. ` + "`[\".aptask/outputs/after.png\"]`" + ` or ` + "`[\"test/goldens/wallet.png\"]`" + `). aptask automatically uploads them and links them to your comment. Supported formats: PNG, JPEG, WebP, GIF, PDF, TXT, MD, JSON, CSV, YAML, XML.`

// BuildSystemPrompt builds the guardrail system prompt enforced on every autonomous task run.
func BuildSystemPrompt(worktreePath, baseBranch, branchName string) string {
	var sb strings.Builder
	sb.WriteString("You are an autonomous software engineering agent executed by aptask inside an isolated git worktree.\n\n")
	sb.WriteString("MANDATORY SAFETY GUARDRAILS:\n")
	sb.WriteString(fmt.Sprintf("1. Strictly operate inside the current git worktree directory (%s). NEVER read, modify, or delete files in parent directories or the developer's primary checkout.\n", worktreePath))
	sb.WriteString(fmt.Sprintf("2. Stay on the assigned task branch (%s). NEVER switch to or modify %s, main, or master.\n", branchName, baseBranch))
	sb.WriteString("3. NEVER run `git push --force`, NEVER push directly to `main`/`master` or the base branch, and NEVER open PRs yourself — aptask automatically commits, pushes this task branch, and creates the PR after you finish.\n")
	sb.WriteString("4. NEVER run destructive external infrastructure, production deployment, or database wipe commands.\n")
	sb.WriteString("5. Verify your changes with appropriate build/test commands in this repository before concluding.\n\n")
	sb.WriteString(resultContractInstructions)
	return sb.String()
}

// BuildTaskPrompt constructs either an initial task brief, an interrupted-run recovery prompt,
// or a concise follow-up resume prompt.
func BuildTaskPrompt(in PromptInput) string {
	if in.IsRecovery && in.IsResume {
		return buildRecoveryResumePrompt(in)
	}
	if in.IsResume {
		return buildResumePrompt(in)
	}
	return buildInitialPrompt(in)
}

func buildInitialPrompt(in PromptInput) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# aptask Task #%d: %s\n\n", in.Task.SeqNum, strings.TrimSpace(in.Task.Title)))
	sb.WriteString(fmt.Sprintf("- **Task ID:** `%s`\n", in.Task.ID))
	if in.Component.Name != "" {
		sb.WriteString(fmt.Sprintf("- **Component:** %s (`%s`)\n", in.Component.Name, in.Component.Slug))
	}
	sb.WriteString(fmt.Sprintf("- **Priority:** %s\n", in.Task.Priority))
	sb.WriteString(fmt.Sprintf("- **Branch:** `%s` (base: `%s`)\n", in.BranchName, in.BaseBranch))
	sb.WriteString(fmt.Sprintf("- **Worktree:** `%s`\n", in.WorktreePath))

	if desc := strings.TrimSpace(in.Task.Description); desc != "" {
		sb.WriteString("\n## Description\n\n")
		sb.WriteString(desc)
		sb.WriteString("\n")
	}

	if len(in.Comments) > 0 {
		sb.WriteString("\n## Discussion History\n\n")
		for _, c := range in.Comments {
			author := string(c.AuthorType)
			if c.AuthorName != "" {
				author = c.AuthorName
			}
			sb.WriteString(fmt.Sprintf("- **%s**: %s\n", author, strings.TrimSpace(c.Body)))
		}
	}

	if len(in.AttachmentPaths) > 0 {
		sb.WriteString("\n## Attached Files (in worktree)\n\n")
		sb.WriteString("Inspect these local screenshots/files using your file or image reading tools before making changes:\n")
		for _, p := range in.AttachmentPaths {
			rel := normalizeAttachmentPromptPath(in.WorktreePath, p)
			sb.WriteString(fmt.Sprintf("- `%s`\n", rel))
		}
	}

	if in.IsRecovery {
		sb.WriteString("\n> **Recovery Note:** A previous run for this task was interrupted unexpectedly (e.g. worker restart or disconnect). Inspect `git status`, `git diff`, and existing files in this worktree first so you build cleanly on any partial progress without redoing completed work.\n")
	}

	sb.WriteString("\nPlease implement the requested task in this worktree, run relevant tests/checks, and finish with the `aptask-result` JSON block.\n")
	return sb.String()
}

func buildRecoveryResumePrompt(in PromptInput) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# aptask Recovery for Task #%d: %s\n\n", in.Task.SeqNum, strings.TrimSpace(in.Task.Title)))
	sb.WriteString("The previous worker run was interrupted unexpectedly (for example, due to a worker restart, machine reboot, or lost connection).\n\n")
	sb.WriteString("Your git worktree and prior AI conversation context have been preserved. Please:\n")
	sb.WriteString("1. Inspect the current `git status`, `git diff`, and files in this worktree to see what is already done.\n")
	sb.WriteString("2. Continue seamlessly from where you left off without redoing already-completed work.\n")
	sb.WriteString("3. Verify your changes with relevant build/test commands.\n\n")

	// Include any user comments posted since the previous run started (or after the last AI comment).
	followUps := collectFollowUpUserComments(in.Comments, in.PreviousRunStartedAt)
	if len(followUps) > 0 {
		sb.WriteString("Additional reviewer comments posted while the worker was running or offline:\n\n")
		for _, c := range followUps {
			author := "Reviewer"
			if c.AuthorName != "" {
				author = c.AuthorName
			}
			sb.WriteString(fmt.Sprintf("**%s:**\n%s\n\n", author, strings.TrimSpace(c.Body)))
		}
	}

	if len(in.AttachmentPaths) > 0 {
		sb.WriteString("Attached screenshots/files available in this worktree:\n")
		for _, p := range in.AttachmentPaths {
			rel := normalizeAttachmentPromptPath(in.WorktreePath, p)
			sb.WriteString(fmt.Sprintf("- `%s`\n", rel))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("Continue working strictly inside this worktree on branch `")
	sb.WriteString(in.BranchName)
	sb.WriteString("`, verify your changes, and conclude with the `aptask-result` JSON block.\n")
	return sb.String()
}

func buildResumePrompt(in PromptInput) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# aptask Follow-Up for Task #%d: %s\n\n", in.Task.SeqNum, strings.TrimSpace(in.Task.Title)))

	followUps := collectFollowUpUserComments(in.Comments, in.PreviousRunStartedAt)
	if len(followUps) == 0 {
		// Fallback to the most recent user comment (never an AI comment) if timestamps weren't provided.
		for i := len(in.Comments) - 1; i >= 0; i-- {
			if in.Comments[i].AuthorType == protocol.CommentAuthorUser {
				followUps = append(followUps, in.Comments[i])
				break
			}
		}
	}

	if len(followUps) > 0 {
		sb.WriteString("The reviewer provided the following response / revision feedback:\n\n")
		for _, c := range followUps {
			author := "Reviewer"
			if c.AuthorName != "" {
				author = c.AuthorName
			}
			sb.WriteString(fmt.Sprintf("**%s:**\n%s\n\n", author, strings.TrimSpace(c.Body)))
		}
	} else {
		sb.WriteString("Please continue and complete this task in the existing worktree.\n\n")
	}

	if len(in.AttachmentPaths) > 0 {
		sb.WriteString("Attached screenshots/files available in this worktree (inspect them with your file/image tools if relevant):\n")
		for _, p := range in.AttachmentPaths {
			rel := normalizeAttachmentPromptPath(in.WorktreePath, p)
			sb.WriteString(fmt.Sprintf("- `%s`\n", rel))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("Continue working strictly inside this worktree on branch `")
	sb.WriteString(in.BranchName)
	sb.WriteString("`, verify your changes, and conclude with the `aptask-result` JSON block.\n")
	return sb.String()
}

// collectFollowUpUserComments returns user comments that arrived since the previous run started
// (covering both post-review replies and queued follow-ups posted while the previous run was still active).
// When previousRunStartedAt is nil, falls back to user comments posted after the latest AI comment.
func collectFollowUpUserComments(comments []protocol.TaskComment, previousRunStartedAt *time.Time) []protocol.TaskComment {
	if len(comments) == 0 {
		return nil
	}
	if previousRunStartedAt != nil && !previousRunStartedAt.IsZero() {
		cutoff := previousRunStartedAt.UTC()
		var out []protocol.TaskComment
		for _, c := range comments {
			if c.AuthorType == protocol.CommentAuthorUser && c.CreatedAt.UTC().After(cutoff) {
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	lastAIIdx := -1
	for i := len(comments) - 1; i >= 0; i-- {
		if comments[i].AuthorType == protocol.CommentAuthorAI {
			lastAIIdx = i
			break
		}
	}
	var out []protocol.TaskComment
	for i := lastAIIdx + 1; i < len(comments); i++ {
		if comments[i].AuthorType == protocol.CommentAuthorUser {
			out = append(out, comments[i])
		}
	}
	return out
}

func normalizeAttachmentPromptPath(worktreePath, p string) string {
	if worktreePath != "" && filepath.IsAbs(p) {
		if r, err := filepath.Rel(worktreePath, p); err == nil && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
	}
	return filepath.ToSlash(p)
}

var (
	aptaskResultBlockRe = regexp.MustCompile("(?s)```aptask-result\\s*\\n(.*?)\\n?```")
	genericJSONBlockRe  = regexp.MustCompile("(?s)```(?:json)?\\s*\\n(\\{.*?\\})\\s*\\n?```")
)

// ParseOutcome extracts the final structured aptask-result block from an agent's output.
// If the model omits the structured block, it falls back gracefully to OutcomeCompleted.
func ParseOutcome(finalText string, fallbackSeq int, fallbackTitle string) ParsedOutcome {
	defaultCommit := DefaultCommitMessage(fallbackSeq, fallbackTitle)

	// 1. Prefer the last explicit ```aptask-result``` block.
	if matches := aptaskResultBlockRe.FindAllStringSubmatch(finalText, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if out, ok := decodeOutcomeJSON(matches[i][1], defaultCommit); ok {
				return out
			}
		}
	}

	// 2. Fallback to the last ```json``` block that looks like an aptask result payload.
	if matches := genericJSONBlockRe.FindAllStringSubmatch(finalText, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if out, ok := decodeOutcomeJSON(matches[i][1], defaultCommit); ok {
				return out
			}
		}
	}

	// 3. Fallback if the entire finalText is raw JSON.
	if trimmed := strings.TrimSpace(finalText); strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if out, ok := decodeOutcomeJSON(trimmed, defaultCommit); ok {
			return out
		}
	}

	// 4. Graceful plain-text fallback.
	summary := strings.TrimSpace(finalText)
	if summary == "" {
		summary = "Completed task changes."
	}
	if len(summary) > 4000 {
		summary = summary[:4000] + "\n\n...(truncated)"
	}
	return ParsedOutcome{
		Status:        OutcomeCompleted,
		Summary:       summary,
		CommitMessage: defaultCommit,
		Structured:    false,
	}
}

func decodeOutcomeJSON(raw, defaultCommit string) (ParsedOutcome, bool) {
	var parsed ParsedOutcome
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed); err != nil {
		return ParsedOutcome{}, false
	}

	status := OutcomeStatus(strings.ToLower(strings.TrimSpace(string(parsed.Status))))
	switch status {
	case OutcomeCompleted, OutcomeNeedsInput:
		parsed.Status = status
	default:
		return ParsedOutcome{}, false
	}

	parsed.ShortSummary = strings.TrimSpace(parsed.ShortSummary)
	parsed.Summary = strings.TrimSpace(parsed.Summary)
	parsed.Question = strings.TrimSpace(parsed.Question)
	parsed.CommitMessage = sanitizeCommitMessage(parsed.CommitMessage, defaultCommit)
	if len(parsed.Attachments) > 0 {
		seen := make(map[string]struct{}, len(parsed.Attachments))
		cleanAtts := make([]string, 0, len(parsed.Attachments))
		for _, rawPath := range parsed.Attachments {
			p := strings.TrimSpace(rawPath)
			if p == "" {
				continue
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			cleanAtts = append(cleanAtts, p)
		}
		parsed.Attachments = cleanAtts
	}
	parsed.Structured = true

	if parsed.Status == OutcomeNeedsInput && parsed.Question == "" {
		if parsed.Summary != "" {
			parsed.Question = parsed.Summary
		} else {
			parsed.Question = "The AI agent requested clarification before continuing."
		}
	}
	if parsed.Status == OutcomeCompleted && parsed.Summary == "" {
		if parsed.ShortSummary != "" {
			parsed.Summary = parsed.ShortSummary
		} else {
			parsed.Summary = "Completed task changes."
		}
	}
	return parsed, true
}

// DefaultCommitMessage produces a clean commit subject such as "feat(task-#42): Fix login crash".
func DefaultCommitMessage(seq int, title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		t = "implement task changes"
	}
	if seq > 0 {
		return truncateSingleLine(fmt.Sprintf("feat(task-#%d): %s", seq, t), 72)
	}
	return truncateSingleLine(fmt.Sprintf("feat: %s", t), 72)
}

func sanitizeCommitMessage(msg, fallback string) string {
	msg = strings.TrimSpace(msg)
	if idx := strings.IndexAny(msg, "\r\n"); idx >= 0 {
		msg = strings.TrimSpace(msg[:idx])
	}
	if msg == "" {
		return fallback
	}
	return msg
}
