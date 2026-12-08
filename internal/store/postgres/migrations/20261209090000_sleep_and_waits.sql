-- +goose Up
-- +goose StatementBegin
ALTER TABLE steps
    DROP CONSTRAINT steps_kind_check,
    ADD CONSTRAINT steps_kind_check CHECK (kind IN ('do', 'sleep', 'wait', 'send')),
    DROP CONSTRAINT steps_status_check,
    ADD CONSTRAINT steps_status_check CHECK (status IN ('succeeded', 'failed', 'timed_out')),
    ADD COLUMN wake_at timestamptz;

ALTER TABLE run_delayed ADD COLUMN sleep_step_id text;

CREATE TABLE events (
    id         uuid PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    project_id uuid NOT NULL,
    name       text NOT NULL,
    key        text,
    payload    bytea
);
CREATE INDEX events_project_id_name_key_created_at_idx ON events (project_id, name, key, created_at);

CREATE TABLE event_inbox (
    event_id   uuid PRIMARY KEY,
    project_id uuid NOT NULL
);

CREATE TABLE run_waits (
    run_id      uuid PRIMARY KEY,
    project_id  uuid NOT NULL,
    task_id     uuid NOT NULL,
    step_id     text NOT NULL,
    event_name  text NOT NULL,
    event_key   text NOT NULL,
    since       timestamptz NOT NULL,
    deadline_at timestamptz NOT NULL,
    lost_count  smallint NOT NULL DEFAULT 0
);
CREATE INDEX run_waits_project_id_event_name_event_key_idx ON run_waits (project_id, event_name, event_key);
CREATE INDEX run_waits_deadline_at_idx ON run_waits (deadline_at);

ALTER TABLE idempotency_keys
    DROP CONSTRAINT idempotency_keys_scope_check,
    ADD CONSTRAINT idempotency_keys_scope_check CHECK (scope IN ('invoke', 'event'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM idempotency_keys WHERE scope = 'event';
ALTER TABLE idempotency_keys
    DROP CONSTRAINT idempotency_keys_scope_check,
    ADD CONSTRAINT idempotency_keys_scope_check CHECK (scope IN ('invoke'));

UPDATE runs
SET status = 'failed', error_code = 'error',
    error_message = 'the server was rolled back to a version without Event waits', ended_at = now()
WHERE id IN (SELECT run_id FROM run_waits);
DROP TABLE run_waits;
DROP TABLE event_inbox;
DROP TABLE events;

ALTER TABLE run_delayed DROP COLUMN sleep_step_id;

DELETE FROM steps WHERE kind <> 'do' OR status NOT IN ('succeeded', 'failed');
ALTER TABLE steps
    DROP COLUMN wake_at,
    DROP CONSTRAINT steps_status_check,
    ADD CONSTRAINT steps_status_check CHECK (status IN ('succeeded', 'failed')),
    DROP CONSTRAINT steps_kind_check,
    ADD CONSTRAINT steps_kind_check CHECK (kind IN ('do'));
-- +goose StatementEnd
