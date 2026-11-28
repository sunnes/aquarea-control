-- +goose Up
ALTER TABLE commands ADD COLUMN source TEXT NOT NULL DEFAULT '';

CREATE TABLE tasks (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT NOT NULL,
    enabled       BOOLEAN NOT NULL,
    priority      INTEGER NOT NULL,
    at_time       TEXT NOT NULL,
    repeat        TEXT NOT NULL,
    days          INTEGER NOT NULL DEFAULT 0,
    on_date       TEXT NOT NULL DEFAULT '',
    actions       JSONB NOT NULL,
    handled_until TIMESTAMPTZ NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE tasks;
ALTER TABLE commands DROP COLUMN source;
