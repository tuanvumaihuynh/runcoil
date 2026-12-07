-- +goose Up
-- +goose StatementBegin
-- One row per idempotency key a client sent with Invoke. A key past expires_at may be
-- claimed again; the retention job deletes old rows.
CREATE TABLE idempotency_keys (
    project_id  uuid NOT NULL REFERENCES projects (id),
    scope       text NOT NULL CHECK (scope IN ('invoke')),
    key         text NOT NULL,
    fingerprint bytea NOT NULL, -- sha256 of the request; the same key with another request is refused
    target_id   uuid NOT NULL,  -- the Run the key made
    expires_at  timestamptz NOT NULL,
    CONSTRAINT idempotency_keys_pkey PRIMARY KEY (project_id, scope, key)
);
CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys (expires_at);

-- Every Run before this migration came from a schedule.
ALTER TABLE runs ADD COLUMN source text NOT NULL DEFAULT 'schedule' CHECK (source IN ('invoke', 'schedule'));
ALTER TABLE runs ALTER COLUMN source DROP DEFAULT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE runs DROP COLUMN source;
DROP TABLE idempotency_keys;
-- +goose StatementEnd
