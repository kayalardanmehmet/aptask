# Product Requirements Document (PRD) — aptask

## 1. Vision & Problem Statement

Engineering teams adopting full AI-driven development face a recurring coordination bottleneck: bugs and feature tweaks discovered while testing (often on mobile or away from the desk) are sent over chat messages, forgotten mid-flow, or delayed due to the friction of opening a fresh AI session and re-explaining context.

**aptask** solves this by combining:
1. A **lightweight, installable Web PWA** (desktop & mobile responsive, multi-language) for capturing tasks, screenshots, and review feedback.
2. An **autonomous single-binary CLI worker daemon (`aptask`)** running on each developer's workstation that claims queued tasks, executes them in isolated `git worktree` branches via the developer's preferred local AI CLI (`agy` or `claude`), pushes branches/PRs, and streams live progress back to the PWA.

### Key Value Propositions
- **Zero Lost Context:** Every bug or request enters a structured component queue instead of getting buried in chat apps.
- **Zero Cloud Environment Setup:** Tasks run on the developer's own machine where SDKs (Xcode, Android, Node, Go, Docker) and local tools already work.
- **Agent-Agnostic:** Different machines/teammates can use `agy` (Antigravity CLI), `claude` (Claude Code CLI), or future community adapters seamlessly.
- **Controlled Autonomy:** Isolated worktrees, strict guardrails, human review (`In Review`), interactive clarification (`Needs Input`), and instant session takeover (`aptask attach`).

---

## 2. Core Hierarchy & Concepts

- **Team (Closed-Invite Model):** Public sign-up is disabled. On initial server startup, the administrator account is bootstrapped from environment variables; additional teammates are created/invited from inside the platform.
- **Project:** Top-level product workspace (e.g., `Commerce Platform`, `aptask`).
- **Component (Target Repository):** Individual repositories under a Project (e.g., `Backend`, `Web`, `Mobile`). Single-repo projects automatically get a default component. The PWA presents a unified project board with instant component filter pills (`All | Backend | Web | Mobile`).
- **Worker:** An instance of the `aptask` CLI daemon running on a developer workstation. A single worker can bind to multiple components on that machine and processes tasks sequentially by default (`concurrency: 1`, configurable).

---

## 3. Task Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> Backlog: Created as draft
    [*] --> Ready: Created directly into queue
    Backlog --> Ready: Marked ready for execution
    Ready --> InProgress: Claimed by an eligible CLI Worker
    InProgress --> NeedsInput: AI asks a clarifying question
    InProgress --> InReview: Code committed, branch pushed (+ optional GitHub PR)
    InProgress --> Failed: Error / Timeout / Cancelled mid-run
    NeedsInput --> Ready: Answered in PWA (resumes same AI session & worktree)
    InReview --> Ready: Revision requested in PWA (resumes same AI session & worktree)
    InReview --> Done: Approved / Merged (local worktree auto-cleaned)
    Failed --> Ready: Retried or resumed with guidance
    Backlog --> Cancelled: Cancelled
    Ready --> Cancelled: Cancelled
    InReview --> Cancelled: Cancelled (local worktree auto-cleaned)
```

### Status Definitions
- **`backlog`:** Rough note or draft; ignored by workers until promoted to `ready`.
- **`ready`:** Queued for execution by an online worker bound to the task's component.
- **`in_progress`:** Claimed by a worker; AI CLI is actively working inside the task's isolated `git worktree`.
- **`needs_input`:** AI paused due to ambiguity and posted a question for the team (triggers Web Push notification).
- **`in_review`:** AI committed changes, pushed the remote branch (and optionally opened a GitHub PR), and posted a structured summary (triggers Web Push notification).
- **`done`:** Accepted/merged; triggers automatic cleanup of the local `git worktree` directory on the worker machine.
- **`failed`:** Timed out, errored, or stopped remotely by a user; worktree and AI session ID are preserved for inspection or resumption (triggers Web Push notification).
- **`cancelled`:** Discarded task; triggers automatic cleanup of any local `git worktree`.

---

## 4. Feature Scope

### 4.1. Web & Mobile PWA
- **Installable Home-Screen PWA:** Full standalone display on iOS, Android, and desktop with long-lived authenticated sessions.
- **Multi-Language UI (`i18n`):** Built-in localization starting with English (`en`), Turkish (`tr`), German (`de`), and Spanish (`es`), with automatic browser detection and one-click language switching.
- **Web Push Notifications (VAPID):** Real-time mobile/desktop notifications when tasks transition to `in_review`, `needs_input`, or `failed`.
- **Fast Task Creation:**
  - Select Project & Component (`Backend`, `Web`, `Mobile`), title, Markdown description, priority (`low`, `normal`, `high`, `urgent`), optional target worker assignment, and initial status (`Backlog` vs `Ready`).
  - **Image & Screenshot Attachments:** Upload from mobile gallery/camera or paste directly from clipboard; CLI downloads attachments into the worktree so multimodal AI agents inspect them directly.
- **Live Execution & Remote Control:**
  - Online/busy status indicators for connected workers.
  - Real-time streaming of AI agent steps and logs while `in_progress`.
  - Remote **Stop / Cancel** button to terminate an active run cleanly.
  - Comment & **Resume / Revise** workflow on `needs_input` and `in_review` tasks that continues the exact same AI conversation ID and worktree.

### 4.2. Local CLI Daemon (`aptask`)
- `aptask login`: Authenticate the workstation with an `aptask-server` URL and worker token (`~/.config/aptask/config.json`).
- `aptask init`: Run inside a local git repository to bind it to a Project Component, choose the AI runner (`agy` or `claude`), base branch, untracked files to copy (e.g., `.env`), post-worktree setup command (e.g., `npm install`, `flutter pub get`), GitHub auto-PR toggle, and execution timeout.
- `aptask daemon`: Run the worker daemon loop in the foreground.
- `aptask service install | start | stop | status | logs`: Install and manage `aptask` as an automatic OS background service (macOS `launchd` LaunchAgent and Linux `systemd` user service).
- `aptask status`: Display bound components, active task status, and local worktrees.
- `aptask attach <task-id>`: Enter the task's `git worktree` and launch `agy --conversation <id>` or `claude --resume <id>` interactively in the terminal.
- `aptask cleanup`: Prune completed or orphaned local worktree directories.
