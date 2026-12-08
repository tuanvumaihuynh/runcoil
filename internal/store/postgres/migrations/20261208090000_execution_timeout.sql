-- +goose Up
-- +goose StatementBegin
ALTER TABLE tasks ADD COLUMN timeout interval;

ALTER TABLE run_leases
    ADD COLUMN timeout_at timestamptz,
    ADD COLUMN cancel_reason text CHECK (cancel_reason IN ('timeout')),
    ADD COLUMN cancel_requested_at timestamptz,
    ADD CONSTRAINT run_leases_cancel_check CHECK ((cancel_reason IS NULL) = (cancel_requested_at IS NULL));
CREATE INDEX run_leases_timeout_at_idx ON run_leases (timeout_at) WHERE cancel_reason IS NULL;
CREATE INDEX run_leases_cancel_requested_at_idx ON run_leases (cancel_requested_at) WHERE cancel_reason IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX run_leases_cancel_requested_at_idx;
DROP INDEX run_leases_timeout_at_idx;
ALTER TABLE run_leases
    DROP CONSTRAINT run_leases_cancel_check,
    DROP COLUMN cancel_requested_at,
    DROP COLUMN cancel_reason,
    DROP COLUMN timeout_at;
ALTER TABLE tasks DROP COLUMN timeout;
-- +goose StatementEnd
