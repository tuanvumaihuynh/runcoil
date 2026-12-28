-- name: TaskUpsert :one
INSERT INTO tasks (id, project_id, app, name, retry_policy, timeout, start_deadline)
VALUES (@id::uuid, @project_id::uuid, @app::text, @name::text, sqlc.narg(retry_policy)::jsonb,
        sqlc.narg(timeout)::interval, sqlc.narg(start_deadline)::interval)
ON CONFLICT (project_id, app, name) DO UPDATE
SET retry_policy       = EXCLUDED.retry_policy,
    timeout            = EXCLUDED.timeout,
    start_deadline     = EXCLUDED.start_deadline,
    updated_at         = CASE
                           WHEN (tasks.retry_policy, tasks.timeout, tasks.start_deadline)
                                IS DISTINCT FROM
                                (EXCLUDED.retry_policy, EXCLUDED.timeout, EXCLUDED.start_deadline)
                           THEN now()
                           ELSE tasks.updated_at
                         END,
    last_registered_at = now(),
    archived_at        = NULL
RETURNING id;

-- name: TaskListNamesByIDs :many
SELECT id, name
FROM tasks
WHERE project_id = @project_id::uuid
  AND id = ANY (@ids::uuid[]);

-- name: TaskListNames :many
SELECT app, id, name
FROM tasks
WHERE project_id = @project_id::uuid
  AND archived_at IS NULL
ORDER BY app, name;

-- name: TaskList :many
WITH page AS (
    SELECT t.id, t.project_id, t.app, t.name, t.last_registered_at, t.archived_at
    FROM tasks t
    WHERE t.project_id = @project_id::uuid
      AND (t.archived_at IS NOT NULL) = @archived::boolean
      AND (sqlc.narg(after_id)::uuid IS NULL OR t.id > sqlc.narg(after_id)::uuid)
    ORDER BY t.id
    LIMIT @page_limit::integer
),
live AS (
    SELECT declared.task_id, count(*) AS worker_count
    FROM workers w
    CROSS JOIN LATERAL unnest(w.task_ids) AS declared (task_id)
    WHERE w.project_id = @project_id::uuid AND w.ended_at IS NULL
    GROUP BY declared.task_id
)
SELECT t.id, t.app, t.name, t.last_registered_at, t.archived_at,
       s.cron AS schedule_cron, s.overlap_policy AS schedule_overlap_policy,
       s.next_tick_at AS schedule_next_tick_at, s.paused_at AS schedule_paused_at,
       lr.id AS last_run_id, lr.status AS last_run_status, lr.created_at AS last_run_created_at,
       coalesce(live.worker_count, 0)::integer AS live_worker_count
FROM page t
LEFT JOIN schedules s ON s.task_id = t.id
LEFT JOIN runs lr ON lr.id = (
    SELECT r.id
    FROM runs r
    WHERE r.project_id = t.project_id AND r.task_id = t.id
    ORDER BY r.id DESC
    LIMIT 1
)
LEFT JOIN live ON live.task_id = t.id
ORDER BY t.id;

-- name: TaskGet :one
SELECT t.id, t.app, t.name, t.retry_policy, t.start_deadline, t.created_at, t.last_registered_at,
       t.archived_at,
       (SELECT count(*) FROM run_queue q WHERE q.task_id = t.id)::bigint AS waiting_run_count,
       s.cron AS schedule_cron, s.overlap_policy AS schedule_overlap_policy,
       s.next_tick_at AS schedule_next_tick_at, s.paused_at AS schedule_paused_at,
       lr.id AS last_run_id, lr.status AS last_run_status, lr.created_at AS last_run_created_at
FROM tasks t
LEFT JOIN schedules s ON s.task_id = t.id
LEFT JOIN runs lr ON lr.id = (
    SELECT r.id
    FROM runs r
    WHERE r.project_id = t.project_id AND r.task_id = t.id
    ORDER BY r.id DESC
    LIMIT 1
)
WHERE t.project_id = @project_id::uuid
  AND t.id = @id::uuid;

-- name: TaskIsArchived :one
-- Named as in RunCreateInvoked.
SELECT (archived_at IS NOT NULL)::boolean AS archived
FROM tasks
WHERE project_id = @project_id::uuid
  AND CASE WHEN sqlc.narg(task_id)::uuid IS NULL
           THEN app = @app::text AND name = @name::text
           ELSE id = sqlc.narg(task_id)::uuid
      END;

-- name: TaskArchiveStale :execrows
-- Archives at most @batch_size Tasks that no worker declared for @grace while their App has
-- a live worker, or for @max_age while it has none, and removes their schedules and
-- triggers. SKIP LOCKED leaves a Task that a Register is storing. A Register that committed
-- after this statement's snapshot is seen only in the locked row, by last_registered_at.
WITH seen AS MATERIALIZED (
    SELECT declared.task_id, max(COALESCE(w.ended_at, 'infinity')) AS seen_at
    FROM workers w
    CROSS JOIN LATERAL unnest(w.task_ids) AS declared (task_id)
    GROUP BY declared.task_id
), live_apps AS MATERIALIZED (
    SELECT DISTINCT project_id, app FROM workers WHERE ended_at IS NULL
), batch AS MATERIALIZED (
    SELECT t.id
    FROM tasks t
    LEFT JOIN seen ON seen.task_id = t.id
    LEFT JOIN live_apps a ON a.project_id = t.project_id AND a.app = t.app
    WHERE t.archived_at IS NULL
      AND GREATEST(t.last_registered_at, seen.seen_at)
          < now() - CASE WHEN a.app IS NULL THEN @max_age::interval ELSE @grace::interval END
    LIMIT @batch_size::integer
    FOR UPDATE OF t SKIP LOCKED
), removed_schedules AS (
    DELETE FROM schedules WHERE task_id IN (SELECT id FROM batch)
), removed_triggers AS (
    DELETE FROM task_triggers WHERE task_id IN (SELECT id FROM batch)
)
UPDATE tasks
SET archived_at = now()
WHERE id IN (SELECT id FROM batch);
