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

func TestIntegrationSleep(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	ctx := context.Background()

	t.Run("a sleep waits in run_delayed and wakes into the queue", func(t *testing.T) {
		lease := f.leasedRun(workerID)

		wakeAt, err := f.store.Sleep(ctx, domain.SleepParams{WorkerID: workerID, Lease: lease, StepID: "cool-off", Duration: time.Hour})
		require.NoError(t, err)

		assert.WithinDuration(t, time.Now().Add(time.Hour), wakeAt, 5*time.Second)
		assert.Equal(t, "delayed", f.table(lease.RunID))

		st, ok := f.step(lease.RunID, "cool-off")
		require.True(t, ok)
		assert.Equal(t, "sleep", st.Kind)
		assert.WithinDuration(t, wakeAt, *st.WakeAt, time.Millisecond)

		detail, err := f.store.GetRunDetail(ctx, f.projectID, lease.RunID)
		require.NoError(t, err)
		require.NotNil(t, detail.Waiting)
		assert.Equal(t, domain.RunWaitSleep, detail.Waiting.Reason)
		assert.Equal(t, "cool-off", *detail.Waiting.StepID)

		f.exec(`UPDATE run_delayed SET ready_at = now() WHERE run_id = $1`, lease.RunID)
		_, err = f.store.PromoteDueDelayed(ctx, 500)
		require.NoError(t, err)
		assert.Equal(t, "queue", f.table(lease.RunID))
	})

	t.Run("a stale lease stores nothing", func(t *testing.T) {
		lease := f.leasedRun(workerID)

		_, err := f.store.Sleep(ctx, domain.SleepParams{WorkerID: uuid.NewV7(), Lease: lease, StepID: "cool-off"})

		require.ErrorIs(t, err, domain.ErrStaleLease)
		assert.Equal(t, "lease", f.table(lease.RunID))
		_, ok := f.step(lease.RunID, "cool-off")
		assert.False(t, ok)
	})

	t.Run("a pending cancel wins over a sleep", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.requestCancel(lease)

		_, err := f.store.Sleep(ctx, domain.SleepParams{WorkerID: workerID, Lease: lease, StepID: "cool-off"})

		require.ErrorIs(t, err, domain.ErrRunCancelled)
		status, code := f.runEnd(lease.RunID)
		assert.Equal(t, "failed", status)
		assert.Equal(t, "timeout", *code)
	})

	t.Run("a Do Step replaces a sleep of the same ID", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		_, err := f.store.Sleep(ctx, domain.SleepParams{WorkerID: workerID, Lease: lease, StepID: "pause", Duration: 0})
		require.NoError(t, err)

		f.exec(`DELETE FROM run_delayed WHERE run_id = $1`, lease.RunID)
		f.exec(`INSERT INTO run_leases (run_id, project_id, task_id, worker_id, lease_epoch) VALUES ($1, $2, $3, $4, $5)`,
			lease.RunID, f.projectID, f.taskID, workerID, lease.Epoch)

		_, err = f.store.CompleteStep(ctx, domain.CompleteStepParams{
			WorkerID: workerID, Lease: lease, StepID: "pause", Outcome: domain.StepOutcome{Output: []byte(`1`)},
		}, func(int, *domain.RetryPolicy) (time.Duration, bool) { return 0, false })
		require.NoError(t, err)

		st, _ := f.step(lease.RunID, "pause")
		assert.Equal(t, "do", st.Kind)
		assert.Nil(t, st.WakeAt)
	})
}
