-- Phase 7: Task model tiers and per-run model/effort observability

ALTER TABLE tasks ADD COLUMN model_tier TEXT NOT NULL DEFAULT 'default'
    CHECK (model_tier IN ('default', 'fast', 'balanced', 'deep'));

ALTER TABLE task_runs ADD COLUMN model_tier TEXT NOT NULL DEFAULT '';
ALTER TABLE task_runs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE task_runs ADD COLUMN effort TEXT NOT NULL DEFAULT '';
