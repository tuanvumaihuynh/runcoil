-- name: IdempotencyKeyClaim :one
-- A row back: the key is the caller's, new or past its expiry. No row: another request
-- holds it; read it with IdempotencyKeyGet. A concurrent claim of the same key waits for
-- the first to commit or roll back.
INSERT INTO idempotency_keys (project_id, scope, key, fingerprint, target_id, expires_at)
VALUES (@project_id::uuid, @scope::text, @key::text, @fingerprint::bytea, @target_id::uuid,
        now() + @expires_in::interval)
ON CONFLICT (project_id, scope, key) DO UPDATE
SET fingerprint = EXCLUDED.fingerprint,
    target_id   = EXCLUDED.target_id,
    expires_at  = EXCLUDED.expires_at
WHERE idempotency_keys.expires_at < now()
RETURNING target_id;

-- name: IdempotencyKeyGet :one
SELECT fingerprint, target_id
FROM idempotency_keys
WHERE project_id = @project_id::uuid
  AND scope = @scope::text
  AND key = @key::text;
