ALTER TABLE tasks ADD COLUMN IF NOT EXISTS position BIGINT NOT NULL DEFAULT 0;
UPDATE tasks SET position = id WHERE position = 0;
CREATE INDEX IF NOT EXISTS tasks_project_position_idx ON tasks(project_id, position, id)
    WHERE deleted_at IS NULL;
