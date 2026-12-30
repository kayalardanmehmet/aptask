# Development Roadmap — aptask

Development is structured into 7 incremental, end-to-end verifiable phases.

---

## Phase 0: Project Memory, OSS Governance & Monorepo Foundation ✅
- [x] Finalize product & architecture decisions (`/grill-me` design review + OSS governance)
- [x] Create living project memory in `docs/` (`PRD`, `ARCHITECTURE`, `DECISIONS`, `ROADMAP`, `PROGRESS`)
- [x] Add `AGPL-3.0` `LICENSE`, `CONTRIBUTING.md`, `SECURITY.md`, and GitHub Actions CI (`.github/workflows/ci.yml`)
- [x] Scaffold Go module (`cmd/server`, `cmd/aptask`, `internal/protocol`), React + Vite + Tailwind PWA (`web/` with `i18n`), and zero-config Docker + optional Litestream (`deploy/`)

---

## Phase 1: Core Go Server, SQLite Schema & Authentication ✅
- [x] Pure-Go SQLite (`modernc.org/sqlite`) connection in WAL mode with embedded SQL migrations
- [x] Initial administrator bootstrap via environment variables (`APTASK_ADMIN_EMAIL`, `APTASK_ADMIN_PASSWORD`)
- [x] Session authentication (long-lived HTTP-only cookie / bearer token) & team member management endpoints
- [x] Worker registration / token minting & CLI authentication verification endpoint
- [x] REST CRUD endpoints for `Projects`, `Components`, `Tasks`, and `Task Comments`

---

## Phase 2: WebSocket Hub, CLI Daemon Core & Git Worktree Manager ✅
- [x] Real-time WebSocket Hub (`/api/ws/worker` and `/api/ws/client`)
- [x] Worker online/busy presence, heartbeat tracking, and atomic task claiming (`POST /api/worker/tasks/claim`)
- [x] CLI configuration store (`~/.config/aptask/config.json`), `aptask login`, and interactive `aptask init`
- [x] `git worktree` lifecycle manager: branch creation, `copy_files`, `setup_command`, and automatic cleanup on `Done` / `Cancelled`

---

## Phase 3: AI CLI Runner Adapters (`agy` & `claude`), PR Automation & OS Service ✅
- [x] Unified `Runner` interface with guardrail system prompts, process-group management, and execution timeouts
- [x] `agy` adapter (`stream-json` event parser, `conversation_id` capture, `--conversation` resumption)
- [x] `claude` adapter (`stream-json` event parser, `session_id` capture, `--resume` resumption)
- [x] Live batched step/log streaming (`task.log_batch`) and remote task cancellation (`task.cancel`)
- [x] Automated commit, branch push, and GitHub PR creation (`gh` CLI + GitHub REST API / compare link fallback)
- [x] Interactive local session takeover via `aptask attach <task-id>`
- [x] Background OS daemon installer (`aptask service install|start|stop|status|logs` for macOS `launchd` and Linux `systemd`)

---

## Phase 4: Web & Mobile PWA Interface (Multi-Language) ✅
- [x] Login view, Team & Worker status dashboard, and Project -> Component settings UI
- [x] Unified Project Board (Kanban & Mobile List views) with quick Component filter pills
- [x] Fast task creation modal/sheet (`Backlog` vs immediate `Ready`, priority, component, worker assignment)
- [x] Task detail drawer/page: live streaming AI logs, branch/PR links, comment & **Resume / Revise** flow, and remote **Stop** button
- [x] Full localization across `en`, `tr`, `de`, and `es`

---

## Phase 5: Attachments (`local` + `S3/R2`) & Web Push Notifications ✅
- [x] Pluggable storage backend (`local` `/data/uploads` driver + `s3` Cloudflare R2 / AWS S3 driver)
- [x] Mobile gallery/camera upload and desktop clipboard image paste in task creation & comments
- [x] CLI attachment sync into `.aptask/attachments/` inside the active worktree for multimodal AI inspection
- [x] VAPID Web Push subscription & notification dispatcher (`Needs Input`, `In Review`, `Failed`)

---

## Phase 6: Production Docker Packaging, Releases & End-to-End Verification ✅
- [x] Production multi-stage `Dockerfile` and `docker-compose.yml` (`default` zero-config + `backup`/`restore` Litestream profiles)
- [x] Cross-platform CLI & container release automation (GoReleaser, GitHub Releases for macOS & Linux, multi-arch GHCR Docker images, `scripts/install.sh`)
- [x] End-to-end verification across containerized `aptask-server` and real git repositories with `agy` and `claude`

---

## Phase 7: Agent-Agnostic Model Tiers (`Default` / `Fast` / `Balanced` / `Deep`) & Run Observability ✅
- [x] Task-level `model_tier` (`default`, `fast`, `balanced`, `deep`) stored in SQLite and selectable in task creation & detail UI (100% backwards-compatible with existing workers)
- [x] Admin-configurable workspace default model tier (`fast` / `balanced` / `deep`) and per-runner (`agy` & `claude`) model + effort mappings persisted in `server_settings` and manageable from **Settings → Workspace Settings** (centralized single source of truth; removed local `.aptask.json` `model` overrides)
- [x] Server-side tier/model/effort resolution on claim (`agy`: `gemini-helium`/`gemini-4-neon`/`gemini-4-carbon` @ `high`; `claude`: `haiku`/`sonnet`/`opus` @ `high`) with `--model` and `--effort` CLI runner support
- [x] Record the effective tier, actual resolved model, and effort used for each run in `task_runs` (with live `stream-json` model capture) and display them in the Task Detail / Runs UI
- [x] Polish: Latin/Turkish transliteration for clean git branch & project/component slugs (e.g. `ç→c`, `ğ→g`, `ı/İ→i`, `ö→o`, `ş→s`, `ü→u`)
