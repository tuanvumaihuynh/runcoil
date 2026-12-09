package postgres_test

import (
	"testing"
	"time"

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
