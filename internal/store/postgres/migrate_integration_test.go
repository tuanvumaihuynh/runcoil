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

	require.NoError(t, goose.Down(stdlib.OpenDBFromPool(f.pool), "migrations"))

	status, code := f.runEnd(waiting.RunID)
	require.Equal(t, "failed", status)
	assert.Equal(t, "error", *code)
	status, _ = f.runEnd(queued.RunID)
	assert.NotEqual(t, "failed", status)
}
