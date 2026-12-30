# Contributing to aptask

Thank you for your interest in contributing to **aptask**! We welcome bug reports, feature suggestions, documentation improvements, UI translations, and new AI CLI runner adapters.

## Monorepo Overview

- `cmd/server` & `internal/server` — Go HTTP API, SQLite (WAL) store, WebSocket hub, storage drivers (`local` / `s3`), and VAPID Web Push notifications.
- `cmd/aptask` & `internal/cli` — Cross-platform Go worker daemon, `git worktree` lifecycle manager, OS service installer (`launchd` / `systemd`), and AI CLI runner adapters.
- `internal/protocol` — Shared Go data models and WebSocket message contracts.
- `web/` — React + TypeScript + Vite + Tailwind CSS installable PWA with built-in multi-language (`i18n`) support.
- `docs/` — Living project memory (`PRD.md`, `ARCHITECTURE.md`, `DECISIONS.md`, `ROADMAP.md`, `PROGRESS.md`).

## Prerequisites

- **Go** `1.25+`
- **Node.js** `22+` and `npm`
- **Git** `2.30+` (for `git worktree` support)

## Local Development

```bash
# 1. Install frontend dependencies
cd web && npm install && cd ..

# 2. Run Go API server (http://localhost:8080)
make dev-server

# 3. In a second terminal, run Vite dev server (http://localhost:5173)
make dev-web

# 4. Build everything (PWA + Server + CLI binaries)
make all
```

## Adding a New AI CLI Runner Adapter

One of the easiest and highest-impact contributions is adding support for another local AI coding CLI (e.g., `codex`, `gemini`, `opencode`, `aider`).

Each runner adapter lives under `internal/cli/runner/` and implements the unified `Runner` interface:
1. Non-interactive headless execution with structured or streaming output.
2. Capturing the tool's conversation/session identifier (when supported) so follow-up review comments can resume context.
3. Interactive session handoff for `aptask attach <task-id>`.

## Adding or Updating Translations

UI translations live in `web/src/i18n/locales/`. To add a new language:
1. Copy `en.ts` to `<locale>.ts` and translate all keys (TypeScript enforces 100% key parity with `en.ts`).
2. Register the locale in `web/src/i18n/index.tsx`.

## Pull Request Guidelines

- Keep PRs focused on a single concern.
- Ensure `make all` compiles cleanly without warnings or TypeScript errors.
- Never commit real credentials, personal domains, or environment files.
- If your change alters architecture or project scope, update the corresponding files in `docs/`.

## License

By contributing to `aptask`, you agree that your contributions will be licensed under the [GNU Affero General Public License v3.0](./LICENSE).
