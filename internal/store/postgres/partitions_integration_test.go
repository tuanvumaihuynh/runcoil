package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

// partitionsOf lists the partitions of parent by name.
func (f *fixture) partitionsOf(parent string) []string {
	f.t.Helper()

	rows, err := f.pool.Query(context.Background(),
		`SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		 WHERE i.inhparent = $1::text::regclass ORDER BY c.relname`, parent)
	require.NoError(f.t, err)
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		require.NoError(f.t, rows.Scan(&name))
		names = append(names, name)
	}

	require.NoError(f.t, rows.Err())

	return names
}

func TestIntegrationMigrationPartitionsByDay(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)

	for _, parent := range []string{"runs", "steps", "events"} {
		parts := f.partitionsOf(parent)
		require.Len(t, parts, 4, parent)
		assert.Contains(t, parts, parent+"_legacy")
	}

	assert.Zero(t, f.count(`SELECT count(*) FROM pg_constraint WHERE conname LIKE '%_bound_check'`),
		"the bounds that let the attach skip its scan are dropped after it")
}

func TestIntegrationCreatePartitionsFillsTheNextDaysOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()

	created, err := f.store.CreatePartitions(ctx, 6)
	require.NoError(t, err)
	assert.Len(t, created, 6, "days 5 and 6 for each table; today and tomorrow are in the legacy partition")

	created, err = f.store.CreatePartitions(ctx, 6)
	require.NoError(t, err)
	assert.Empty(t, created)
	assert.Len(t, f.partitionsOf("runs"), 6)
}

func TestIntegrationDropKeepsADayWithUnfinishedWork(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()

	lease := f.leasedRun(f.worker())
	f.exec(`INSERT INTO steps (run_id, step_id, kind, status) VALUES ($1, 'charge', 'do', 'succeeded')`, lease.RunID)
	f.send(f.event("order.paid", "42", ""))

	// A negative age puts the cutoff four days ahead, so the legacy partitions and the
	// next two days are expired.
	res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"runs_legacy", "steps_legacy", "events_legacy"}, res.Kept)
	assert.Len(t, res.Dropped, 6)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs WHERE id = $1`, lease.RunID))

	f.exec(`DELETE FROM run_leases WHERE run_id = $1`, lease.RunID)
	f.process()

	res, err = f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)
	assert.Empty(t, res.Kept)
	assert.ElementsMatch(t, []string{"runs_legacy", "steps_legacy", "events_legacy"}, res.Dropped)
	assert.Zero(t, f.count(`SELECT count(*) FROM steps`))

	created, err := f.store.CreatePartitions(ctx, 3)
	require.NoError(t, err)
	assert.Len(t, created, 12, "today and the next three days come back for each table")

	f.leasedRun(f.worker())
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs`))
}

func TestIntegrationDropFinishesAnEarlierPass(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	f.exec(`ALTER TABLE steps DETACH PARTITION steps_legacy`)

	res, err := f.store.DropExpiredPartitions(context.Background(), 30*24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, []string{"steps_legacy"}, res.Dropped)
	assert.Zero(t, f.count(`SELECT count(*) FROM pg_class WHERE relname = 'steps_legacy'`))
}

func TestIntegrationDropFinalizesADetachCutShort(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()
	newest := f.partitionsOf("runs")[3]

	// A detach that gives up while a transaction reads runs stays pending, and blocks any
	// other concurrent detach of runs until it is finalized.
	reader, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = reader.Exec(ctx, `SELECT count(*) FROM runs`)
	require.NoError(t, err)

	conn, err := f.pool.Acquire(ctx)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `SET statement_timeout = '300ms'`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `ALTER TABLE runs DETACH PARTITION `+newest+` CONCURRENTLY`)
	require.Error(t, err)
	conn.Hijack().Close(ctx)
	require.NoError(t, reader.Commit(ctx))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM pg_inherits WHERE inhdetachpending`))

	res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)
	assert.Len(t, res.Dropped, 10, "the pending detach, though its day has not expired, and every expired day")
	assert.Empty(t, f.partitionsOf("runs"))
	assert.Len(t, f.partitionsOf("steps"), 1, "the last day ends after the cutoff")
}

func TestIntegrationDropGoesOnAfterATableFails(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()

	// A transaction that holds runs makes its detach give up after the lock timeout.
	locker, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = locker.Exec(ctx, `LOCK TABLE runs_legacy IN SHARE UPDATE EXCLUSIVE MODE`)
	require.NoError(t, err)

	res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.ErrorContains(t, err, "lock timeout")
	require.NoError(t, locker.Rollback(ctx))

	assert.Len(t, res.Dropped, 6, "steps and events are dropped")
	assert.Len(t, f.partitionsOf("runs"), 4)
	assert.Len(t, f.partitionsOf("steps"), 1)
	assert.Len(t, f.partitionsOf("events"), 1)
}

func TestIntegrationPartitionPassSkipsWhileAnotherServerHoldsTheLock(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()

	other, err := f.pool.Acquire(ctx)
	require.NoError(t, err)
	defer other.Release()

	_, err = other.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(0x72756e636f696c01))
	require.NoError(t, err)

	created, err := f.store.CreatePartitions(ctx, 6)
	require.NoError(t, err)
	assert.Empty(t, created)

	res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)
	assert.Empty(t, res.Dropped)
	assert.Len(t, f.partitionsOf("runs"), 4)

	missing, err := f.store.MissingPartitions(ctx, 6)
	require.NoError(t, err)
	assert.Len(t, missing, 6, "days 5 and 6 for each table")

	_, err = other.Exec(ctx, `SELECT pg_advisory_unlock($1)`, int64(0x72756e636f696c01))
	require.NoError(t, err)

	created, err = f.store.CreatePartitions(ctx, 6)
	require.NoError(t, err)
	assert.Len(t, created, 6)
}

// Every move of a Run between the hot tables is one statement, and so is the pass's check of
// them, so a pass never sees the Run in none of them.
func TestIntegrationRetentionKeepsAMovingRun(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()
	workerID := f.worker()
	lease := f.leasedRun(workerID)
	q := gen.Queries{}

	// One pass first, so the empty future days are gone and every later pass checks only
	// the legacy partitions, which hold the Run and its Steps.
	_, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)

	var stop atomic.Bool
	var passes atomic.Int64
	var dropped []string
	var mu sync.Mutex
	var wg sync.WaitGroup

	wg.Go(func() {
		for !stop.Load() {
			res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
			if !assert.NoError(t, err) {
				return
			}

			mu.Lock()
			dropped = append(dropped, res.Dropped...)
			mu.Unlock()
			passes.Add(1)
		}
	})

	dispatcherID, streamID := uuid.NewV7(), uuid.NewV7()
	f.exec(`INSERT INTO dispatchers (id) VALUES ($1)`, dispatcherID)
	f.exec(`UPDATE workers SET dispatcher_id = $2, stream_id = $3 WHERE id = $1`, workerID, dispatcherID, streamID)

	claim := func() domain.Lease {
		rows, err := q.LeaseClaim(ctx, f.pool, gen.LeaseClaimParams{
			SlotWorkers:   []uuid.UUID{workerID},
			StreamIds:     []uuid.UUID{streamID},
			DispatcherID:  dispatcherID,
			TaskIds:       []uuid.UUID{f.taskID},
			MaxCandidates: 1,
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].LeaseEpoch)

		return domain.Lease{RunID: *rows[0].RunID, Epoch: *rows[0].LeaseEpoch}
	}

	deadline := time.Now().Add(2 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		// lease -> run_delayed, and a sleep Step.
		_, err := f.store.Sleep(ctx, domain.SleepParams{WorkerID: workerID, Lease: lease, StepID: fmt.Sprintf("nap-%d", i)})
		require.NoError(t, err)

		// run_delayed -> run_queue -> run_leases.
		n, err := f.store.PromoteDueDelayed(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		lease = claim()

		// run_leases -> run_waits -> run_queue (a timed-out wait) -> run_leases.
		_, err = f.store.WaitForEvent(ctx, domain.WaitParams{
			WorkerID: workerID, Lease: lease, StepID: fmt.Sprintf("wait-%d", i), EventName: "never", EventKey: "k",
		})
		require.NoError(t, err)
		n, err = f.store.ExpireWaits(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		lease = claim()
	}

	stop.Store(true)
	wg.Wait()

	require.Greater(t, passes.Load(), int64(20), "the passes must overlap the moves")
	assert.NotContains(t, dropped, "runs_legacy")
	assert.NotContains(t, dropped, "steps_legacy")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs WHERE id = $1`, lease.RunID))
	assert.Positive(t, f.count(`SELECT count(*) FROM steps WHERE run_id = $1`, lease.RunID))

	// Once the Run ends, the next pass drops its day.
	_, err = f.store.FinishRun(ctx, workerID, lease, domain.RunEnd{Status: domain.RunStatusSucceeded})
	require.NoError(t, err)
	res, err := f.store.DropExpiredPartitions(ctx, -96*time.Hour)
	require.NoError(t, err)
	assert.Subset(t, res.Dropped, []string{"runs_legacy", "steps_legacy"})
}
