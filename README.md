# aptask

**Turn your always-on developer workstations into an autonomous, agent-agnostic AI task queue.**

`aptask` is a lightweight, self-hosted task management **PWA** paired with a single-binary **Go CLI worker daemon** (`aptask`). Capture bugs, screenshots, and feature tasks from your phone or desktop—and let your local machines pick them up in isolated `git worktree` branches using your preferred AI coding CLI (**Antigravity `agy`**, **Claude Code `claude`**, and extensible runner adapters).

---

## Why aptask?

- **Eliminate Human-in-the-Middle Friction:** Stop messaging teammates on chat, hoping they remember, waiting for them to open a fresh AI terminal session, and re-explaining context. Drop a task (with screenshots) directly into the target component queue.
- **Zero Cloud Environment Pain:** Cloud sandboxes struggle with local toolchains (Xcode/iOS simulators, Android SDKs, private `.env` secrets, local databases). `aptask` runs tasks where your environment already lives: on your own developer machines.
- **Agent-Agnostic by Design:** One teammate can run `claude` on their Mobile workstation while another runs `agy` (Antigravity CLI) on Backend & Web—all coordinated through one unified board.
- **Conflict-Free Git Worktrees:** Every task runs inside an isolated `git worktree` and branch (`aptask/task-...`). Your active working directory is never touched.
- **Human-in-the-Loop Session Continuity:** When an agent needs input (`Needs Input`) or finishes a PR (`In Review`), you get a **PWA Web Push notification**. Reply from your phone to resume the *exact same* AI session and worktree, or run `aptask attach <task-id>` at your desk to take over interactively.
- **30-Second Self-Hosting:** Single Go binary + embedded SQLite (WAL) + local disk storage out of the box, with optional S3 / Cloudflare R2 storage and continuous [Litestream](https://litestream.io/) database replication.

---

## Architecture at a Glance

```text
[Mobile / Desktop PWA]  <── HTTPS + WebSocket + Web Push ──>  [aptask-server (Go + SQLite WAL)]
   (EN / TR / DE / ES)                                                │
                                                  ┌───────────────────┴───────────────────┐
                                           WebSocket                               WebSocket
                                                  ▼                                       ▼
                                    [Workstation A: aptask daemon]          [Workstation B: aptask daemon]
                                     └─ git worktree -> agy CLI              └─ git worktree -> claude CLI
```

---

## Documentation (`docs/`)

All product specifications, architecture designs, decision records, and implementation progress live in [`docs/`](./docs/README.md):

- [docs/PRD.md](./docs/PRD.md) — Product requirements, hierarchy, and task lifecycle state machine
- [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) — System architecture, SQLite schema, WebSocket protocol, storage drivers, and AI CLI runner contracts
- [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) — Production self-hosting, HTTPS reverse proxy, S3/R2, Litestream backup/restore, and CLI onboarding
- [docs/DECISIONS.md](./docs/DECISIONS.md) — Architecture Decision Records (ADRs)
- [docs/ROADMAP.md](./docs/ROADMAP.md) — Phased development roadmap
- [docs/PROGRESS.md](./docs/PROGRESS.md) — Active development tracker and changelog

---

## Quick Start (Development)

```bash
# Build Go server (bin/aptask-server) and CLI (bin/aptask)
make build

# Build everything (React Vite PWA + Go binaries)
make all

# Run locally in development mode
make dev-server   # Go API & WebSocket server on :8080
make dev-web      # Vite PWA dev server on :5173 (proxied to :8080)

# Install CLI binary to ~/.local/bin/aptask
make install-cli
```

## Quick Start (Self-Hosted Docker)

```bash
cd deploy
cp .env.example .env
# Edit .env with your admin email, password, and base URL

# Zero-cloud default (SQLite + local /data/uploads volume):
docker compose up -d

# Or enable continuous SQLite -> Cloudflare R2 / S3 backup via Litestream:
docker compose --profile backup up -d
```

See [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) for prebuilt GHCR images, HTTPS reverse proxy examples (Caddy & Nginx), and Litestream disaster recovery.

## Install the CLI Worker (`aptask`)

```sh
# macOS & Linux (amd64 / arm64) from GitHub Releases:
curl -fsSL https://raw.githubusercontent.com/kayalardanmehmet/aptask/main/scripts/install.sh | sh

# Or build locally from source:
make install-cli
```

---

## Contributing & Security

- Contributions, translations, and new AI CLI runner adapters are welcome! See [CONTRIBUTING.md](./CONTRIBUTING.md).
- For security guidelines and private vulnerability reporting, see [SECURITY.md](./SECURITY.md).

## License

Copyright (C) 2026 `aptask` contributors.
Licensed under the [GNU Affero General Public License v3.0 (AGPL-3.0)](./LICENSE).
