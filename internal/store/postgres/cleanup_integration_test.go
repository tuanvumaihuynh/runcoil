package postgres_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationDeleteExpiredIdempotencyKeys(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	for i, expiresIn := range []string{"-1 hour", "-1 minute", "1 hour"} {
		f.exec(`INSERT INTO idempotency_keys (project_id, scope, key, target_id, expires_at)
		        VALUES ($1, 'invoke', $2, $3, now() + $4::interval)`, f.projectID, string(rune('a'+i)), uuid.NewV7(), expiresIn)
	}

	n, err := f.store.DeleteExpiredIdempotencyKeys(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "one batch at a time")

	n, err = f.store.DeleteExpiredIdempotencyKeys(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM idempotency_keys`))
}

func TestIntegrationDeleteEndedSessions(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	var userID uuid.UUID
	require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT id FROM users`).Scan(&userID))

	for i, s := range []struct{ expiresIn, seenAgo string }{
		{"-1 minute", "0"},
		{"1 day", "2 hours"},
		{"1 day", "5 minutes"},
	} {
		f.exec(`INSERT INTO sessions (token_hash, user_id, last_seen_at, expires_at)
		        VALUES ($1, $2, now() - $3::interval, now() + $4::interval)`, []byte{byte(i)}, userID, s.seenAgo, s.expiresIn)
	}

	n, err := f.store.DeleteEndedSessions(context.Background(), time.Hour, 10)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM sessions`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte{2}))
}

func TestIntegrationDeleteEndedSessionsKeepsOneBeingRefreshed(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	f.exec(`INSERT INTO sessions (token_hash, user_id, last_seen_at, expires_at)
	        SELECT 'a', id, now() - interval '2 hours', now() + interval '1 day' FROM users`)

	tx, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `UPDATE sessions SET last_seen_at = now()`)
	require.NoError(t, err)

	deleteCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	n, err := f.store.DeleteEndedSessions(deleteCtx, time.Hour, 10)
	require.NoError(t, err, "the delete does not wait for the refresh")
	assert.Zero(t, n)
	require.NoError(t, tx.Commit(ctx))

	assert.Equal(t, 1, f.count(`SELECT count(*) FROM sessions`))
}

func TestIntegrationDeleteEndedWorkers(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	live := f.worker()
	recent := f.worker()
	old := f.worker()
	f.exec(`UPDATE workers SET ended_at = now() - interval '1 hour', end_reason = 'deregistered' WHERE id = $1`, recent)
	f.exec(`UPDATE workers SET ended_at = now() - interval '31 days', end_reason = 'deregistered' WHERE id = $1`, old)

	n, err := f.store.DeleteEndedWorkers(context.Background(), 30*24*time.Hour, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Zero(t, f.count(`SELECT count(*) FROM workers WHERE id = $1`, old))
	assert.Equal(t, 2, f.count(`SELECT count(*) FROM workers WHERE id IN ($1, $2)`, live, recent))
}
