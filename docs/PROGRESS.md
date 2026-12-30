# Development Progress — aptask

## Current Status
- **Active Phase:** Phase 3 — AI CLI Runner Adapters (`agy` & `claude`), PR Automation & OS Service (Ready to Start)
- **Last Updated:** 2026-12-30

## Phase Summary
| Phase | Title | Status |
|---|---|---|
| Phase 0 | Project Memory, OSS Governance & Monorepo Foundation | ✅ Completed |
| Phase 1 | Core Go Server, SQLite Schema & Authentication | ✅ Completed |
| Phase 2 | WebSocket Hub, CLI Daemon Core & Git Worktree Manager | ✅ Completed |
| Phase 3 | `agy` & `claude` Adapters, PR Automation & OS Service | 🔜 Next |
| Phase 4 | Web & Mobile PWA Interface (Multi-Language) | ⏳ Pending |
| Phase 5 | Attachments (`local` + `S3/R2`) & Web Push Notifications | ⏳ Pending |
| Phase 6 | Production Docker Packaging, Releases & E2E Verification | ⏳ Pending |

---

## Completed in Phase 2
- [x] Shared WebSocket event payloads and worker HTTP DTOs (`internal/protocol/ws.go`) using `github.com/coder/websocket`
- [x] Real-time WebSocket Hub (`internal/server/hub.go`, `/api/ws/worker`, `/api/ws/client`) with worker presence, heartbeat watchdog, live log streaming (`task.log_batch` -> `task.log_appended`), remote cancel (`task.cancel`), and cleanup dispatch (`worktree.cleanup`)
- [x] Atomic SQLite task claiming (`POST /api/worker/tasks/claim`) with priority ordering and resume affinity, plus `PATCH /api/worker/tasks/{id}`, `GET /api/worker/tasks/cleanup`, `GET /api/tasks/{id}/logs`, and `POST /api/tasks/{id}/cancel`
- [x] CLI workstation config (`~/.config/aptask/config.json`, mode `0600`), `.aptask.json` repo config, typed HTTP/WS client, and `aptask login`, `init`, `daemon`, `status`, `cleanup` commands
- [x] Git worktree lifecycle manager (`internal/cli/worktree`) with `aptask/task-<seq>-<slug>` branches, `.aptask/` git exclude, path-safe `copy_files`, streamed `setup_command`, idempotent resume reuse, and automatic cleanup on `Done`/`Cancelled`
- [x] Race-enabled integration & end-to-end test suites (`internal/server/ws_test.go`, `internal/cli/worktree/manager_test.go`, `internal/cli/daemon/daemon_test.go`) passing under `go vet` and `go test -race`

---

## Next Up (Phase 3)
1. Unified `Runner` interface with guardrail system prompts, process-group isolation, and execution timeouts
2. `agy` (`--conversation`) and `claude` (`--resume`) `stream-json` adapters
3. Automated commit, branch push, GitHub PR creation (`gh` CLI + REST/compare fallback), `aptask attach`, and OS service installer (`launchd` / `systemd`)

---

## Session Changelog
- **2026-12-30 (Phase 2):** Implemented real-time WebSocket Hub, worker heartbeat/presence watchdog, atomic task claiming with resume affinity, CLI config/client/commands (`login`, `init`, `daemon`, `status`, `cleanup`), Git Worktree manager, and CLI daemon core with full race-tested end-to-end coverage.
- **2026-12-30 (Phase 1):** Implemented SQLite WAL database layer, migrations, closed-team authentication, worker token verification, and full Project/Component/Task/Comment REST APIs with end-to-end integration tests.
- **2026-12-30 (Phase 0):** Verified headless `stream-json` and session resumption capabilities of `agy` (`--conversation`) and `claude` (`--resume`). Transitioned repository to an **AGPL-3.0** open-source project with English documentation, multi-language PWA (`en`/`tr`/`de`/`es`), and pluggable `local` + `s3` (Cloudflare R2) storage so self-hosters can launch in 30 seconds without cloud dependencies.
