-- +goose NO TRANSACTION
-- Proves that every row of runs, steps and events has a key below a cutover, so the next
-- migration can attach each table as the first partition, up to the cutover, without a
-- scan. Each statement commits on its own: ADD CONSTRAINT ... NOT VALID locks a table for
-- a moment and reads no row, and VALIDATE CONSTRAINT scans it with a lock that reads and
-- writes do not wait for.
--
-- The cutover is the UTC midnight two days ahead, so the next migration still finds it
-- ahead after a midnight. The check holds new rows too: the next migration must run before
-- the cutover, which it does when both run in one migrate. A run cut short leaves the
-- checks behind, so the next one replaces them, with a new cutover.

-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
    cutover uuid := (lpad(to_hex((extract(epoch FROM date_trunc('day', now() AT TIME ZONE 'UTC') + interval '2 days') * 1000)::bigint), 12, '0')
                     || repeat('0', 20))::uuid;
BEGIN
    ALTER TABLE runs DROP CONSTRAINT IF EXISTS runs_bound_check;
    ALTER TABLE steps DROP CONSTRAINT IF EXISTS steps_bound_check;
    ALTER TABLE events DROP CONSTRAINT IF EXISTS events_bound_check;

    EXECUTE format('ALTER TABLE runs ADD CONSTRAINT runs_bound_check CHECK (id < %L) NOT VALID', cutover);
    EXECUTE format('ALTER TABLE steps ADD CONSTRAINT steps_bound_check CHECK (run_id < %L) NOT VALID', cutover);
    EXECUTE format('ALTER TABLE events ADD CONSTRAINT events_bound_check CHECK (id < %L) NOT VALID', cutover);
END
$$;
-- +goose StatementEnd

ALTER TABLE runs VALIDATE CONSTRAINT runs_bound_check;
ALTER TABLE steps VALIDATE CONSTRAINT steps_bound_check;
ALTER TABLE events VALIDATE CONSTRAINT events_bound_check;

-- +goose Down
ALTER TABLE runs DROP CONSTRAINT IF EXISTS runs_bound_check;
ALTER TABLE steps DROP CONSTRAINT IF EXISTS steps_bound_check;
ALTER TABLE events DROP CONSTRAINT IF EXISTS events_bound_check;
