package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
}

func TestIntegrationCreatePartitionsFillsTheNextDaysOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	ctx := context.Background()

	created, err := f.store.CreatePartitions(ctx, 5)
	require.NoError(t, err)
	assert.Len(t, created, 6, "days 4 and 5 for each table; today is in the legacy partition")

	created, err = f.store.CreatePartitions(ctx, 5)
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

	// A negative age puts the cutoff three days ahead, so today's legacy partitions and the
	// next two days are expired.
	res, err := f.store.DropExpiredPartitions(ctx, -72*time.Hour)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"runs_legacy", "steps_legacy", "events_legacy"}, res.Kept)
	assert.Len(t, res.Dropped, 6)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs WHERE id = $1`, lease.RunID))

	f.exec(`DELETE FROM run_leases WHERE run_id = $1`, lease.RunID)
	f.process()

	res, err = f.store.DropExpiredPartitions(ctx, -72*time.Hour)
	require.NoError(t, err)
	assert.Empty(t, res.Kept)
	assert.ElementsMatch(t, []string{"runs_legacy", "steps_legacy", "events_legacy"}, res.Dropped)
	assert.Zero(t, f.count(`SELECT count(*) FROM steps`))

	created, err := f.store.CreatePartitions(ctx, 3)
	require.NoError(t, err)
	assert.Len(t, created, 9, "today and the next two days come back for each table")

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
