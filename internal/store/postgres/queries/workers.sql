-- name: WorkerCreate :exec
INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots)
VALUES (@id::uuid, @project_id::uuid, @api_key_id::uuid, @token_hash::bytea, @app::text,
        @task_ids::uuid[], @slots::integer);

-- name: WorkerGetBySessionToken :one
-- A revoked API key refuses the sessions it opened at their next call.
SELECT w.id, w.project_id, w.api_key_id, w.app, w.task_ids, w.slots
FROM workers w
JOIN api_keys k ON k.id = w.api_key_id
WHERE w.token_hash = @token_hash::bytea
  AND w.ended_at IS NULL
  AND k.revoked_at IS NULL;

-- name: WorkerAttachStream :one
-- FOR UPDATE, not the UPDATE's own lock: only FOR UPDATE conflicts with the claim's
-- FOR KEY SHARE, so a claim in flight on this worker commits first. A worker that opens a
-- stream is alive, so the attach counts as a heartbeat: the reaper does not end a worker
-- that moved to this server before the server's first flush.
UPDATE workers
SET dispatcher_id = @dispatcher_id::uuid, stream_id = @stream_id::uuid, heartbeat_at = now()
WHERE id IN (
    SELECT id FROM workers
    WHERE id = @id::uuid AND ended_at IS NULL
    FOR UPDATE
)
RETURNING id, task_ids, slots;

-- name: WorkerLockForClaim :one
-- FOR KEY SHARE conflicts only with FOR UPDATE: a worker moving to another stream either
-- waits for this claim to commit and then reconciles its leases, or makes this fence fail.
-- The heartbeat flush is a plain UPDATE and does not wait.
SELECT w.id
FROM workers w
JOIN api_keys k ON k.id = w.api_key_id
WHERE w.id = @id::uuid
  AND w.dispatcher_id = @dispatcher_id::uuid
  AND w.stream_id = @stream_id::uuid
  AND w.ended_at IS NULL
  AND k.revoked_at IS NULL
FOR KEY SHARE OF w;

-- name: WorkerFlushHeartbeats :exec
UPDATE workers w
SET heartbeat_at = GREATEST(w.heartbeat_at, v.ts)
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@beats::timestamptz[]) AS ts) AS v
WHERE w.id = v.id AND w.ended_at IS NULL;

-- name: WorkerDeregister :one
-- FOR UPDATE: a claim in flight on this worker commits first, then its fence fails.
UPDATE workers
SET ended_at = now(), end_reason = 'deregistered', stream_id = NULL
WHERE id IN (
    SELECT id FROM workers
    WHERE id = @id::uuid AND ended_at IS NULL
    FOR UPDATE
)
RETURNING id;

-- name: WorkerEndDead :many
-- Ends at most @batch_size sessions with no heartbeat for longer than @ttl. SKIP LOCKED: a
-- worker with a claim or a Listen in flight is taken on a later sweep. A session whose API
-- key was revoked stopped beating because its calls were refused.
-- MATERIALIZED: picks the batch once, or a bad plan could take more than @batch_size.
WITH batch AS MATERIALIZED (
    SELECT id FROM workers
    WHERE ended_at IS NULL AND heartbeat_at < now() - @ttl::interval
    ORDER BY heartbeat_at
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
)
UPDATE workers
SET ended_at = now(),
    end_reason = CASE
                   WHEN EXISTS (SELECT 1 FROM api_keys k WHERE k.id = workers.api_key_id AND k.revoked_at IS NOT NULL)
                   THEN 'revoked'
                   ELSE 'heartbeat_timeout'
                 END,
    stream_id = NULL
WHERE id IN (SELECT id FROM batch)
RETURNING id;

-- name: WorkerListLive :many
SELECT id, app, task_ids, slots, connected_at, heartbeat_at, ended_at, end_reason
FROM workers
WHERE project_id = @project_id::uuid
  AND ended_at IS NULL
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR id < sqlc.narg(after_id)::uuid)
ORDER BY id DESC
LIMIT @page_limit::integer;

-- name: WorkerListEnded :many
SELECT id, app, task_ids, slots, connected_at, heartbeat_at, ended_at, end_reason
FROM workers
WHERE project_id = @project_id::uuid
  AND ended_at IS NOT NULL
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR id < sqlc.narg(after_id)::uuid)
ORDER BY id DESC
LIMIT @page_limit::integer;

-- name: WorkerListLiveByTask :many
SELECT id, slots, connected_at, heartbeat_at
FROM workers
WHERE project_id = @project_id::uuid
  AND ended_at IS NULL
  AND @task_id::uuid = ANY (task_ids)
ORDER BY id DESC;

-- name: WorkerDeleteEnded :execrows
-- MATERIALIZED as in IdempotencyKeyDeleteExpired.
WITH batch AS MATERIALIZED (
    SELECT id
    FROM workers
    WHERE ended_at IS NOT NULL AND ended_at < now() - @max_age::interval
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
)
DELETE FROM workers w
USING batch
WHERE w.id = batch.id;
