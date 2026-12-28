package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationRollbackFailsWaitingRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	waiting := f.leasedRun(workerID)
	f.wait(workerID, waiting, "order-1", time.Hour)
	queued := f.leasedRun(workerID)
	f.exec(`DELETE FROM run_leases WHERE run_id = $1`, queued.RunID)
	f.exec(`INSERT INTO run_queue (run_id, project_id, task_id, ready_at, lost_count)
	        VALUES ($1, $2, $3, now(), 0)`, queued.RunID, f.projectID, f.taskID)

	require.NoError(t, goose.DownTo(stdlib.OpenDBFromPool(f.pool), "migrations", 20261208090000))

	status, code := f.runEnd(waiting.RunID)
	require.Equal(t, "failed", status)
	assert.Equal(t, "error", *code)
	status, _ = f.runEnd(queued.RunID)
	assert.NotEqual(t, "failed", status)
}

func TestIntegrationRollbackKeepsTriggeredRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	f.register(map[string][]string{"notify": {"order.created"}})
	f.send(f.event("order.created", "", ""))
	f.process()

	db := stdlib.OpenDBFromPool(f.pool)
	require.NoError(t, goose.DownTo(db, "migrations", 20261209090000))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs WHERE source = 'invoke'`))

	require.NoError(t, goose.Up(db, "migrations"))
}

func TestIntegrationRollbackKeepsPartitionedRows(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	lease := f.leasedRun(f.worker())
	f.exec(`INSERT INTO steps (run_id, step_id, kind, status) VALUES ($1, 'charge', 'do', 'succeeded')`, lease.RunID)
	f.send(f.event("order.paid", "42", ""))

	require.NoError(t, goose.DownTo(stdlib.OpenDBFromPool(f.pool), "migrations", 20261209120000))

	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM steps`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM events`))
	assert.Zero(t, f.count(`SELECT count(*) FROM pg_inherits`))
}

func TestIntegrationBoundMigrationRunsAgainAfterACut(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	db := stdlib.OpenDBFromPool(f.pool)
	require.NoError(t, goose.DownTo(db, "migrations", 20261209120000))

	// A migration cut short before its first VALIDATE leaves the checks, here with a
	// cutover long past.
	f.exec(`ALTER TABLE runs ADD CONSTRAINT runs_bound_check CHECK (id < '01900000-0000-0000-0000-000000000000') NOT VALID`)
	f.exec(`ALTER TABLE steps ADD CONSTRAINT steps_bound_check CHECK (run_id < '01900000-0000-0000-0000-000000000000') NOT VALID`)
	f.exec(`ALTER TABLE events ADD CONSTRAINT events_bound_check CHECK (id < '01900000-0000-0000-0000-000000000000') NOT VALID`)

	require.NoError(t, goose.Up(db, "migrations"))

	f.leasedRun(f.worker())
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs_legacy`))
}

func TestIntegrationPartitionMigrationRunsAgainAfterItsRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	db := stdlib.OpenDBFromPool(f.pool)
	f.leasedRun(f.worker())

	require.NoError(t, goose.DownTo(db, "migrations", 20261209140000))
	require.NoError(t, goose.Up(db, "migrations"))

	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs_legacy`))
	assert.Len(t, f.partitionsOf("runs"), 4)
}

// tableShape lists the columns, constraints and indexes of a table, by name and definition.
func (f *fixture) tableShape(table string) []string {
	f.t.Helper()

	rows, err := f.pool.Query(context.Background(), `
		SELECT 'column ' || a.attname || ' ' || format_type(a.atttypid, a.atttypmod)
		       || CASE WHEN a.attnotnull THEN ' not null' ELSE '' END
		       || COALESCE(' default ' || pg_get_expr(d.adbin, d.adrelid), '')
		FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1::text::regclass AND a.attnum > 0 AND NOT a.attisdropped
		UNION ALL
		SELECT 'constraint ' || conname || ' ' || pg_get_constraintdef(oid)
		FROM pg_constraint WHERE conrelid = $1::text::regclass AND contype <> 'n'
		UNION ALL
		SELECT 'index ' || regexp_replace(pg_get_indexdef(indexrelid), ' ON (ONLY )?\S+', ' ON t')
		FROM pg_index WHERE indrelid = $1::text::regclass
		UNION ALL
		SELECT 'trigger ' || tgname FROM pg_trigger WHERE tgrelid = $1::text::regclass AND NOT tgisinternal
		UNION ALL
		SELECT 'policy ' || polname FROM pg_policy WHERE polrelid = $1::text::regclass
		UNION ALL
		SELECT 'referenced by ' || conname FROM pg_constraint WHERE confrelid = $1::text::regclass
		ORDER BY 1`, table)
	require.NoError(f.t, err)

	shape, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(f.t, err)

	return shape
}

func TestIntegrationPartitionedTablesKeepTheirShape(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	db := stdlib.OpenDBFromPool(f.pool)
	// From an empty database up to just before the partition migrations, so the shape is
	// the one the plain tables had on main, not the one the Down migration makes.
	require.NoError(t, goose.DownTo(db, "migrations", 0))
	require.NoError(t, goose.UpTo(db, "migrations", 20261209120000))

	before := map[string][]string{}
	for _, table := range []string{"runs", "steps", "events"} {
		before[table] = f.tableShape(table)
	}

	require.NoError(t, goose.Up(db, "migrations"))

	for _, table := range []string{"runs", "steps", "events"} {
		assert.ElementsMatch(t, before[table], f.tableShape(table), table)
	}
}

func TestIntegrationRollbackKeepsRowsWrittenMeanwhile(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()
	lease := f.leasedRun(f.worker())

	writer, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = writer.Exec(ctx, `INSERT INTO steps (run_id, step_id, kind, status) VALUES ($1, 'charge', 'do', 'succeeded')`, lease.RunID)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- goose.DownTo(stdlib.OpenDBFromPool(f.pool), "migrations", 20261209140000) }()

	require.Eventually(t, func() bool {
		return f.count(`SELECT count(*) FROM pg_locks WHERE NOT granted
		                AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`) > 0
	}, 10*time.Second, 10*time.Millisecond, "the rollback waits for the writer")
	require.NoError(t, writer.Commit(ctx))
	require.NoError(t, <-done)

	assert.Equal(t, 1, f.count(`SELECT count(*) FROM steps`))
}

func TestIntegrationRollbackDropsWhatAPassDetached(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	db := stdlib.OpenDBFromPool(f.pool)
	newest := f.partitionsOf("runs")[3]
	f.exec(`ALTER TABLE steps DETACH PARTITION steps_legacy`)
	f.exec(`ALTER TABLE runs DETACH PARTITION ` + newest)

	require.NoError(t, goose.DownTo(db, "migrations", 20261209120000))
	assert.Zero(t, f.count(`SELECT count(*) FROM pg_class WHERE relname IN ('steps_legacy', $1)`, newest))
	require.NoError(t, goose.Up(db, "migrations"))
}
