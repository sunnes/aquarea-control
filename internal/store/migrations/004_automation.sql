-- +goose Up
CREATE TABLE auto_tasks (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT NOT NULL,
    enabled       BOOLEAN NOT NULL,
    priority      INTEGER NOT NULL,
    when_tree     JSONB NOT NULL,
    actions       JSONB NOT NULL,
    until_tree    JSONB,
    limit_minutes INTEGER NOT NULL DEFAULT 0,
    then_mode     TEXT NOT NULL,
    armed         BOOLEAN NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE auto_run (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    data JSONB NOT NULL
);

-- +goose Down
DROP TABLE auto_run;
DROP TABLE auto_tasks;
