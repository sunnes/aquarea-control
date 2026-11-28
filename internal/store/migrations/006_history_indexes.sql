-- +goose Up
-- History lists events and commands for a chosen period.
CREATE INDEX events_at_idx ON events (at);
CREATE INDEX commands_created_at_idx ON commands (created_at);

-- +goose Down
DROP INDEX commands_created_at_idx;
DROP INDEX events_at_idx;
