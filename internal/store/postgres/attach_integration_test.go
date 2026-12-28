package postgres_test

import (
	"context"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
)

func TestIntegrationAttachStreamListsWhatEndsBeforeAttached(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	ctx := context.Background()
	held, ended, cancelled := f.leasedRun(workerID), f.leasedRun(workerID), f.leasedRun(workerID)

	calls := 0
	var finishErr, cancelErr error
	result, err := f.store.AttachStream(ctx, domain.AttachStreamParams{
		WorkerID:     workerID,
		DispatcherID: uuid.NewV7(),
		StreamID:     uuid.NewV7(),
		Running:      []domain.Lease{held, ended, cancelled},
		MaxLost:      5,
		Attached: func() {
			calls++
			_, finishErr = f.store.FinishRun(ctx, workerID, ended, domain.RunEnd{Status: domain.RunStatusSucceeded, Output: []byte(`1`)})
			_, cancelErr = f.pool.Exec(ctx,
				`UPDATE run_leases SET cancel_reason = 'timeout', cancel_requested_at = now() WHERE run_id = $1`, cancelled.RunID)
		},
	})
	require.NoError(t, err)
	require.NoError(t, finishErr)
	require.NoError(t, cancelErr)

	assert.Equal(t, 1, calls)
	assert.Equal(t, []domain.Lease{ended}, result.NotHeld)
	assert.Equal(t, []domain.Lease{cancelled}, result.TimedOut)
}
