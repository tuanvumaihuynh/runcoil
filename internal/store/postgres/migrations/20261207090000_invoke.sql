-- +goose Up
-- +goose StatementBegin
CREATE TABLE idempotency_keys (
    project_id  uuid NOT NULL REFERENCES projects (id),
    scope       text NOT NULL CHECK (scope IN ('invoke')),
    key         text NOT NULL,
    fingerprint bytea NOT NULL,
    target_id   uuid NOT NULL,
    expires_at  timestamptz NOT NULL,
    CONSTRAINT idempotency_keys_pkey PRIMARY KEY (project_id, scope, key)
);
CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys (expires_at);

ALTER TABLE runs ADD COLUMN source text NOT NULL DEFAULT 'schedule' CHECK (source IN ('invoke', 'schedule'));
ALTER TABLE runs ALTER COLUMN source DROP DEFAULT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE runs DROP COLUMN source;
DROP TABLE idempotency_keys;
-- +goose StatementEnd
