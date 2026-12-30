# aptask — Project Memory

This directory serves as the living project memory for **aptask**. Product specifications, technical architecture, architectural decisions, the phased roadmap, and real-time development progress are maintained here so contributors and AI coding agents always share an accurate, up-to-date source of truth.

## Document Index

| File | Purpose | When to Update |
|---|---|---|
| [PRD.md](./PRD.md) | Product vision, user workflows, task lifecycle, PWA & CLI capabilities | When features or user workflows change |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | Monorepo layout, Go API/CLI design, SQLite schema, WebSocket protocol, storage & runner adapters | When data models, protocols, or infrastructure change |
| [DEPLOYMENT.md](./DEPLOYMENT.md) | Self-hosting guide: Docker Compose, HTTPS reverse proxies, S3/R2, Litestream backup/restore, CLI onboarding | When deployment config, env vars, or release process changes |
| [DECISIONS.md](./DECISIONS.md) | Architecture Decision Records (ADRs) and rationale | When significant technical or product decisions are made |
| [ROADMAP.md](./ROADMAP.md) | Phased implementation plan and phase acceptance criteria | When phase scope or milestones evolve |
| [PROGRESS.md](./PROGRESS.md) | Active tasks, completed items, next steps, and session changelog | **At the completion of every development step** |

## Maintenance Rules

1. Before starting a new feature or phase, review `PROGRESS.md` and `ROADMAP.md`.
2. Update `PROGRESS.md` in the same commit/session whenever a milestone or sub-task is completed.
3. Keep all repository documentation in clear, concise **English** and never include personal credentials, private domains, or secrets.
