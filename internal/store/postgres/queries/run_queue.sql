-- name: QueueExpireStartDeadlines :many
-- Fails at most @batch_size queued Runs that did not start before their start deadline.
-- MATERIALIZED: picks the batch once, or a bad plan could take more than @batch_size.
WITH batch AS MATERIALIZED (
    SELECT run_id FROM run_queue
    WHERE start_deadline_at <= now()
    ORDER BY start_deadline_at
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
), expired AS (
    DELETE FROM run_queue
    WHERE run_id IN (SELECT run_id FROM batch)
    RETURNING run_id
)
UPDATE runs
SET status = 'failed', error_code = 'start_deadline',
    error_message = 'the run did not start before its start deadline', ended_at = now()
FROM expired
WHERE runs.id = expired.run_id
RETURNING runs.id;

-- name: QueueExpireRuns :many
-- Fails the Runs among @run_ids that are queued past their start deadline. No SKIP
-- LOCKED: a claim that holds a queue row commits first, and its Run is then not failed.
WITH expired AS (
    DELETE FROM run_queue
    WHERE run_id IN (
        SELECT run_id FROM run_queue
        WHERE run_id = ANY (@run_ids::uuid[]) AND start_deadline_at <= now()
        ORDER BY run_id
        FOR UPDATE
    )
    RETURNING run_id
)
UPDATE runs
SET status = 'failed', error_code = 'start_deadline',
    error_message = 'the run did not start before its start deadline', ended_at = now()
FROM expired
WHERE runs.id = expired.run_id
RETURNING runs.id;

-- name: QueueFailArchived :execrows
-- Fails at most @batch_size queued Runs of archived Tasks that were created longer than
-- @max_age ago, so they no longer keep their partition. The lock on the Task makes a
-- Register that brings it back wait, or this statement see it.
-- MATERIALIZED: picks the batch once, or a bad plan could take more than @batch_size.
WITH batch AS MATERIALIZED (
    SELECT q.run_id
    FROM tasks t
    JOIN run_queue q ON q.task_id = t.id
    JOIN runs r ON r.id = q.run_id
    WHERE t.archived_at IS NOT NULL AND r.created_at < now() - @max_age::interval
    LIMIT @batch_size::integer
    FOR UPDATE OF q SKIP LOCKED
    FOR SHARE OF t SKIP LOCKED
), failed AS (
    DELETE FROM run_queue
    WHERE run_id IN (SELECT run_id FROM batch)
    RETURNING run_id
)
UPDATE runs
SET status = 'failed', error_code = 'task_archived',
    error_message = 'no worker declares the Task of the run any more', ended_at = now()
FROM failed
WHERE runs.id = failed.run_id;
