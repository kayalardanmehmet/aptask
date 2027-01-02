-- Task dependencies (wait_merge / stack_branch) and effective base_branch snapshot

ALTER TABLE tasks ADD COLUMN depends_on_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN dependency_mode TEXT NOT NULL DEFAULT 'wait_merge'
    CHECK (dependency_mode IN ('wait_merge', 'stack_branch'));
ALTER TABLE tasks ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_tasks_depends_on ON tasks(depends_on_task_id);
