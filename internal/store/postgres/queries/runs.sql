-- name: RunMarkStarted :exec
UPDATE runs
SET status = 'running', started_at = (SELECT l.started_at FROM run_leases l WHERE l.run_id = runs.id)
WHERE id = ANY (@ids::uuid[]) AND status = 'queued';

-- name: RunListForAssign :many
SELECT r.id, t.name AS task_name, r.input, r.created_at
FROM runs r
JOIN tasks t ON t.id = r.task_id
WHERE r.id = ANY (@ids::uuid[]);

-- name: RunFinish :one
-- Ends the attempt that holds the lease. A pending cancel decides the result whatever
-- the worker sends: a timeout fails the Run with timeout, and the worker's output or error
-- is dropped. No row: the lease is not this attempt's, or the Run already ended.
WITH released AS (
    DELETE FROM run_leases
    WHERE run_id = @run_id::uuid AND lease_epoch = @lease_epoch::bigint AND worker_id = @worker_id::uuid
    RETURNING run_id, cancel_reason
)
UPDATE runs r
SET status        = CASE WHEN released.cancel_reason = 'timeout' THEN 'failed' ELSE @status::text END,
    output        = CASE WHEN released.cancel_reason IS NULL THEN sqlc.narg(output)::bytea END,
    error_code    = CASE WHEN released.cancel_reason = 'timeout' THEN 'timeout' ELSE sqlc.narg(error_code)::text END,
    error_message = CASE WHEN released.cancel_reason = 'timeout' THEN 'the attempt ran past the timeout of its Task'
                         ELSE sqlc.narg(error_message)::text END,
    ended_at      = now()
FROM released
WHERE r.id = released.run_id
RETURNING r.status, r.error_code;

-- name: RunGetStatus :one
SELECT status FROM runs WHERE id = @id::uuid;

-- name: RunListLastState :many
-- The status of the last Runs among @ids, and whether each is queued past its start
-- deadline. FireDueSchedules reads them in a statement of its own after ScheduleTakeDue
-- holds the schedules' locks, so its snapshot sees every Run committed before the lock.
SELECT r.id,
       COALESCE(r.status = 'running'
                OR (r.status = 'queued' AND (q.start_deadline_at IS NULL OR q.start_deadline_at > now())),
                false)::boolean AS active,
       COALESCE(r.status = 'queued' AND q.start_deadline_at <= now(),
                false)::boolean AS expired
FROM runs r
LEFT JOIN run_queue q ON q.run_id = r.id
WHERE r.id = ANY (@ids::uuid[]);

-- name: RunListActive :many
-- The Runs among @ids that are queued or running. FireDueSchedules reads any expired last
-- Run that QueueExpireRuns did not fail, to see whether a claim started it or the
-- deadline job failed it.
SELECT id FROM runs WHERE id = ANY (@ids::uuid[]) AND status IN ('queued', 'running');

-- name: RunCreateScheduled :exec
-- One queued Run per schedule tick, with no input. config keeps the Task's retry policy
-- and timeout, and the queue row its start deadline, as they are now; @start_deadline_ats
-- is the deadline of a Task that sets none.
WITH created AS (
    INSERT INTO runs (id, created_at, project_id, task_id, source, status, config)
    SELECT v.id, now(), t.project_id, t.id, 'schedule', 'queued',
           jsonb_build_object('retry', t.retry_policy, 'timeout', t.timeout)
    FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@task_ids::uuid[]) AS task_id) AS v
    JOIN tasks t ON t.id = v.task_id
    RETURNING id, project_id, task_id
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, start_deadline_at)
SELECT c.id, c.project_id, c.task_id, now(), COALESCE(now() + t.start_deadline, v.start_deadline_at)
FROM created c
JOIN tasks t ON t.id = c.task_id
JOIN (SELECT unnest(@ids::uuid[]) AS id, unnest(@start_deadline_ats::timestamptz[]) AS start_deadline_at) AS v
  ON v.id = c.id;

-- name: RunCreateTriggered :exec
-- One queued Run per pair of @event_ids and @task_ids, with the Event's payload as input.
-- config keeps the Task's retry policy and timeout, and the queue row its start deadline.
WITH v AS (
    SELECT unnest(@ids::uuid[]) AS id, unnest(@event_ids::uuid[]) AS event_id,
           unnest(@task_ids::uuid[]) AS task_id
), created AS (
    INSERT INTO runs (id, created_at, project_id, task_id, source, event_id, status, input, config)
    SELECT v.id, now(), t.project_id, t.id, 'event', e.id, 'queued', e.payload,
           jsonb_build_object('retry', t.retry_policy, 'timeout', t.timeout)
    FROM v
    JOIN events e ON e.id = v.event_id
    JOIN tasks t ON t.id = v.task_id
    RETURNING id, project_id, task_id
)
INSERT INTO run_queue (run_id, project_id, task_id, ready_at, start_deadline_at)
SELECT c.id, c.project_id, c.task_id, now(), now() + t.start_deadline
FROM created c
JOIN tasks t ON t.id = c.task_id;

-- name: RunCreateInvoked :one
-- One Run of the Task with the ID @task_id, or with no @task_id the Task named by @app and
-- @name, in the project, with @input. With no @delay it is queued at once; with one it
-- waits in run_delayed. config keeps the Task's retry policy and timeout, and the queue
-- row its start deadline, counted from when the Run is ready. An archived Task makes
-- no Run and returns archived. No row: the project has no such Task.
WITH t AS (
    SELECT id, project_id, retry_policy, timeout, start_deadline, archived_at
    FROM tasks
    WHERE project_id = @project_id::uuid
      AND CASE WHEN sqlc.narg(task_id)::uuid IS NULL
               THEN app = @app::text AND name = @name::text
               ELSE id = sqlc.narg(task_id)::uuid
          END
), created AS (
    INSERT INTO runs (id, created_at, project_id, task_id, source, status, input, config)
    SELECT @id::uuid, now(), t.project_id, t.id, 'invoke', 'queued', sqlc.narg(input)::bytea,
           jsonb_build_object('retry', t.retry_policy, 'timeout', t.timeout)
    FROM t
    WHERE t.archived_at IS NULL
    RETURNING id, project_id, task_id
), queued AS (
    INSERT INTO run_queue (run_id, project_id, task_id, ready_at, start_deadline_at)
    SELECT c.id, c.project_id, c.task_id, now(), now() + t.start_deadline
    FROM created c, t
    WHERE sqlc.narg(delay)::interval IS NULL
    RETURNING run_id
), delayed AS (
    INSERT INTO run_delayed (run_id, project_id, task_id, ready_at, start_deadline_at)
    SELECT c.id, c.project_id, c.task_id, now() + sqlc.narg(delay)::interval,
           now() + sqlc.narg(delay)::interval + t.start_deadline
    FROM created c, t
    WHERE sqlc.narg(delay)::interval IS NOT NULL
    RETURNING run_id
)
SELECT (archived_at IS NOT NULL)::boolean AS archived FROM t;

-- name: RunList :many
SELECT r.id, r.status, r.task_id, t.app AS task_app, t.name AS task_name, r.error_code,
       r.created_at, r.started_at, r.ended_at
FROM runs r
JOIN tasks t ON t.id = r.task_id
WHERE r.project_id = @project_id::uuid
  AND (cardinality(@statuses::text[]) = 0 OR r.status = ANY (@statuses::text[]))
  AND (sqlc.narg(task_id)::uuid IS NULL OR r.task_id = sqlc.narg(task_id)::uuid)
  AND (sqlc.narg(after_id)::uuid IS NULL OR r.id < sqlc.narg(after_id)::uuid)
ORDER BY r.id DESC
LIMIT @page_limit::integer;

-- name: RunGetWithAttempt :one
-- One statement, so the Run is seen in at most one of run_queue, run_delayed, run_waits
-- and run_leases.
SELECT r.id, r.status, r.task_id, t.app AS task_app, t.name AS task_name, r.input, r.config,
       r.output, r.error_code, r.error_message, r.created_at, r.started_at, r.ended_at,
       q.ready_at AS queue_ready_at, q.retry_step_id AS queue_retry_step_id,
       q.retry_count AS queue_retry_count, q.start_deadline_at AS queue_start_deadline_at,
       d.ready_at AS delayed_ready_at, d.retry_step_id AS delayed_retry_step_id,
       d.retry_count AS delayed_retry_count, d.start_deadline_at AS delayed_start_deadline_at,
       d.sleep_step_id AS delayed_sleep_step_id,
       w.step_id AS wait_step_id, w.event_name AS wait_event_name, w.event_key AS wait_event_key,
       w.deadline_at AS wait_deadline_at,
       l.worker_id AS lease_worker_id, l.started_at AS lease_started_at
FROM runs r
JOIN tasks t ON t.id = r.task_id
LEFT JOIN run_queue q ON q.run_id = r.id
LEFT JOIN run_delayed d ON d.run_id = r.id
LEFT JOIN run_waits w ON w.run_id = r.id
LEFT JOIN run_leases l ON l.run_id = r.id
WHERE r.project_id = @project_id::uuid
  AND r.id = @id::uuid;

-- name: RunReadSnapshot :exec
SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY;
