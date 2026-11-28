-- +goose Up
-- A task skipped while another held the heat pump: blocked until no task
-- runs, then armed again at rearm_at (the end plus the re-arm pause).
ALTER TABLE auto_tasks
    ADD COLUMN blocked  BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN rearm_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE auto_tasks DROP COLUMN rearm_at, DROP COLUMN blocked;
