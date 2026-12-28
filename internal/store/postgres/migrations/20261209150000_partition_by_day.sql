-- +goose Up
ALTER TABLE runs RENAME TO runs_legacy;
ALTER TABLE runs_legacy RENAME CONSTRAINT runs_pkey TO runs_legacy_pkey;
ALTER INDEX runs_project_id_id_idx RENAME TO runs_legacy_project_id_id_idx;
ALTER INDEX runs_project_id_status_id_idx RENAME TO runs_legacy_project_id_status_id_idx;
ALTER INDEX runs_project_id_task_id_id_idx RENAME TO runs_legacy_project_id_task_id_id_idx;

ALTER TABLE steps RENAME TO steps_legacy;
ALTER TABLE steps_legacy RENAME CONSTRAINT steps_pkey TO steps_legacy_pkey;

ALTER TABLE events RENAME TO events_legacy;
ALTER TABLE events_legacy RENAME CONSTRAINT events_pkey TO events_legacy_pkey;
ALTER INDEX events_project_id_name_key_created_at_idx RENAME TO events_legacy_project_id_name_key_created_at_idx;

CREATE TABLE runs (
    id            uuid PRIMARY KEY,
    created_at    timestamptz NOT NULL,
    project_id    uuid NOT NULL,
    task_id       uuid NOT NULL,
    status        text NOT NULL,
    input         bytea,
    config        jsonb NOT NULL,
    output        bytea,
    error_code    text,
    error_message text,
    started_at    timestamptz,
    ended_at      timestamptz,
    source        text NOT NULL,
    event_id      uuid,
    CONSTRAINT runs_status_check CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    CONSTRAINT runs_source_check CHECK (source IN ('invoke', 'schedule', 'event')),
    CONSTRAINT runs_event_id_check CHECK ((source = 'event') = (event_id IS NOT NULL))
) PARTITION BY RANGE (id);

CREATE INDEX runs_project_id_id_idx ON runs (project_id, id DESC);
CREATE INDEX runs_project_id_status_id_idx ON runs (project_id, status, id DESC);
CREATE INDEX runs_project_id_task_id_id_idx ON runs (project_id, task_id, id DESC);

CREATE TABLE steps (
    run_id        uuid NOT NULL,
    step_id       text NOT NULL,
    kind          text NOT NULL,
    status        text NOT NULL,
    output        bytea,
    error_code    text,
    error_message text,
    try_count     integer NOT NULL DEFAULT 1,
    created_at    timestamptz NOT NULL DEFAULT now(),
    wake_at       timestamptz,
    CONSTRAINT steps_kind_check CHECK (kind IN ('do', 'sleep', 'wait', 'send')),
    CONSTRAINT steps_status_check CHECK (status IN ('succeeded', 'failed', 'timed_out')),
    CONSTRAINT steps_pkey PRIMARY KEY (run_id, step_id)
) PARTITION BY RANGE (run_id);

CREATE TABLE events (
    id         uuid PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    project_id uuid NOT NULL,
    name       text NOT NULL,
    key        text,
    payload    bytea
) PARTITION BY RANGE (id);

CREATE INDEX events_project_id_name_key_created_at_idx ON events (project_id, name, key, created_at);

-- The previous migration bounds each table below the cutover and validates it, so the
-- attach needs no scan while this transaction holds the tables. The days are counted in
-- UTC on timestamps without a time zone, whatever the session's TimeZone. After a rollback
-- of this migration alone there is no bound: the cutover is made here, and the attach scans.
-- +goose StatementBegin
DO $$
DECLARE
    cutover uuid := COALESCE(
        (SELECT (regexp_match(pg_get_constraintdef(oid), '([0-9a-f-]{36})'))[1]::uuid
         FROM pg_constraint WHERE conrelid = 'runs_legacy'::regclass AND conname = 'runs_bound_check'),
        (lpad(to_hex((extract(epoch FROM date_trunc('day', now() AT TIME ZONE 'UTC') + interval '2 days') * 1000)::bigint), 12, '0')
         || repeat('0', 20))::uuid);
    first   timestamp := to_timestamp(('x' || substr(replace(cutover::text, '-', ''), 1, 12))::bit(48)::bigint / 1000.0)
                         AT TIME ZONE 'UTC';
    t       record;
    day     timestamp;
    lo      uuid;
    hi      uuid;
BEGIN
    FOR t IN SELECT * FROM (VALUES ('runs'), ('steps'), ('events')) AS v (name) LOOP
        EXECUTE format('ALTER TABLE %I ATTACH PARTITION %I FOR VALUES FROM (MINVALUE) TO (%L)',
                       t.name, t.name || '_legacy', cutover);
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT IF EXISTS %I', t.name || '_legacy', t.name || '_bound_check');

        FOR i IN 0..2 LOOP
            day := first + i * interval '1 day';
            lo := (lpad(to_hex((extract(epoch FROM day) * 1000)::bigint), 12, '0') || repeat('0', 20))::uuid;
            hi := (lpad(to_hex((extract(epoch FROM day + interval '1 day') * 1000)::bigint), 12, '0') || repeat('0', 20))::uuid;
            EXECUTE format('CREATE TABLE %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                           t.name || '_p' || to_char(day, 'YYYYMMDD'), t.name, lo, hi);
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- Writers wait from here on, so the copies miss no row.
LOCK TABLE runs, steps, events IN ACCESS EXCLUSIVE MODE;

-- A retention pass cut short leaves expired partitions detached and not dropped. Their
-- names would stop a later Up.
-- +goose StatementBegin
DO $$
DECLARE
    t record;
BEGIN
    FOR t IN SELECT relname FROM pg_class
             WHERE relnamespace = current_schema()::regnamespace AND relkind = 'r' AND NOT relispartition
               AND relname ~ '^(runs|steps|events)_(p[0-9]{8}|legacy)$' LOOP
        EXECUTE format('DROP TABLE %I', t.relname);
    END LOOP;
END
$$;
-- +goose StatementEnd

CREATE TABLE runs_plain (LIKE runs INCLUDING DEFAULTS INCLUDING CONSTRAINTS);
INSERT INTO runs_plain SELECT * FROM runs;
DROP TABLE runs;
ALTER TABLE runs_plain RENAME TO runs;
ALTER TABLE runs ADD CONSTRAINT runs_pkey PRIMARY KEY (id);
CREATE INDEX runs_project_id_id_idx ON runs (project_id, id DESC);
CREATE INDEX runs_project_id_status_id_idx ON runs (project_id, status, id DESC);
CREATE INDEX runs_project_id_task_id_id_idx ON runs (project_id, task_id, id DESC);

CREATE TABLE steps_plain (LIKE steps INCLUDING DEFAULTS INCLUDING CONSTRAINTS);
INSERT INTO steps_plain SELECT * FROM steps;
DROP TABLE steps;
ALTER TABLE steps_plain RENAME TO steps;
ALTER TABLE steps ADD CONSTRAINT steps_pkey PRIMARY KEY (run_id, step_id);

CREATE TABLE events_plain (LIKE events INCLUDING DEFAULTS INCLUDING CONSTRAINTS);
INSERT INTO events_plain SELECT * FROM events;
DROP TABLE events;
ALTER TABLE events_plain RENAME TO events;
ALTER TABLE events ADD CONSTRAINT events_pkey PRIMARY KEY (id);
CREATE INDEX events_project_id_name_key_created_at_idx ON events (project_id, name, key, created_at);
