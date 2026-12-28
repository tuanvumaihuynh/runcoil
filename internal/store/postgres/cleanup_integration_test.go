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

// A table that was vacuumed near empty and filled again is planned as one row. The planner
// then runs a plain subquery once per row, and each run finds more rows to delete.
func TestIntegrationDeletesKeepTheBatchSizeWithStaleStatistics(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)

	for _, tt := range []struct {
		table  string
		insert string
		args   []any
		delete func(batchSize int) (int, error)
	}{
		{
			"idempotency_keys",
			`INSERT INTO idempotency_keys (project_id, scope, key, target_id, expires_at)
			 SELECT $1, 'invoke', i::text, gen_random_uuid(), now() - interval '1 hour' FROM generate_series($2::int, $3::int) i`,
			[]any{f.projectID},
			func(n int) (int, error) { return f.store.DeleteExpiredIdempotencyKeys(ctx, n) },
		},
		{
			"sessions",
			`INSERT INTO sessions (token_hash, user_id, expires_at)
			 SELECT int4send(i), u.id, now() - interval '1 hour' FROM users u, generate_series($1::int, $2::int) i`,
			nil,
			func(n int) (int, error) { return f.store.DeleteEndedSessions(ctx, time.Hour, n) },
		},
		{
			"workers",
			`INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots, ended_at, end_reason)
			 SELECT gen_random_uuid(), $1, $2, int4send(i), 'shop', '{}', 1, now() - interval '1 day', 'deregistered'
			 FROM generate_series($3::int, $4::int) i`,
			[]any{f.projectID, f.apiKeyID},
			func(n int) (int, error) { return f.store.DeleteEndedWorkers(ctx, time.Hour, n) },
		},
	} {
		t.Run(tt.table, func(t *testing.T) {
			f.exec(`ALTER TABLE ` + tt.table + ` SET (autovacuum_enabled = false)`)
			f.exec(tt.insert, append(tt.args, 1, 600)...)
			// The last row stays, so that VACUUM keeps the pages for the next rows.
			f.exec(`DELETE FROM ` + tt.table + ` WHERE ctid < (SELECT max(ctid) FROM ` + tt.table + `)`)
			f.exec(`VACUUM ANALYZE ` + tt.table)
			f.exec(tt.insert, append(tt.args, 1, 599)...)

			n, err := tt.delete(500)
			require.NoError(t, err)
			assert.Equal(t, 500, n)
		})
	}
}
