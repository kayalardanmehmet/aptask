# System Architecture — aptask

## 1. High-Level Topology

```mermaid
flowchart LR
    subgraph Clients["Mobile & Desktop"]
        PWA["React + Vite PWA\n(Tailwind, i18n, Web Push)"]
    end

    subgraph ServerHost["Self-Hosted Docker Server"]
        API["Go Server (aptask-server)\nREST API + WebSocket Hub + Static PWA"]
        DB[("SQLite (WAL)")]
        LOCAL[("Local Disk\n/data/uploads (default)")]
        LS["Litestream\n(optional backup profile)"]
        API --> DB
        API --> LOCAL
        DB -.-> LS
    end

    subgraph ObjectStorage["Optional S3 / Cloudflare R2"]
        R2[("S3 / Cloudflare R2\nAttachments + Litestream WAL")]
    end

    subgraph WorkstationA["Developer Machine A"]
        CLIA["aptask daemon (Go)"]
        AGY["agy CLI\n(isolated git worktrees)"]
        CLIA --> AGY
    end

    subgraph WorkstationB["Developer Machine B"]
        CLIB["aptask daemon (Go)"]
        CLAUDE["claude CLI\n(isolated git worktrees)"]
        CLIB --> CLAUDE
    end

    PWA <-->|"HTTPS + WebSocket"| API
    API -.->|"Optional S3 Driver"| R2
    LS -.->|"Continuous WAL Replication"| R2
    CLIA <-->|"Persistent WebSocket + HTTP"| API
    CLIB <-->|"Persistent WebSocket + HTTP"| API
```

---

## 2. Monorepo Directory Layout

```text
aptask/
├── .github/workflows/          # CI pipeline (Go & Web PWA build verification)
├── docs/                       # Living project memory (PRD, Architecture, ADRs, Roadmap, Progress)
├── cmd/
│   ├── server/                 # Go API + WebSocket + Static PWA server (aptask-server)
│   └── aptask/                 # Go local CLI & background worker daemon (aptask)
├── internal/
│   ├── protocol/               # Shared Go domain models & WebSocket event envelopes
│   ├── server/                 # HTTP handlers, Auth, SQLite store, WS Hub, Storage, WebPush
│   │   └── storage/            # Pluggable storage interface: local disk (default) & S3/R2
│   └── cli/                    # Config, WS client, Worktree manager, Runners, OS Service
│       ├── runner/             # Unified Runner interface: agy.go & claude.go adapters
│       ├── worktree/           # Git worktree creation, env copy, setup, GitHub PR & cleanup
│       └── service/            # macOS launchd & Linux systemd user service management
├── web/                        # React + TypeScript + Vite + Tailwind CSS PWA (with i18n)
├── deploy/
│   ├── Dockerfile              # Multi-stage build (Web PWA + static Go binary)
│   ├── docker-compose.yml      # Zero-config default + optional `backup` profile for Litestream
│   ├── litestream.yml          # SQLite -> S3 / Cloudflare R2 continuous replication config
│   └── .env.example            # Clean, generic environment variable template
├── LICENSE                     # GNU AGPL-3.0
├── CONTRIBUTING.md             # Contributor & adapter authoring guide
├── SECURITY.md                 # Security model & disclosure policy
├── go.mod                      # Root Go module
└── Makefile                    # Build and development tasks
```

---

## 3. Database Schema (SQLite — WAL Mode)

Uses pure-Go SQLite (`modernc.org/sqlite`) with `PRAGMA journal_mode=WAL` and `PRAGMA foreign_keys=ON`—requiring zero CGO and enabling effortless cross-compilation.

- **`users`**: `id`, `email`, `name`, `password_hash`, `role` (`admin`/`member`), `created_at`
- **`sessions`**: `id`, `user_id`, `token_hash`, `expires_at`, `created_at`
- **`workers`**: `id`, `name`, `hostname`, `owner_user_id`, `token_hash`, `status` (`online`/`busy`/`offline`), `max_concurrency`, `last_seen_at`, `created_at`
- **`projects`**: `id`, `name`, `slug`, `description`, `created_at`
- **`components`**: `id`, `project_id`, `name`, `slug`, `repo_url`, `default_branch`, `created_at`
- **`worker_bindings`**: `id`, `worker_id`, `component_id`, `runner_type` (`agy`/`claude`), `local_path`, `updated_at`
- **`tasks`**:
  - `id`, `seq_num` (human-friendly per-project number, e.g. `#42`), `project_id`, `component_id`
  - `title`, `description`, `status`, `priority`, `model_tier` (`default`/`fast`/`balanced`/`deep`)
  - `created_by`, `assigned_worker_id` (nullable), `claimed_by_worker_id` (nullable)
  - `branch_name`, `pr_url`, `ai_session_id`, `runner_type`, `result_summary`, `pending_question`
  - `created_at`, `updated_at`, `started_at`, `completed_at`
- **`task_comments`**: `id`, `task_id`, `author_type` (`user`/`ai`/`system`), `author_id`, `body`, `triggers_resume` (bool), `created_at`
- **`task_attachments`**: `id`, `task_id`, `comment_id` (nullable), `file_name`, `mime_type`, `size_bytes`, `storage_key`, `created_at`
- **`task_runs`**: `id`, `task_id`, `worker_id`, `runner_type`, `model_tier`, `model`, `effort`, `ai_session_id`, `status`, `exit_code`, `started_at`, `finished_at`
- **`task_logs`**: `id`, `run_id`, `task_id`, `stream` (`step`/`stdout`/`stderr`/`system`), `content`, `created_at`
- **`push_subscriptions`**: `id`, `user_id`, `endpoint`, `p256dh`, `auth`, `user_agent`, `created_at`
- **`server_settings`**: `key`, `value`, `updated_at` (VAPID keypair, `default_model_tier`, and centralized `runner_tiers` model/effort mappings)

---

## 4. Pluggable Storage Layer (`local` & `s3`)

To guarantee 30-second zero-cloud self-hosting while supporting cloud object storage in production, `internal/server/storage` defines a minimal `Store` interface:
- **`local` driver (default when `APTASK_STORAGE_DRIVER=local`):** Persists uploaded screenshots/files under `/data/uploads/` on the mounted Docker volume and serves them through authenticated API endpoints.
- **`s3` driver (`APTASK_STORAGE_DRIVER=s3`):** Connects to Cloudflare R2, AWS S3, or MinIO for object storage and presigned transfers.

---

## 5. Real-Time Communication (WebSocket + Atomic HTTP Claim)

1. **Worker Channel (`/api/ws/worker`):** Authenticated with Bearer worker token.
   - `Server -> Worker`: `task.available`, `task.cancel`, `worktree.cleanup`
   - `Worker -> Server`: `worker.hello`, `worker.heartbeat`, `task.log_batch`
   - **Atomic Task Claiming:** When notified (or on reconnect), workers claim tasks via an atomic SQLite transaction (`POST /api/worker/tasks/claim`) preventing race conditions when multiple workers watch the same component.
2. **Web Client Channel (`/api/ws/client`):** Authenticated via session cookie/token.
   - `Server -> PWA`: `task.updated`, `task.log_appended`, `worker.status_changed`, `comment.created`, `attachment.created`, `attachment.deleted`, `settings.updated`

---

## 6. Git Worktree & Local Repository Config (`.aptask.json`)

```json
{
  "component_id": "cmp_...",
  "runner": "agy",
  "extra_args": [],
  "copy_files": [".env", ".env.local"],
  "setup_command": "npm install",
  "auto_pr": true,
  "timeout_minutes": 30
}
```

### Execution Pipeline
1. **Worktree Provisioning:** Fetch the component's `default_branch` (managed centrally in Project Settings) from `origin`. Create `~/.aptask/worktrees/<component-slug>/task-<id>` on branch `aptask/task-<seq>-<slug>` (or reuse existing worktree when resuming a `needs_input` / `in_review` task).
2. **Environment Bootstrap:** Copy listed `copy_files` from the primary repo checkout into the worktree and run `setup_command` on initial creation.
3. **Attachments Sync:** Download any task/comment attachments into `.aptask/attachments/` (excluded via `.git/info/exclude`) and inject their local paths into the AI prompt.
4. **AI CLI Execution:** Run selected adapter (`agy` or `claude`) with structured output instructions, timeout context, and process-group signal handling.
5. **Delivery & PR Creation:**
   - If the AI requests clarification -> transition task to `needs_input` and store question.
   - If completed -> commit changes, push branch to `origin`, optionally open a GitHub PR via `gh pr create` (or GitHub REST API token / compare URL fallback if `gh` is not installed), and transition task to `in_review`.
6. **Automatic Disk Cleanup:** When a task moves to `done` or `cancelled`, the worker executes `git worktree remove --force` so build artifacts (`node_modules`, etc.) never accumulate on disk.

---

## 7. AI CLI Runner Adapters (`agy` & `claude`)

Both adapters implement `internal/cli/runner.Runner`:

### Guardrails Injected into System Instructions
- Operate strictly within the current `git worktree` directory; never modify parent directories or the primary checkout.
- Never run `git push --force`, never push directly to `main`/`master`, and never execute destructive external infrastructure commands.
- Conclude every run with a machine-readable result block (`status: completed | needs_input`, `summary`, `question`, `commit_message`).

### Command Invocations
- **Antigravity CLI (`agy`):**
  - Initial run: `agy --output-format stream-json --dangerously-skip-permissions --disable-slash-commands -p="<prompt>"`
  - Resume run: `agy --output-format stream-json --dangerously-skip-permissions --disable-slash-commands --conversation <session_id> -p="<prompt>"`
  - Interactive attach: `agy --conversation <session_id>`
- **Claude Code CLI (`claude`):**
  - Initial run: `claude -p --verbose --output-format stream-json --dangerously-skip-permissions "<prompt>"`
  - Resume run: `claude -p --verbose --output-format stream-json --dangerously-skip-permissions --resume <session_id> "<prompt>"`
  - Interactive attach: `claude --resume <session_id>`
