-- name: WaitResolveForEvents :many
-- Runs after EventKeysLock, so it sees every wait committed on those keys. The batch only
-- picks the waits: each takes the earliest matching Event stored by its deadline, which
-- another batch may hold. Its Step is stored with the payload and the Run goes back to
-- the queue.
WITH ev AS (
    SELECT project_id, name, key, created_at
    FROM events
    WHERE id = ANY (@event_ids::uuid[]) AND key IS NOT NULL
), hit AS (
    SELECT w.run_id, first.payload
    FROM run_waits w
    CROSS JOIN LATERAL (
        SELECT e.payload
        FROM events e
        WHERE e.project_id = w.project_id AND e.name = w.event_name AND e.key = w.event_key
          AND e.created_at >= w.since AND e.created_at <= w.deadline_at
        ORDER BY e.created_at, e.id
        LIMIT 1
    ) first
    WHERE EXISTS (
        SELECT 1 FROM ev
        WHERE ev.project_id = w.project_id AND ev.name = w.event_name AND ev.key = w.event_key
          AND ev.created_at >= w.since AND ev.created_at <= w.deadline_at
    )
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
-- At most @batch_size waits past their deadline go back to the queue. A wait whose Event
-- was stored before the deadline, but which no processor has reached yet, takes it;
-- the others are stored as timed out. It races WaitResolveForEvents for the run_waits row;
-- the first to delete it wins, and the other no longer sees it.
-- MATERIALIZED: picks the batch once, or a bad plan could take more than @batch_size.
WITH batch AS MATERIALIZED (
    SELECT run_id FROM run_waits
    WHERE deadline_at <= now()
    ORDER BY deadline_at
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
), due AS (
    DELETE FROM run_waits
    WHERE run_id IN (SELECT run_id FROM batch)
    RETURNING run_id, project_id, task_id, step_id, event_name, event_key, since, deadline_at, lost_count
), outcome AS (
    SELECT due.run_id, due.project_id, due.task_id, due.step_id, due.lost_count,
           first.id AS event_id, first.payload
    FROM due
    LEFT JOIN LATERAL (
        SELECT e.id, e.payload
        FROM events e
        WHERE e.project_id = due.project_id AND e.name = due.event_name AND e.key = due.event_key
          AND e.created_at >= due.since AND e.created_at <= due.deadline_at
        ORDER BY e.created_at, e.id
        LIMIT 1
    ) first ON true
), recorded AS (
    INSERT INTO steps (run_id, step_id, kind, status, output)
    SELECT run_id, step_id, 'wait', CASE WHEN event_id IS NULL THEN 'timed_out' ELSE 'succeeded' END, payload
    FROM outcome
    ON CONFLICT (run_id, step_id) DO UPDATE
        SET kind = EXCLUDED.kind, status = EXCLUDED.status, output = EXCLUDED.output,
            error_code = EXCLUDED.error_code, error_message = EXCLUDED.error_message,
            wake_at = EXCLUDED.wake_at, try_count = EXCLUDED.try_count, created_at = now()
        WHERE steps.kind <> EXCLUDED.kind
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, lost_count)
SELECT run_id, project_id, task_id, now(), lost_count
FROM outcome
RETURNING run_id;
