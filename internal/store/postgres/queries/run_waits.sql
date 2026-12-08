-- name: WaitResolveForEvents :many
-- Runs after EventKeysLock, so it sees every wait committed on those keys. Each wait takes
-- the earliest matching Event of the batch; its Step is stored with the payload and the Run
-- goes back to the queue.
WITH ev AS (
    SELECT id, project_id, name, key, created_at, payload
    FROM events
    WHERE id = ANY (@event_ids::uuid[]) AND key IS NOT NULL
), hit AS (
    SELECT DISTINCT ON (w.run_id)
           w.run_id, ev.payload
    FROM run_waits w
    JOIN ev ON ev.project_id = w.project_id
           AND ev.name = w.event_name
           AND ev.key = w.event_key
           AND ev.created_at >= w.since
    ORDER BY w.run_id, ev.created_at, ev.id
), resolved AS (
    DELETE FROM run_waits w
    WHERE w.run_id IN (SELECT run_id FROM hit)
    RETURNING w.run_id, w.project_id, w.task_id, w.step_id, w.lost_count
), recorded AS (
    INSERT INTO steps (run_id, step_id, kind, status, output)
    SELECT resolved.run_id, resolved.step_id, 'wait', 'succeeded', hit.payload
    FROM resolved
    JOIN hit ON hit.run_id = resolved.run_id
    ON CONFLICT (run_id, step_id) DO UPDATE
        SET kind = EXCLUDED.kind, status = EXCLUDED.status, output = EXCLUDED.output,
            error_code = EXCLUDED.error_code, error_message = EXCLUDED.error_message,
            wake_at = EXCLUDED.wake_at, try_count = EXCLUDED.try_count, created_at = now()
        WHERE steps.kind <> EXCLUDED.kind
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, lost_count)
SELECT run_id, project_id, task_id, now(), lost_count
FROM resolved
RETURNING run_id;

-- name: WaitExpire :many
-- At most @batch_size waits past their deadline: the Step is stored as timed out and the
-- Run goes back to the queue. It races WaitResolveForEvents for the run_waits row; the
-- first to delete it wins, and the other no longer sees it.
WITH due AS (
    DELETE FROM run_waits
    WHERE run_id IN (
        SELECT run_id FROM run_waits
        WHERE deadline_at <= now()
        ORDER BY deadline_at
        LIMIT @batch_size::integer
        FOR UPDATE SKIP LOCKED
    )
    RETURNING run_id, project_id, task_id, step_id, lost_count
), recorded AS (
    INSERT INTO steps (run_id, step_id, kind, status)
    SELECT run_id, step_id, 'wait', 'timed_out'
    FROM due
    ON CONFLICT (run_id, step_id) DO UPDATE
        SET kind = EXCLUDED.kind, status = EXCLUDED.status, output = EXCLUDED.output,
            error_code = EXCLUDED.error_code, error_message = EXCLUDED.error_message,
            wake_at = EXCLUDED.wake_at, try_count = EXCLUDED.try_count, created_at = now()
        WHERE steps.kind <> EXCLUDED.kind
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, lost_count)
SELECT run_id, project_id, task_id, now(), lost_count
FROM due
RETURNING run_id;
