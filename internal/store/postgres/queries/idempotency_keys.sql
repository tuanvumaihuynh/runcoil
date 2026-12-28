-- name: IdempotencyKeyClaim :one
-- A row back: the key is the caller's, new or past its expiry. No row: another request
-- holds it; read it with IdempotencyKeyGet. A concurrent claim of the same key waits for
-- the first to commit or roll back.
INSERT INTO idempotency_keys (project_id, scope, key, target_id, expires_at)
VALUES (@project_id::uuid, @scope::text, @key::text, @target_id::uuid,
        now() + @expires_in::interval)
ON CONFLICT (project_id, scope, key) DO UPDATE
SET target_id  = EXCLUDED.target_id,
    expires_at = EXCLUDED.expires_at
WHERE idempotency_keys.expires_at < now()
RETURNING target_id;

-- name: IdempotencyKeyGet :one
SELECT target_id
FROM idempotency_keys
WHERE project_id = @project_id::uuid
  AND scope = @scope::text
  AND key = @key::text;

-- name: IdempotencyKeyDeleteExpired :execrows
-- SKIP LOCKED leaves a key that a claim is renewing. MATERIALIZED picks the batch once: the
-- planner may run a subquery again for each row, and delete more than the batch.
WITH batch AS MATERIALIZED (
    SELECT project_id, scope, key
    FROM idempotency_keys
    WHERE expires_at < now()
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
)
DELETE FROM idempotency_keys k
USING batch
WHERE k.project_id = batch.project_id
  AND k.scope = batch.scope
  AND k.key = batch.key;
