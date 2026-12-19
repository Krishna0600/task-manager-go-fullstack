ALTER TABLE tasks
    ADD COLUMN worker_id BIGINT REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN completed_by BIGINT REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN completed_at TIMESTAMPTZ;

CREATE INDEX tasks_worker_id_idx
    ON tasks(worker_id) WHERE worker_id IS NOT NULL AND deleted_at IS NULL;
