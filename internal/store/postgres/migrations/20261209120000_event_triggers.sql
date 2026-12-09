-- +goose Up
-- +goose StatementBegin
CREATE TABLE task_triggers (
    id         uuid PRIMARY KEY,
    project_id uuid NOT NULL REFERENCES projects (id),
    task_id    uuid NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    event_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT task_triggers_task_id_event_name_key UNIQUE (task_id, event_name)
);
CREATE INDEX task_triggers_project_id_event_name_idx ON task_triggers (project_id, event_name);

ALTER TABLE runs
    DROP CONSTRAINT runs_source_check,
    ADD CONSTRAINT runs_source_check CHECK (source IN ('invoke', 'schedule', 'event')),
    ADD COLUMN event_id uuid,
    ADD CONSTRAINT runs_event_id_check CHECK ((source = 'event') = (event_id IS NOT NULL));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE runs
    DROP CONSTRAINT runs_event_id_check,
    DROP COLUMN event_id,
    DROP CONSTRAINT runs_source_check;
UPDATE runs SET source = 'invoke' WHERE source = 'event';
ALTER TABLE runs ADD CONSTRAINT runs_source_check CHECK (source IN ('invoke', 'schedule'));

DROP TABLE task_triggers;
-- +goose StatementEnd
