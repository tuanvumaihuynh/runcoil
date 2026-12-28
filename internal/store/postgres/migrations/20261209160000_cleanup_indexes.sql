-- +goose Up
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);
CREATE INDEX sessions_last_seen_at_idx ON sessions (last_seen_at);
CREATE INDEX workers_ended_at_idx ON workers (ended_at) WHERE ended_at IS NOT NULL;

-- +goose Down
DROP INDEX workers_ended_at_idx;
DROP INDEX sessions_last_seen_at_idx;
DROP INDEX sessions_expires_at_idx;
