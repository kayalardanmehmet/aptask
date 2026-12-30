# Architecture Decision Records (ADR) — aptask

This log records all foundational product and engineering decisions established for `aptask`.

| ID | Topic | Decision | Rationale |
|---|---|---|---|
| **ADR-01** | Git Isolation | Dedicated `git worktree` + branch (`aptask/task-...`) per task | Eliminates file and branch collisions while developers actively code in their main checkout. |
| **ADR-02** | Task Delivery | Auto-commit + branch push + optional GitHub PR, then `In Review` | Preserves human oversight while delivering review-ready branches/PRs automatically. |
| **ADR-03** | Worktree Bootstrap | Configurable `copy_files` (e.g. `.env`) + `setup_command` per binding | Ensures gitignored env files and dependencies are present inside fresh worktrees before the AI runs. |
| **ADR-04** | Task Lifecycle | `Backlog -> Ready -> In Progress -> Needs Input / In Review -> Done (+ Failed / Cancelled)` | Supports both quick rough drafts (`Backlog`) and immediate one-tap execution (`Ready`). |
| **ADR-05** | Iterative Resume & Attach | Resume same worktree + AI session ID via Web comments, plus local `aptask attach` | Both `agy` (`--conversation`) and `claude` (`--resume`) support session continuity without losing context. |
| **ADR-06** | Multimodal Attachments | First-class screenshot/file uploads synced into `.aptask/attachments/` | Visual bug reports from mobile/desktop testing are inspected directly by multimodal AI CLI agents. |
| **ADR-07** | Worker Concurrency | Multi-component bindings per worker; sequential execution (`concurrency: 1` default) | Protects workstation CPU/RAM and AI quota limits while serving multiple repositories cleanly. |
| **ADR-08** | Live Logs & Notifications | Real-time WebSocket log streaming + installable PWA + VAPID Web Push | Provides mobile visibility and immediate alerts when tasks finish, fail, or ask a question. |
| **ADR-09** | Autonomous Guardrails | Autonomous mode inside worktrees + custom CLI flags + timeouts + guardrail rules | Prevents unattended runs from hanging on permission prompts while blocking destructive actions. |
| **ADR-10** | Self-Hosted Deployment | Single-container Docker server (`Go + Static PWA`) | Simple, fast, native WebSockets with minimal resource footprint on any Linux VPS. |
| **ADR-11** | Language & Stack | **Go** for API Server & CLI Daemon; **React + Vite + TypeScript + Tailwind CSS** for PWA | Compiles into dependency-free ~10MB static binaries for worker machines; clean modern PWA frontend. |
| **ADR-12** | Database & Backup | **SQLite (WAL mode)** + optional **Litestream** continuous replication to S3 / Cloudflare R2 | Sub-millisecond local queries, zero separate DB server overhead, and continuous off-site backup when enabled. |
| **ADR-13** | Authentication | Closed-team model (no public signup; env-bootstrapped admin, team invites, worker tokens) | Secure by default for private engineering teams without multi-tenant SaaS bloat. |
| **ADR-14** | Disk & OS Daemon | Auto-remove worktree on `Done`/`Cancelled` + `aptask service` (`launchd` & `systemd`) | Prevents disk exhaustion from build directories and ensures workers start automatically on boot. |
| **ADR-15** | Git Hosting Integration | GitHub (`gh` CLI with GitHub REST API / compare URL fallback) | Works seamlessly whether or not `gh` CLI is installed on the workstation. |
| **ADR-16** | Project Hierarchy | Top-level `Project` containing multiple `Components` (`Backend`, `Web`, `Mobile`) | Unifies multi-repo products onto one filterable board while mapping each local folder to its component. |
| **ADR-17** | Open Source Governance | Licensed under **GNU AGPL-3.0**, 100% English repo/docs, zero personal/hardcoded data | Protects open-source freedom against closed-source SaaS forks and welcomes global contributors. |
| **ADR-18** | Zero-Config Storage | Pluggable storage: `local` filesystem (`/data/uploads`) default + `s3` (Cloudflare R2 / S3 / MinIO) | Lets anyone try `aptask` via `docker compose up` in 30 seconds without opening a cloud storage account. |
| **ADR-19** | Internationalization (`i18n`) | Multi-language Web PWA (`en`, `tr`, `de`, `es` out of the box, type-checked dictionaries) | Makes the UI accessible globally while giving native English and Turkish experiences from Day 1. |
| **ADR-20** | Centralized Model Tiers & Effort | Task-level `model_tier` (`default`/`fast`/`balanced`/`deep`) resolved centrally from workspace `server_settings` per runner (`agy`: `gemini-helium`/`gemini-4-neon`/`gemini-4-carbon` @ `high`; `claude`: `haiku`/`sonnet`/`opus` @ `high`); removed local `.aptask.json` `model` field | Prevents per-workstation drift, lets admins tune both model and reasoning effort from the Web/Mobile UI with instant effect across all workers, and keeps full run-level observability in `task_runs`. |
