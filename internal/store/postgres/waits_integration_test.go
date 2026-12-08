package postgres_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

const (
	raceRounds = 300
	// racePairs is how many waits race their Events at once in a round.
	racePairs = 8
)

func (f *fixture) wait(workerID uuid.UUID, lease domain.Lease, key string, timeout time.Duration) domain.WaitOutcome {
	f.t.Helper()

	outcome, err := f.store.WaitForEvent(context.Background(), domain.WaitParams{
		WorkerID:  workerID,
		Lease:     lease,
		StepID:    "settled",
		EventName: "payment.settled",
		EventKey:  key,
		Timeout:   timeout,
	})
	require.NoError(f.t, err)

	return outcome
}

func (f *fixture) send(e domain.Event) {
	f.t.Helper()

	_, err := f.store.SendEvent(context.Background(), store.SendEventParams{Event: e})
	require.NoError(f.t, err)
}

func (f *fixture) process() domain.ProcessedEvents {
	f.t.Helper()

	processed, err := f.store.ProcessEvents(context.Background(), 500)
	require.NoError(f.t, err)

	return processed
}

// jitter waits up to 200 microseconds, so each round of a race interleaves differently.
func jitter() {
	jitterUpTo(200 * time.Microsecond)
}

func jitterUpTo(d time.Duration) {
	time.Sleep(time.Duration(rand.Int64N(int64(d)))) //nolint:gosec // Test timing.
}

// TestIntegrationWaitEventRace runs a wait and the Event it waits for at the same time:
// the wait's lookback and insert on one connection, the send and the processor on another.
// Whatever the order, the Event resolves the wait (DESIGN 4.2).
func TestIntegrationWaitEventRace(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()

	for round := range raceRounds {
		leases := make([]domain.Lease, racePairs)
		for i := range leases {
			leases[i] = f.leasedRun(workerID)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})

		for i, lease := range leases {
			key := fmt.Sprintf("order-%d-%d", round, i)
			wg.Add(2)

			go func() {
				defer wg.Done()
				<-start
				jitter()
				f.wait(workerID, lease, key, time.Hour)
			}()

			go func() {
				defer wg.Done()
				<-start
				jitter()
				f.send(f.event("payment.settled", key, `{"bankRef":"BR-7"}`))
				f.process()
			}()
		}

		close(start)
		wg.Wait()

		for _, lease := range leases {
			require.Equal(t, "queue", f.table(lease.RunID), "round %d: the Event resolves the wait", round)

			st, ok := f.step(lease.RunID, "settled")
			require.True(t, ok, "round %d", round)
			assert.Equal(t, "succeeded", st.Status)
			assert.JSONEq(t, `{"bankRef":"BR-7"}`, string(st.Output))
		}
	}

	assert.Zero(t, f.count(`SELECT count(*) FROM event_inbox`))
}

// TestIntegrationWaitTimeoutEventRace runs the timeout of a wait and its Event at the same
// time. The Run gets one wait Step, the payload or timed_out, and is queued once (DESIGN 4.3).
func TestIntegrationWaitTimeoutEventRace(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	outcomes := map[string]int{}

	for round := range raceRounds {
		key := fmt.Sprintf("order-%d", round)
		lease := f.leasedRun(workerID)
		f.wait(workerID, lease, key, time.Microsecond)
		f.exec(`UPDATE run_waits SET deadline_at = now() - interval '1 second' WHERE run_id = $1`, lease.RunID)

		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)

		go func() {
			defer wg.Done()
			<-start
			// The processor takes four statements to reach its resolve, the expiry one.
			jitterUpTo(3 * time.Millisecond)
			_, err := f.store.ExpireWaits(context.Background(), 500)
			assert.NoError(t, err)
		}()

		go func() {
			defer wg.Done()
			<-start
			jitter()
			f.process()
		}()

		f.send(f.event("payment.settled", key, `{"bankRef":"BR-7"}`))
		close(start)
		wg.Wait()

		require.Equal(t, "queue", f.table(lease.RunID), "round %d", round)

		st, ok := f.step(lease.RunID, "settled")
		require.True(t, ok, "round %d", round)
		outcomes[st.Status]++

		if st.Status == "succeeded" {
			assert.JSONEq(t, `{"bankRef":"BR-7"}`, string(st.Output))
		} else {
			assert.Equal(t, "timed_out", st.Status)
			assert.Nil(t, st.Output)
		}
	}

	t.Logf("outcomes over %d rounds: %v", raceRounds, outcomes)
}

func TestIntegrationWaitLooksBack(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()

	t.Run("an Event sent before the wait resolves it", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.send(f.event("payment.settled", "early", `1`))

		outcome := f.wait(workerID, lease, "early", time.Hour)

		assert.True(t, outcome.Resolved)
		assert.Equal(t, "queue", f.table(lease.RunID))
	})

	t.Run("an Event of another key or name does not", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.send(f.event("payment.settled", "other", `1`))
		f.send(f.event("payment.failed", "mine", `1`))

		outcome := f.wait(workerID, lease, "mine", time.Hour)

		assert.False(t, outcome.Resolved)
		assert.Equal(t, "waits", f.table(lease.RunID))
	})

	t.Run("an Event before since does not", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.send(f.event("payment.settled", "since", `1`))
		since := time.Now().Add(time.Second)

		outcome, err := f.store.WaitForEvent(context.Background(), domain.WaitParams{
			WorkerID: workerID, Lease: lease, StepID: "settled",
			EventName: "payment.settled", EventKey: "since", Timeout: time.Hour, Since: &since,
		})
		require.NoError(t, err)

		assert.False(t, outcome.Resolved)
	})

	t.Run("a wait takes the earliest Event of a batch", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.wait(workerID, lease, "two", time.Hour)
		f.send(f.event("payment.settled", "two", `"first"`))
		f.send(f.event("payment.settled", "two", `"second"`))

		f.process()

		st, ok := f.step(lease.RunID, "settled")
		require.True(t, ok)
		assert.JSONEq(t, `"first"`, string(st.Output))
	})

	t.Run("a wait takes the earliest Event stored, even one another batch holds", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.wait(workerID, lease, "held", time.Hour)
		first := f.event("payment.settled", "held", `"first"`)
		f.send(first)
		f.send(f.event("payment.settled", "held", `"second"`))
		f.exec(`DELETE FROM event_inbox WHERE event_id = $1`, first.ID)

		f.process()

		st, ok := f.step(lease.RunID, "settled")
		require.True(t, ok)
		assert.JSONEq(t, `"first"`, string(st.Output))
	})

	t.Run("an expiry takes an Event stored before the deadline that no processor reached", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.wait(workerID, lease, "pending", time.Hour)
		f.send(f.event("payment.settled", "pending", `"late"`))
		f.exec(`UPDATE run_waits SET since = now() - interval '2 seconds', deadline_at = now() - interval '1 second' WHERE run_id = $1`, lease.RunID)
		f.exec(`UPDATE events SET created_at = (SELECT deadline_at FROM run_waits WHERE run_id = $1) - interval '500 milliseconds'
		        WHERE key = 'pending'`, lease.RunID)

		_, err := f.store.ExpireWaits(context.Background(), 500)
		require.NoError(t, err)

		st, ok := f.step(lease.RunID, "settled")
		require.True(t, ok)
		assert.Equal(t, "succeeded", st.Status)
		assert.JSONEq(t, `"late"`, string(st.Output))
		assert.Equal(t, "queue", f.table(lease.RunID))
	})

	t.Run("an Event stored after the deadline does not resolve the wait, whichever runs first", func(t *testing.T) {
		lease := f.leasedRun(workerID)
		f.wait(workerID, lease, "after", time.Hour)
		f.exec(`UPDATE run_waits SET since = now() - interval '2 seconds', deadline_at = now() - interval '1 second' WHERE run_id = $1`, lease.RunID)
		f.send(f.event("payment.settled", "after", `"after"`))

		f.process()
		assert.Equal(t, "waits", f.table(lease.RunID))

		_, err := f.store.ExpireWaits(context.Background(), 500)
		require.NoError(t, err)

		st, ok := f.step(lease.RunID, "settled")
		require.True(t, ok)
		assert.Equal(t, "timed_out", st.Status)
	})

	t.Run("an Event with no key goes to no inbox", func(t *testing.T) {
		before := f.count(`SELECT count(*) FROM event_inbox`)
		f.send(f.event("order.paid", "", ""))

		assert.Equal(t, before, f.count(`SELECT count(*) FROM event_inbox`))
	})
}

func TestIntegrationWaitOfACancelledLease(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	lease := f.leasedRun(workerID)
	f.requestCancel(lease)

	_, err := f.store.WaitForEvent(context.Background(), domain.WaitParams{
		WorkerID: workerID, Lease: lease, StepID: "settled", EventName: "paid", EventKey: "1", Timeout: time.Hour,
	})

	require.ErrorIs(t, err, domain.ErrRunCancelled)
	status, code := f.runEnd(lease.RunID)
	assert.Equal(t, "failed", status)
	assert.Equal(t, "timeout", *code)
	assert.Empty(t, f.table(lease.RunID))
}
