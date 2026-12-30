# Development Progress — aptask

## Current Status
- **Active Phase:** Phase 7 — Agent-Agnostic Model Tiers & Run Observability (Completed)
- **Last Updated:** 2026-12-31

## Phase Summary
| Phase | Title | Status |
|---|---|---|
| Phase 0 | Project Memory, OSS Governance & Monorepo Foundation | ✅ Completed |
| Phase 1 | Core Go Server, SQLite Schema & Authentication | ✅ Completed |
| Phase 2 | WebSocket Hub, CLI Daemon Core & Git Worktree Manager | ✅ Completed |
| Phase 3 | `agy` & `claude` Adapters, PR Automation & OS Service | ✅ Completed |
| Phase 4 | Web & Mobile PWA Interface (Multi-Language) | ✅ Completed |
| Phase 5 | Attachments (`local` + `S3/R2`) & Web Push Notifications | ✅ Completed |
| Phase 6 | Production Docker Packaging, Releases & E2E Verification | ✅ Completed |
| Phase 7 | Agent-Agnostic Model Tiers & Run Observability | ✅ Completed |

---

## Completed in Phase 2
- [x] Shared WebSocket event payloads and worker HTTP DTOs (`internal/protocol/ws.go`) using `github.com/coder/websocket`
- [x] Real-time WebSocket Hub (`internal/server/hub.go`, `/api/ws/worker`, `/api/ws/client`) with worker presence, heartbeat watchdog, live log streaming (`task.log_batch` -> `task.log_appended`), remote cancel (`task.cancel`), and cleanup dispatch (`worktree.cleanup`)
- [x] Atomic SQLite task claiming (`POST /api/worker/tasks/claim`) with priority ordering and resume affinity, plus `PATCH /api/worker/tasks/{id}`, `GET /api/worker/tasks/cleanup`, `GET /api/tasks/{id}/logs`, and `POST /api/tasks/{id}/cancel`
- [x] CLI workstation config (`~/.config/aptask/config.json`, mode `0600`), `.aptask.json` repo config, typed HTTP/WS client, and `aptask login`, `init`, `daemon`, `status`, `cleanup` commands
- [x] Git worktree lifecycle manager (`internal/cli/worktree`) with `aptask/task-<seq>-<slug>` branches, `.aptask/` git exclude, path-safe `copy_files`, streamed `setup_command`, idempotent resume reuse, and automatic cleanup on `Done`/`Cancelled`
- [x] Race-enabled integration & end-to-end test suites (`internal/server/ws_test.go`, `internal/cli/worktree/manager_test.go`, `internal/cli/daemon/daemon_test.go`) passing under `go vet` and `go test -race`

---

## Completed in Phase 3
- [x] Minimal server & protocol extensions: `GET /api/worker/tasks/{id}` (exact ID & `#<seq>` resolution) and atomic `ai_comment` persistence/broadcast on `PATCH /api/worker/tasks/{id}`
- [x] Unified `Runner` framework (`internal/cli/runner`) with guardrail system prompts, initial/resume prompt builders, structured `aptask-result` JSON outcome parser (with safe fallback), and Unix process-group isolation (`Setpgid: true` + `SIGTERM -> grace -> SIGKILL`)
- [x] `agy` (`--conversation`) and `claude` (`--resume`) `stream-json` NDJSON adapters with early `conversation_id`/`session_id` capture and formatted live tool/text/stderr streaming
- [x] Automated Git delivery & 3-tier GitHub PR creation (`internal/cli/worktree/delivery.go`, `github.go`, `session.go`): protected-branch guardrail, non-force push, `gh` CLI -> GitHub REST API -> compare URL fallback, and local `.aptask/session.json`
- [x] Real daemon `RunnerExecutor` (`internal/cli/daemon/executor.go`) wiring live batched log streaming, remote cancel preservation, timeout handling, `needs_input`, and `in_review` delivery transitions
- [x] Interactive session takeover (`aptask attach <task-id|#seq>`) and OS background service manager (`aptask service install|uninstall|start|stop|restart|status|logs` for macOS `launchd` and Linux `systemd`)
- [x] Full race-enabled unit and end-to-end test suites (`runner_test.go`, `delivery_test.go`, `service_test.go`, `daemon_test.go`) plus macOS & Linux cross-compilation verification

---

## Completed in Phase 4
- [x] Calm Stone & Petrol OKLCH design system (`web/src/index.css`, `web/src/theme/index.tsx`) with zero-FOUC Light / Dark / System theme switching, WCAG AA contrast (`>= 4.5:1`), and Impeccable Operate-mode polish
- [x] Typed REST API client (`web/src/lib/api.ts`), reconnecting `/api/ws/client` WebSocket manager (`web/src/lib/ws.ts`), History-API router with `?task=` deep links (`web/src/lib/router.ts`), and real-time `AppStore` (`web/src/store/AppStore.tsx`)
- [x] Closed-team Login view, responsive Desktop sidebar + Mobile top/bottom navigation shell, and first-run empty project onboarding
- [x] Unified Project Board (`web/src/components/BoardView.tsx`): 5-column Kanban (with desktop drag-and-drop & quick `Queue` action) + attention-first Mobile List view, Component filter pills, search (`/`), archive toggle, and fast Task Creation modal/sheet (`n`)
- [x] Task Detail Drawer (`web/src/components/TaskDetailDrawer.tsx`): contextual status banners, remote **Stop run**, **Reply & Resume AI / Request Revision**, copyable branch & `aptask attach #<seq>`, safe Markdown renderer, real-time **Live Logs** viewer with stream filters & smart auto-scroll, and **Runs** history
- [x] Live **Workers** presence dashboard with one-time token reveal & CLI setup commands, **Project & Component Settings** CRUD, and admin-aware **Team** directory
- [x] Complete type-checked localization across `en`, `tr`, `de`, and `es` with `Intl.RelativeTimeFormat` timestamps

---

## Completed in Phase 5
- [x] Pluggable attachment storage backend (`internal/server/storage`): zero-config `local` filesystem driver (`APTASK_UPLOADS_DIR`, atomic writes, path-traversal protection) and pure-Go AWS SigV4 `s3` driver (Cloudflare R2, AWS S3, MinIO)
- [x] Attachment REST API & lifecycle (`POST /api/tasks/{id}/attachments`, `GET /api/attachments/{id}`, `DELETE /api/attachments/{id}`, worker-authenticated `GET /api/worker/attachments/{id}`), MIME sniffing with active HTML/SVG blocking, 20 MiB configurable limit, cascading storage cleanup on task/component/project deletion, atomic comment `attachment_ids` linking, and real-time `attachment.created`/`attachment.deleted` WebSocket events
- [x] VAPID Web Push service (`internal/server/push`, `002_server_settings.sql` migration): auto-generated persistent VAPID keys (overridable via `VAPID_*` env vars), subscription management endpoints + one-click test push, async status-transition dispatch for `needs_input`, `in_review`, and `failed` with deep-link URLs (`/projects/<id>?task=<id>`), and automatic `404`/`410` stale endpoint pruning
- [x] CLI attachment sync (`internal/cli/worktree/attachments.go`, `client.DownloadAttachment`, `daemon/executor.go`, `runner/prompt.go`): idempotent, git-excluded sync into `.aptask/attachments/` with stale pruning and multimodal prompt path injection
- [x] Web & Mobile PWA attachment UX (`AttachmentPicker`, `AttachmentGallery` + fullscreen `ImageLightbox`, `PushToggle`, enhanced `sw.js`): desktop clipboard screenshot paste (`Cmd/Ctrl+V`), drag-and-drop, mobile gallery & camera capture, race-free attachment upload flows for task creation & comment resume, and full 4-language (`en`/`tr`/`de`/`es`) localization
- [x] Full race-enabled unit & end-to-end test coverage (`storage_test.go`, `push_test.go`, `attachments_push_test.go`, `attachments_test.go`, `attachments_e2e_test.go`), TypeScript + Vite build, and macOS/Linux cross-compilation verification

---

## Completed in Phase 6
- [x] Production server hardening: injectable build metadata (`protocol.Version`, `Commit`, `BuildDate` via `-ldflags`), built-in `aptask-server -healthcheck` & `-version` flags, `503` degraded DB health status, JSON `404` for unmatched `/api/*` paths, path-traversal guard, and production `Cache-Control` headers (`immutable` for `/assets/*`, `no-cache` for `index.html`, `sw.js`, `manifest.webmanifest`)
- [x] Multi-stage, multi-arch `deploy/Dockerfile` (`~9 MB` final Alpine image with `.dockerignore`, deterministic `npm ci`, OCI labels, and built-in `HEALTHCHECK`), zero-config `deploy/docker-compose.yml` (`default`, `backup`, and `restore` Litestream profiles), updated `deploy/litestream.yml`, and cleaned `deploy/.env.example`
- [x] Cross-platform release automation: `.goreleaser.yaml` (v2) for macOS & Linux (`amd64`/`arm64`) `aptask` CLI and Linux `aptask-server` archives + SHA256 checksums, `.github/workflows/release.yml` (GoReleaser + multi-arch `ghcr.io` Docker image publish on `v*` tags), enhanced `.github/workflows/ci.yml` (`go test -race` + Docker build & `/api/health` container smoke test), and `scripts/install.sh` POSIX installer
- [x] Live end-to-end verification (`scripts/e2e_verify.sh`): verified containerized `aptask-server` healthcheck, static caching, `/api/*` 404, SQLite restart persistence, real git repository + bare `origin` + `aptask daemon` lifecycle with live `agy 1.6.4` (caught & fixed real `-p=<prompt>` flag ordering and `event`/`step_update`/`result.response` NDJSON schema, verified attachment sync, `conversation_id` capture, commit/push, comment resume, and automatic worktree cleanup on `done`) and verified `claude 2.1.330` CLI invocation, `session_id` capture, and structured error reporting
- [x] Self-hosting & production operations guide in `docs/DEPLOYMENT.md` (30-second Docker Compose, Caddy/Nginx HTTPS + WebSockets, Cloudflare R2/S3, Litestream backup & restore, CLI installation) and updated `README.md`

---

## Completed in Phase 7
- [x] Shared protocol & slug transliteration (`internal/protocol/types.go`, `ws.go`, `slug.go`): added `ModelTier`, `TierModelSpec`, `RunnerTierMap`, `WorkspaceSettings` with built-in defaults (`agy`: `gemini-helium`/`gemini-4-neon`/`gemini-4-carbon` @ `high`; `claude`: `haiku`/`sonnet`/`opus` @ `high`), `settings.updated` WS event, removed `model` from `RepoBindingConfig`, and added pure-Go Turkish/Latin transliteration (`Slugify`)
- [x] SQLite migration & centralized server settings (`003_model_tiers.sql`, `store/settings.go`, `handlers_settings.go`, `store/tasks.go`): added `tasks.model_tier` and `task_runs.{model_tier,model,effort}`, admin-managed `GET`/`PATCH /api/settings` with live `settings.updated` broadcast, atomic server-side tier/model/effort resolution in `ClaimNextTask`, live run model refinement in `UpdateTaskByWorker`, and workspace settings in `/api/worker/whoami`
- [x] CLI runners, daemon, worktree & commands (`internal/cli/runner/`, `daemon/`, `worktree/manager.go`, `commands.go`): added `--effort` flag support with `extra_args` deduplication and live `OnModel` capture across `agy` and `claude`, passed server-resolved model/effort through `ExecutionContext` and `RunnerExecutor`, removed `--model` from `aptask init`, displayed workspace tier mappings in `aptask status`, and enabled Turkish/Latin transliteration in `BuildBranchName`
- [x] Web & Mobile PWA (`web/src/`): added **Workspace Settings** (Default Model Tier + per-runner `agy`/`claude` model & effort editor with Reset to defaults and admin-only protection) at the top of the **Settings** view, 4-option `Model tier` pickers in `CreateTaskModal` and `TaskDetailDrawer`, compact `ModelTierBadge` on board cards when non-default, model/tier/effort pills in active run banner and **Runs** tab, live `settings.updated` WS sync, and full 4-locale (`en`/`tr`/`de`/`es`) translations
- [x] Verified with `go vet`, `go test -race ./...`, `npm run build` (`tsc -b && vite build`), Linux `amd64` cross-compilation, and live `agy` (`--model gemini-helium --effort high`) + `claude` (`--model haiku --effort high`) CLI smoke tests

---

## Session Changelog
- **2026-12-31 (Phase 7):** Implemented centralized workspace-level model & effort tiers (`default`/`fast`/`balanced`/`deep`), admin-editable Workspace Settings in the Settings view (`GET`/`PATCH /api/settings` + `settings.updated` WS), removed per-repo `.aptask.json` `model` drift, added `task_runs` model/tier/effort observability with live CLI `stream-json` model capture, and added Turkish/Latin transliteration for clean git branch and project/component slugs.
- **2026-12-30 (Post-v0.1.0 Production Polish, v0.1.1–v0.1.4):** Fixed `aptask init` interactive prompt timeout (`v0.1.1`); added self-updating `aptask update` / `upgrade` with build-time `ReleaseRepo` injection (`v0.1.2`); hardened worktree cleanup on task deletion, setup failure, branch collision, and FVM detection (`v0.1.3`); fixed iOS standalone PWA safe-area insets, long path wrapping, and added one-time standalone PWA push opt-in prompt; implemented bidirectional AI worker attachment uploads (`POST /api/worker/tasks/{id}/attachments`, `aptask-result.attachments`, `.aptask/outputs/` auto-discovery) (`v0.1.4`).
- **2026-12-30 (Phase 6):** Hardened `aptask-server` for production (injectable version `ldflags`, `-healthcheck`, `503` degraded health, JSON `/api/*` 404, SPA cache headers), finalized multi-arch `Dockerfile` + `docker-compose.yml` (`default`/`backup`/`restore` Litestream profiles), added GoReleaser + GitHub Releases + GHCR multi-arch release workflow + `scripts/install.sh` + `docs/DEPLOYMENT.md`, and verified live end-to-end via Docker and real git repositories with `agy` (fixing live `agy 1.6.4` `-p=<prompt>` flag order & `event`/`step_update`/`result` stream-json parsing) and `claude`.
- **2026-12-30 (Phase 5):** Implemented pluggable `local` + pure-Go SigV4 `s3` (Cloudflare R2/S3/MinIO) attachment storage, secure attachment REST APIs with cascading storage cleanup, VAPID Web Push key persistence & async notification dispatcher (`needs_input`/`in_review`/`failed`), CLI `.aptask/attachments/` worktree sync & prompt injection, and PWA clipboard paste / gallery / camera / Lightbox / Web Push controls across all 4 locales (`en`/`tr`/`de`/`es`), verified with `go vet`, `go test -race`, `npm run build`, and Linux cross-compilation.
- **2026-12-30 (Phase 4):** Built the complete multi-language (`en`/`tr`/`de`/`es`) React + TypeScript + Tailwind v4 PWA with Light/Dark Calm Stone & Petrol OKLCH theming, live WebSocket synchronization, Kanban & Mobile List boards, Task Detail drawer with streaming logs and Resume/Stop flows, Workers/Settings/Team management, and verified visually across Desktop & Mobile with Impeccable (`0 anti-patterns`, `0 contrast advisories`).
- **2026-12-30 (Phase 3):** Implemented unified AI CLI `Runner` framework with process-group isolation and guardrails, `agy` & `claude` `stream-json` adapters, automated Git commit/push and 3-tier GitHub PR creation, `RunnerExecutor` daemon wiring, interactive `aptask attach`, and macOS `launchd` / Linux `systemd` background service management with race-tested end-to-end coverage.
- **2026-12-30 (Phase 2):** Implemented real-time WebSocket Hub, worker heartbeat/presence watchdog, atomic task claiming with resume affinity, CLI config/client/commands (`login`, `init`, `daemon`, `status`, `cleanup`), Git Worktree manager, and CLI daemon core with full race-tested end-to-end coverage.
- **2026-12-30 (Phase 1):** Implemented SQLite WAL database layer, migrations, closed-team authentication, worker token verification, and full Project/Component/Task/Comment REST APIs with end-to-end integration tests.
- **2026-12-30 (Phase 0):** Verified headless `stream-json` and session resumption capabilities of `agy` (`--conversation`) and `claude` (`--resume`). Transitioned repository to an **AGPL-3.0** open-source project with English documentation, multi-language PWA (`en`/`tr`/`de`/`es`), and pluggable `local` + `s3` (Cloudflare R2) storage so self-hosters can launch in 30 seconds without cloud dependencies.
