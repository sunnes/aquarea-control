-- +goose Up
CREATE TABLE states (
    id          BIGSERIAL PRIMARY KEY,
    at          TIMESTAMPTZ NOT NULL,
    power       BOOLEAN NOT NULL,
    mode        TEXT NOT NULL,
    tank_temp   DOUBLE PRECISION NOT NULL,
    tank_set    INTEGER,
    valid       BOOLEAN NOT NULL,
    tank_age_s  INTEGER NOT NULL
);
CREATE INDEX states_at_idx ON states (at);

CREATE TABLE kv (
    key   TEXT PRIMARY KEY,
    value JSONB NOT NULL
);

CREATE TABLE cycle (
    id               INTEGER PRIMARY KEY CHECK (id = 1),
    phase            TEXT NOT NULL,
    started_at       TIMESTAMPTZ NOT NULL,
    snap_power       BOOLEAN NOT NULL,
    snap_mode        TEXT NOT NULL,
    expect_power     BOOLEAN NOT NULL,
    expect_mode      TEXT NOT NULL,
    grace_left       INTEGER NOT NULL,
    restore_attempts INTEGER NOT NULL
);

CREATE TABLE events (
    id      BIGSERIAL PRIMARY KEY,
    at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    kind    TEXT NOT NULL,
    message TEXT NOT NULL,
    data    JSONB
);

CREATE TABLE alerts (
    key     TEXT PRIMARY KEY,
    message TEXT NOT NULL,
    since   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE commands (
    id         BIGSERIAL PRIMARY KEY,
    class      INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    key        TEXT NOT NULL,
    supersede_key TEXT NOT NULL,
    value      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    status     TEXT NOT NULL,
    result     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX commands_pending_idx ON commands (id) WHERE status = 'pending';
CREATE INDEX commands_supersede_idx ON commands (supersede_key, status);

-- +goose Down
DROP TABLE commands;
DROP TABLE alerts;
DROP TABLE events;
DROP TABLE cycle;
DROP TABLE kv;
DROP TABLE states;
