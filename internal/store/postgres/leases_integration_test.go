package postgres_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
)

func TestIntegrationTimeoutCancel(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	ctx := context.Background()

	t.Run("an attempt past its timeout gets a pending cancel once", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.exec(`UPDATE run_leases SET timeout_at = now() - interval '1 second' WHERE run_id = $1`, lease.RunID)

		n, err := f.store.RequestTimeoutCancels(ctx, 500)
		require.NoError(t, err)
		assert.Equal(t, 1, n)

		again, err := f.store.RequestTimeoutCancels(ctx, 500)
		require.NoError(t, err)
		assert.Zero(t, again)
	})

	t.Run("a pending cancel is listed for the dispatcher that holds the stream", func(t *testing.T) {
		worker := f.worker()
		lease := f.leasedRun(worker)
		f.leasedRun(worker)
		f.requestCancel(lease)

		dispatcherID, streamID := uuid.NewV7(), uuid.NewV7()
		f.exec(`UPDATE workers SET dispatcher_id = $2, stream_id = $3 WHERE id = $1`, worker, dispatcherID, streamID)

		cancels, err := f.store.ListPendingCancels(ctx, dispatcherID)
		require.NoError(t, err)
		assert.Equal(t, []domain.LeaseCancel{{WorkerID: worker, StreamID: streamID, Lease: lease}}, cancels)

		cancels, err = f.store.ListPendingCancels(ctx, uuid.NewV7())
		require.NoError(t, err)
		assert.Empty(t, cancels)
	})

	t.Run("an unanswered cancel ends the Run after the grace", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.requestCancel(lease)

		n, err := f.store.FinalizeUnackedCancels(ctx, time.Hour, 500)
		require.NoError(t, err)
		assert.Zero(t, n, "within the grace")

		n, err = f.store.FinalizeUnackedCancels(ctx, 0, 500)
		require.NoError(t, err)
		assert.Positive(t, n)

		status, code := f.runEnd(lease.RunID)
		assert.Equal(t, "failed", status)
		assert.Equal(t, "timeout", *code)
		assert.Empty(t, f.table(lease.RunID))
	})

	t.Run("CompleteStep on a cancelled lease ends the Run and stores no Step", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.requestCancel(lease)

		_, err := f.store.CompleteStep(ctx, domain.CompleteStepParams{
			WorkerID: workerID, Lease: lease, StepID: "charge", Outcome: domain.StepOutcome{Output: []byte(`1`)},
		}, func(int, *domain.RetryPolicy) (time.Duration, bool) { return 0, false })

		require.ErrorIs(t, err, domain.ErrRunCancelled)
		_, ok := f.step(lease.RunID, "charge")
		assert.False(t, ok)
		status, _ := f.runEnd(lease.RunID)
		assert.Equal(t, "failed", status)
	})

	t.Run("CompleteRun on a cancelled lease ends the Run as the cancel says", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.requestCancel(lease)

		finished, err := f.store.FinishRun(ctx, workerID, lease, domain.RunEnd{Status: domain.RunStatusSucceeded, Output: []byte(`1`)})
		require.NoError(t, err)

		assert.Equal(t, domain.RunStatusFailed, finished.Status)
		assert.Equal(t, domain.FailureCodeTimeout, *finished.Code)
	})

	t.Run("Deregister ends a cancelled attempt and requeues the others", func(t *testing.T) {
		worker := f.worker()
		cancelled := f.leasedRun(worker)
		kept := f.leasedRun(worker)
		f.requestCancel(cancelled)

		released, err := f.store.Deregister(ctx, worker)
		require.NoError(t, err)

		assert.Equal(t, domain.ReleasedLeases{Requeued: 1, Failed: 1}, released)
		status, code := f.runEnd(cancelled.RunID)
		assert.Equal(t, "failed", status)
		assert.Equal(t, "timeout", *code)
		assert.Equal(t, "queue", f.table(kept.RunID))
	})

	t.Run("the reaper ends a cancelled attempt of a dead worker", func(t *testing.T) {
		worker := f.worker()
		cancelled := f.leasedRun(worker)
		lost := f.leasedRun(worker)
		f.requestCancel(cancelled)
		f.exec(`UPDATE workers SET heartbeat_at = now() - interval '1 hour' WHERE id = $1`, worker)

		dead, err := f.store.EndDeadWorkers(ctx, time.Minute, 5, 50)
		require.NoError(t, err)

		assert.Equal(t, 1, dead.Ended)
		status, code := f.runEnd(cancelled.RunID)
		assert.Equal(t, "failed", status)
		assert.Equal(t, "timeout", *code)
		assert.Equal(t, "queue", f.table(lost.RunID))
	})
}
