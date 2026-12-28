-- name: EventCreate :exec
INSERT INTO events (id, project_id, name, key, payload)
VALUES (@id::uuid, @project_id::uuid, @name::text, sqlc.narg(key)::text, sqlc.narg(payload)::bytea);

-- name: EventInboxAdd :exec
INSERT INTO event_inbox (event_id, project_id) VALUES (@event_id::uuid, @project_id::uuid);

-- name: EventKeyLock :exec
-- Serializes a wait's lookback and insert with the processor's resolve on the same key.
-- The same hash as EventKeysLock.
SELECT pg_advisory_xact_lock(hashtextextended(format('%s:%s:%s', @project_id::uuid, @name::text, @key::text), 0));

-- name: EventFindSince :one
-- The earliest Event of the name and key stored at or after @since, or the Run's creation
-- when it is NULL.
SELECT e.id, e.payload
FROM events e
WHERE e.project_id = @project_id::uuid AND e.name = @name::text AND e.key = @key::text
  AND e.created_at >= COALESCE(sqlc.narg(since)::timestamptz, (SELECT r.created_at FROM runs r WHERE r.id = @run_id::uuid))
ORDER BY e.created_at, e.id
LIMIT 1;

-- name: EventInboxTake :many
-- At most @batch_size Events to process, oldest first. Another processor skips them.
-- MATERIALIZED: picks the batch once, or a bad plan could take more than @batch_size.
WITH batch AS MATERIALIZED (
    SELECT event_id FROM event_inbox
    ORDER BY event_id
    LIMIT @batch_size::integer
    FOR UPDATE SKIP LOCKED
)
DELETE FROM event_inbox
WHERE event_id IN (SELECT event_id FROM batch)
RETURNING event_id;

-- name: EventKeysLock :exec
-- Locks the keys of the batch in sorted order, so two batches never lock in opposite
-- orders. PostgreSQL runs the volatile target list after ORDER BY.
SELECT pg_advisory_xact_lock(s.h)
FROM (
    SELECT DISTINCT hashtextextended(format('%s:%s:%s', project_id, name, key), 0) AS h
    FROM events
    WHERE id = ANY (@event_ids::uuid[]) AND key IS NOT NULL
) s
ORDER BY s.h;
