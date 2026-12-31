-- name: LeaseClaim :many
-- Claims one Run for each entry of @slot_workers: the oldest Run goes to the first worker in
-- it. Reads the @max_candidates oldest Runs through (task_id, ready_at) with no lock, then locks
-- from the oldest on until every slot has one, so that a claim of another server beside it
-- passes over nothing it does not take. A Run past its start deadline is never claimed. The
-- attempt times out after the timeout in the Run's config, if any.
-- Each row has in candidates how many Runs it looked among. When no Run is picked, that row
-- is the only one, with a NULL run_id.
-- Times are of the statement, because one transaction may run it several times and see Runs
-- newer than now().
-- Only a worker still on one of @stream_ids gets its Runs. lease_epoch is NULL for a Run
-- dealt to any other, and it stays queued. FOR KEY SHARE conflicts only with FOR UPDATE: a
-- worker moving to another stream either waits for this claim to commit and then reconciles
-- its leases, or gets nothing here. The heartbeat flush is a plain UPDATE and does not wait.
-- The planner cannot know how few Runs these are. ANY (ARRAY(...)) and the subquery on runs
-- keep it on the primary keys: a join may read all of run_queue or runs instead.
WITH oldest AS (
    SELECT o.run_id
    FROM unnest(@task_ids::uuid[]) AS t(task_id)
    CROSS JOIN LATERAL (
        SELECT run_id, ready_at
        FROM run_queue
        WHERE task_id = t.task_id
          AND (start_deadline_at IS NULL OR start_deadline_at > statement_timestamp())
        ORDER BY ready_at
        LIMIT @max_candidates::integer
    ) o
    ORDER BY o.ready_at
    LIMIT @max_candidates::integer
), picked AS (
    SELECT run_id, ready_at
    FROM run_queue
    WHERE run_id = ANY (ARRAY(SELECT run_id FROM oldest))
    ORDER BY ready_at
    LIMIT cardinality(@slot_workers::uuid[])
    FOR UPDATE SKIP LOCKED
), dealt AS (
    SELECT run_id, ((@slot_workers::uuid[])[row_number() OVER (ORDER BY ready_at)])::uuid AS worker_id
    FROM picked
), live AS (
    SELECT w.id
    FROM workers w
    WHERE w.id = ANY (ARRAY(SELECT worker_id FROM dealt))
      AND w.stream_id = ANY (@stream_ids::uuid[])
      AND w.dispatcher_id = @dispatcher_id::uuid
      AND w.ended_at IS NULL
      AND EXISTS (SELECT 1 FROM api_keys k WHERE k.id = w.api_key_id AND k.revoked_at IS NULL)
    FOR KEY SHARE OF w SKIP LOCKED
), moved AS (
    DELETE FROM run_queue
    WHERE run_id = ANY (ARRAY(SELECT d.run_id FROM dealt d JOIN live ON live.id = d.worker_id))
    RETURNING run_id, project_id, task_id, retry_step_id, retry_count, lost_count
), leased AS (
    INSERT INTO run_leases (run_id, project_id, task_id, worker_id, started_at, timeout_at, retry_step_id, retry_count, lost_count)
    SELECT m.run_id, m.project_id, m.task_id, d.worker_id, statement_timestamp(),
           statement_timestamp() + (SELECT r.config ->> 'timeout' FROM runs r WHERE r.id = m.run_id)::interval,
           m.retry_step_id, m.retry_count, m.lost_count
    FROM moved m
    JOIN dealt d ON d.run_id = m.run_id
    RETURNING run_id, lease_epoch
)
SELECT c.candidates, d.run_id, d.worker_id, l.lease_epoch
FROM (SELECT count(*)::integer AS candidates FROM oldest) c
LEFT JOIN dealt d ON true
LEFT JOIN leased l ON l.run_id = d.run_id;

-- name: LeaseReleaseUnknown :many
-- Leases the worker did not report: it dropped the attempt, or never got it, so each
-- counts as lost.
-- lost_count + 1, then back to the queue, or, above @max_lost, the Run fails with
-- attempt_lost. A lease with a pending cancel ends its Run as the cancel says instead:
-- no handler runs it, so none will answer. failed is true for a Run that ended.
WITH unknown AS (
    DELETE FROM run_leases
    WHERE worker_id = @worker_id::uuid AND lease_epoch <> ALL (@held_epochs::bigint[])
    RETURNING run_id, project_id, task_id, retry_step_id, retry_count, lost_count + 1 AS lost_count, cancel_reason
), timed_out AS (
    UPDATE runs
    SET status = 'failed', error_code = 'timeout', error_message = 'the attempt ran past the timeout of its Task', ended_at = now()
    FROM unknown
    WHERE runs.id = unknown.run_id AND unknown.cancel_reason = 'timeout'
    RETURNING runs.id
), failed AS (
    UPDATE runs
    SET status = 'failed', error_code = 'attempt_lost',
        error_message = 'the run was lost too many times before its worker reported a result',
        ended_at = now()
    FROM unknown
    WHERE runs.id = unknown.run_id AND unknown.cancel_reason IS NULL AND unknown.lost_count > @max_lost::integer
    RETURNING runs.id
), requeued AS (
    INSERT INTO run_queue (run_id, project_id, task_id, ready_at, retry_step_id, retry_count, lost_count)
    SELECT run_id, project_id, task_id, now(), retry_step_id, retry_count, lost_count
    FROM unknown
    WHERE cancel_reason IS NULL AND lost_count <= @max_lost::integer
    RETURNING run_id
)
SELECT id AS run_id, true AS failed FROM timed_out
UNION ALL
SELECT id AS run_id, true AS failed FROM failed
UNION ALL
SELECT run_id, false AS failed FROM requeued;

-- name: LeaseListNotHeld :many
-- The Runs the worker reports but no longer holds.
SELECT r.run_id::uuid AS run_id, r.lease_epoch::bigint AS lease_epoch
FROM (SELECT unnest(@run_ids::uuid[]) AS run_id, unnest(@lease_epochs::bigint[]) AS lease_epoch) AS r
WHERE NOT EXISTS (
    SELECT 1 FROM run_leases l
    WHERE l.run_id = r.run_id AND l.lease_epoch = r.lease_epoch AND l.worker_id = @worker_id::uuid
);

-- name: LeaseLock :one
-- First statement of every worker call on a Run. config is the Task's settings when the
-- Run was created. The row lock makes LeaseRequestTimeoutCancels skip the lease, so
-- cancel_reason cannot change before the call commits.
SELECT l.project_id, l.retry_step_id, l.retry_count, l.cancel_reason, r.config
FROM run_leases l
JOIN runs r ON r.id = l.run_id
WHERE l.run_id = @run_id::uuid AND l.lease_epoch = @lease_epoch::bigint AND l.worker_id = @worker_id::uuid
FOR UPDATE OF l;

-- name: LeaseScheduleStepRetry :one
-- Ends the attempt and puts the Run in run_delayed until @delay has passed. retry_count
-- counts the failed tries of @step_id, and starts again at 1 when another Step fails.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
    RETURNING run_id, project_id, task_id, retry_step_id, retry_count, lost_count
)
INSERT INTO run_delayed (run_id, project_id, task_id, ready_at, retry_step_id, retry_count, lost_count)
SELECT run_id, project_id, task_id, now() + @delay::interval, @step_id::text,
       CASE WHEN retry_step_id = @step_id::text THEN retry_count + 1 ELSE 1 END,
       lost_count
FROM released
RETURNING retry_count, ready_at;

-- name: LeaseResetStepRetry :exec
UPDATE run_leases
SET retry_step_id = NULL, retry_count = 0
WHERE run_id = @run_id::uuid AND retry_step_id = @step_id::text;

-- name: LeaseReleaseOfWorker :many
-- The leases of a worker that deregistered go back to the queue. Not the worker's fault:
-- lost_count stays as it is. A lease with a pending cancel ends its Run as the cancel
-- says instead. failed is true for a Run that ended.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id IN (
        SELECT run_id FROM run_leases
        WHERE worker_id = @worker_id::uuid
        ORDER BY run_id
        FOR UPDATE
    )
    RETURNING run_id, project_id, task_id, retry_step_id, retry_count, lost_count, cancel_reason
), timed_out AS (
    UPDATE runs
    SET status = 'failed', error_code = 'timeout', error_message = 'the attempt ran past the timeout of its Task', ended_at = now()
    FROM released
    WHERE runs.id = released.run_id AND released.cancel_reason = 'timeout'
    RETURNING runs.id
), requeued AS (
    INSERT INTO run_queue (run_id, project_id, task_id, ready_at, retry_step_id, retry_count, lost_count)
    SELECT run_id, project_id, task_id, now(), retry_step_id, retry_count, lost_count
    FROM released
    WHERE cancel_reason IS NULL
    RETURNING run_id
)
SELECT id AS run_id, true AS failed FROM timed_out
UNION ALL
SELECT run_id, false AS failed FROM requeued;

-- name: LeaseRequeueLost :many
-- The leases of dead workers: lost_count + 1, then back to the queue, or, above
-- @max_lost, the Run fails with attempt_lost. A lease with a pending cancel ends its Run
-- as the cancel says instead. failed is true for a Run that ended.
WITH lost AS (
    DELETE FROM run_leases
    WHERE run_id IN (
        SELECT run_id FROM run_leases
        WHERE worker_id = ANY (@worker_ids::uuid[])
        ORDER BY run_id
        FOR UPDATE
    )
    RETURNING run_id, project_id, task_id, retry_step_id, retry_count, lost_count + 1 AS lost_count, cancel_reason
), timed_out AS (
    UPDATE runs
    SET status = 'failed', error_code = 'timeout', error_message = 'the attempt ran past the timeout of its Task', ended_at = now()
    FROM lost
    WHERE runs.id = lost.run_id AND lost.cancel_reason = 'timeout'
    RETURNING runs.id
), failed AS (
    UPDATE runs
    SET status = 'failed', error_code = 'attempt_lost',
        error_message = 'the run was lost by too many workers that stopped while running it',
        ended_at = now()
    FROM lost
    WHERE runs.id = lost.run_id AND lost.cancel_reason IS NULL AND lost.lost_count > @max_lost::integer
    RETURNING runs.id
), requeued AS (
    INSERT INTO run_queue (run_id, project_id, task_id, ready_at, retry_step_id, retry_count, lost_count)
    SELECT run_id, project_id, task_id, now(), retry_step_id, retry_count, lost_count
    FROM lost
    WHERE cancel_reason IS NULL AND lost_count <= @max_lost::integer
    RETURNING run_id
)
SELECT id AS run_id, true AS failed FROM timed_out
UNION ALL
SELECT id AS run_id, true AS failed FROM failed
UNION ALL
SELECT run_id, false AS failed FROM requeued;

-- name: LeaseEndCancelled :one
-- The lease has a pending cancel: its Run ends as the cancel says, and the worker's call
-- changes nothing else.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
      AND cancel_reason = 'timeout'
    RETURNING run_id
)
UPDATE runs r
SET status = 'failed', error_code = 'timeout', error_message = 'the attempt ran past the timeout of its Task', ended_at = now()
FROM released
WHERE r.id = released.run_id
RETURNING r.id;

-- name: LeaseRequestTimeoutCancels :many
-- At most @batch_size attempts past their timeout get a pending cancel.
WITH due AS (
    SELECT run_id
    FROM run_leases
    WHERE timeout_at <= now() AND cancel_reason IS NULL
    ORDER BY timeout_at
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
)
UPDATE run_leases l
SET cancel_reason = 'timeout', cancel_requested_at = now()
FROM due
WHERE l.run_id = due.run_id
RETURNING l.run_id;

-- name: LeaseFinalizeUnackedCancels :many
-- At most @batch_size attempts whose worker did not answer their cancel within @grace end
-- their Runs on the server. A late CompleteStep gets STALE_LEASE; a late CompleteRun
-- changes nothing.
WITH due AS (
    SELECT run_id
    FROM run_leases
    WHERE cancel_reason IS NOT NULL AND cancel_requested_at <= now() - @grace::interval
    ORDER BY cancel_requested_at
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
), released AS (
    DELETE FROM run_leases l
    USING due
    WHERE l.run_id = due.run_id
    RETURNING l.run_id
)
UPDATE runs r
SET status = 'failed', error_code = 'timeout', error_message = 'the attempt ran past the timeout of its Task', ended_at = now()
FROM released
WHERE r.id = released.run_id
RETURNING r.id;

-- name: LeaseListPendingCancels :many
-- The attempts of the worker with a pending cancel, told again on a new stream.
SELECT run_id, lease_epoch
FROM run_leases
WHERE worker_id = @worker_id::uuid AND cancel_reason IS NOT NULL;

-- name: LeaseListPendingCancelsByDispatcher :many
SELECT l.run_id, l.lease_epoch, l.worker_id, w.stream_id::uuid AS stream_id
FROM run_leases l
JOIN workers w ON w.id = l.worker_id
WHERE l.cancel_reason IS NOT NULL
  AND w.dispatcher_id = @dispatcher_id::uuid
  AND w.stream_id IS NOT NULL
  AND w.ended_at IS NULL;

-- name: LeaseSuspendSleep :one
-- Ends the attempt: the Run sleeps in run_delayed until @duration has passed, and the
-- sleep Step is stored with its wake time. Same kind: the first write wins; another kind:
-- the code changed between deploys, so the new record replaces the old one.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
    RETURNING run_id, project_id, task_id, lost_count
), slept AS (
    INSERT INTO steps (run_id, step_id, kind, status, wake_at)
    SELECT run_id, @step_id::text, 'sleep', 'succeeded', now() + @duration::interval
    FROM released
    ON CONFLICT (run_id, step_id) DO UPDATE
        SET kind = EXCLUDED.kind, status = EXCLUDED.status, output = EXCLUDED.output,
            error_code = EXCLUDED.error_code, error_message = EXCLUDED.error_message,
            wake_at = EXCLUDED.wake_at, try_count = EXCLUDED.try_count, created_at = now()
        WHERE steps.kind <> EXCLUDED.kind
)
INSERT INTO run_delayed (run_id, project_id, task_id, ready_at, lost_count, sleep_step_id)
SELECT run_id, project_id, task_id, now() + @duration::interval, lost_count, @step_id::text
FROM released
RETURNING ready_at;

-- name: LeaseResolveWait :one
-- Ends the attempt of a wait whose Event the lookback found: the wait Step is stored with
-- the Event's payload and the Run goes back to the queue.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
    RETURNING run_id, project_id, task_id, lost_count
), recorded AS (
    INSERT INTO steps (run_id, step_id, kind, status, output)
    SELECT run_id, @step_id::text, 'wait', 'succeeded', sqlc.narg(payload)::bytea
    FROM released
    ON CONFLICT (run_id, step_id) DO UPDATE
        SET kind = EXCLUDED.kind, status = EXCLUDED.status, output = EXCLUDED.output,
            error_code = EXCLUDED.error_code, error_message = EXCLUDED.error_message,
            wake_at = EXCLUDED.wake_at, try_count = EXCLUDED.try_count, created_at = now()
        WHERE steps.kind <> EXCLUDED.kind
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, lost_count)
SELECT run_id, project_id, task_id, now(), lost_count
FROM released
RETURNING run_id;

-- name: LeaseSuspendWait :one
-- Ends the attempt: the Run waits in run_waits for an Event stored at or after @since,
-- or the Run's creation when it is NULL, until @timeout has passed.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
    RETURNING run_id, project_id, task_id, lost_count
)
INSERT INTO run_waits (run_id, project_id, task_id, step_id, event_name, event_key, since, deadline_at, lost_count)
SELECT released.run_id, released.project_id, released.task_id, @step_id::text, @event_name::text, @event_key::text,
       COALESCE(sqlc.narg(since)::timestamptz, r.created_at), now() + @timeout::interval, released.lost_count
FROM released
JOIN runs r ON r.id = released.run_id
RETURNING deadline_at;
