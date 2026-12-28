package postgres_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A table that was vacuumed near empty and filled again is planned as one row. The planner
// then runs a plain subquery once per row, and each run finds more rows to take.
func TestIntegrationBatchesKeepTheirSizeWithStaleStatistics(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	// The i-th row's id: a UUIDv7 of today, so that its Run has a partition.
	const id = `(left($1::text, 24) || lpad(to_hex(i), 12, '0'))::uuid`

	for _, tt := range []struct {
		name   string
		table  string
		insert string // $1 is a UUIDv7, $2 the project, $3 and $4 the first and last i
		args   []any
		take   func(batchSize int) error
	}{
		{
			"expired idempotency keys", "idempotency_keys",
			`INSERT INTO idempotency_keys (project_id, scope, key, target_id, expires_at)
			 SELECT $2, 'invoke', i::text, ` + id + `, now() - interval '1 hour' FROM generate_series($3::int, $4::int) i`,
			nil,
			func(n int) error { _, err := f.store.DeleteExpiredIdempotencyKeys(ctx, n); return err },
		},
		{
			"ended sessions", "sessions",
			`INSERT INTO sessions (token_hash, user_id, expires_at)
			 SELECT uuid_send(` + id + `), u.id, now() - interval '1 hour'
			 FROM users u, projects p, generate_series($3::int, $4::int) i WHERE p.id = $2`,
			nil,
			func(n int) error { _, err := f.store.DeleteEndedSessions(ctx, time.Hour, n); return err },
		},
		{
			"ended workers", "workers",
			`INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots, ended_at, end_reason)
			 SELECT ` + id + `, $2, $5, uuid_send(` + id + `), 'shop', '{}', 1, now() - interval '1 day', 'deregistered'
			 FROM generate_series($3::int, $4::int) i`,
			[]any{f.apiKeyID},
			func(n int) error { _, err := f.store.DeleteEndedWorkers(ctx, time.Hour, n); return err },
		},
		{
			"dead workers", "workers",
			`INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots, heartbeat_at)
			 SELECT ` + id + `, $2, $5, uuid_send(` + id + `), 'shop', '{}', 1, now() - interval '1 day'
			 FROM generate_series($3::int, $4::int) i`,
			[]any{f.apiKeyID},
			func(n int) error {
				if _, err := f.store.EndDeadWorkers(ctx, time.Hour, 3, n); err != nil {
					return err
				}
				_, err := f.pool.Exec(ctx, `DELETE FROM workers WHERE ended_at IS NOT NULL`)

				return err
			},
		},
		{
			"start deadlines", "run_queue",
			`INSERT INTO run_queue (run_id, project_id, task_id, ready_at, start_deadline_at)
			 SELECT ` + id + `, $2, $5, now(), now() - interval '1 hour' FROM generate_series($3::int, $4::int) i`,
			[]any{f.taskID},
			func(n int) error { _, err := f.store.ExpireStartDeadlines(ctx, n); return err },
		},
		{
			"delayed Runs", "run_delayed",
			`INSERT INTO run_delayed (run_id, project_id, task_id, ready_at)
			 SELECT ` + id + `, $2, $5, now() - interval '1 hour' FROM generate_series($3::int, $4::int) i`,
			[]any{f.taskID},
			func(n int) error { _, err := f.store.PromoteDueDelayed(ctx, n); return err },
		},
		{
			"timed out waits", "run_waits",
			`INSERT INTO run_waits (run_id, project_id, task_id, step_id, event_name, event_key, since, deadline_at)
			 SELECT ` + id + `, $2, $5, 'w', 'paid', 'k', now() - interval '2 hours', now() - interval '1 hour'
			 FROM generate_series($3::int, $4::int) i`,
			[]any{f.taskID},
			func(n int) error { _, err := f.store.ExpireWaits(ctx, n); return err },
		},
		{
			"events", "event_inbox",
			`INSERT INTO event_inbox (event_id, project_id) SELECT ` + id + `, $2 FROM generate_series($3::int, $4::int) i`,
			nil,
			func(n int) error { _, err := f.store.ProcessEvents(ctx, n); return err },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			insert := func(from, to int) {
				f.exec(tt.insert, append([]any{uuid.NewV7().String(), f.projectID, from, to}, tt.args...)...)
			}

			f.exec(`DELETE FROM ` + tt.table)
			f.exec(`ALTER TABLE ` + tt.table + ` SET (autovacuum_enabled = false)`)
			insert(1, 600)
			// The last row stays, so that VACUUM keeps the pages for the next rows.
			f.exec(`DELETE FROM ` + tt.table + ` WHERE ctid < (SELECT max(ctid) FROM ` + tt.table + `)`)
			f.exec(`VACUUM ANALYZE ` + tt.table)
			insert(1, 599)

			require.NoError(t, tt.take(500))
			assert.Equal(t, 100, f.count(`SELECT count(*) FROM `+tt.table), "rows left of 600")
		})
	}
}
