package postgres_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

var archiveParams = store.ArchiveStaleTasksParams{Grace: time.Hour, MaxAge: 30 * 24 * time.Hour, BatchSize: 10}

// workerOf makes a worker of the app shop that declares taskID. An empty endedAgo is live.
func (f *fixture) workerOf(taskID uuid.UUID, endedAgo string) {
	f.t.Helper()

	id := uuid.NewV7()
	f.exec(`INSERT INTO workers (id, project_id, api_key_id, token_hash, app, task_ids, slots, ended_at, end_reason)
	        VALUES ($1, $2, $3, $4, 'shop', ARRAY[$5::uuid], 10, now() - nullif($6, '')::interval,
	                CASE WHEN $6 <> '' THEN 'deregistered' END)`,
		id, f.projectID, f.apiKeyID, []byte(id.String()), taskID, endedAgo)
}

func (f *fixture) queuedRun(createdAgo string) uuid.UUID {
	f.t.Helper()

	id := uuid.NewV7()
	f.exec(`INSERT INTO runs (id, created_at, project_id, task_id, status, config, source)
	        VALUES ($1, now() - $2::interval, $3, $4, 'queued', '{}', 'invoke')`, id, createdAgo, f.projectID, f.taskID)
	f.exec(`INSERT INTO run_queue (run_id, project_id, task_id, ready_at) VALUES ($1, $2, $3, now())`, id, f.projectID, f.taskID)

	return id
}

func TestIntegrationArchiveStaleTasks(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	other := uuid.NewV7()
	tests := []struct {
		name          string
		registeredAgo string
		workers       func(f *fixture)
		want          int
	}{
		{name: "removed from the code", registeredAgo: "3 days", want: 1, workers: func(f *fixture) {
			f.workerOf(f.taskID, "2 hours")
			f.workerOf(other, "")
		}},
		{name: "an old worker is still live", registeredAgo: "3 days", workers: func(f *fixture) {
			f.workerOf(f.taskID, "")
			f.workerOf(other, "")
		}},
		{name: "the last worker left within the grace", registeredAgo: "3 days", workers: func(f *fixture) {
			f.workerOf(f.taskID, "2 hours")
			f.workerOf(f.taskID, "10 minutes")
			f.workerOf(other, "")
		}},
		{name: "registered within the grace", registeredAgo: "10 minutes", workers: func(f *fixture) {
			f.workerOf(other, "")
		}},
		{name: "the whole app is down", registeredAgo: "60 days", workers: func(f *fixture) {
			f.workerOf(f.taskID, "3 days")
		}},
		{name: "the only live worker stopped beating in an outage", registeredAgo: "3 days", workers: func(f *fixture) {
			f.workerOf(other, "")
			f.exec(`UPDATE workers SET heartbeat_at = now() - interval '2 days'`)
		}},
		{name: "the whole app is gone", registeredAgo: "60 days", want: 1, workers: func(f *fixture) {
			f.workerOf(f.taskID, "31 days")
		}},
		{name: "no worker row is left", registeredAgo: "60 days", want: 1, workers: func(*fixture) {}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.exec(`UPDATE tasks SET last_registered_at = now() - $1::interval`, tt.registeredAgo)
			tt.workers(f)

			n, err := f.store.ArchiveStaleTasks(context.Background(), archiveParams)
			require.NoError(t, err)
			assert.Equal(t, tt.want, n)
			assert.Equal(t, tt.want, f.count(`SELECT count(*) FROM tasks WHERE archived_at IS NOT NULL`))
		})
	}
}

func TestIntegrationArchivedTaskComesBackAtRegister(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	register := func() {
		session, err := domain.NewWorkerSession(domain.Registration{App: "shop", Slots: 1, Tasks: []domain.TaskDefinition{
			{Name: "orders", Schedule: &domain.Schedule{Cron: "0 2 * * *", Overlap: domain.OverlapSkip}, Triggers: []string{"paid"}},
		}}, []byte(uuid.NewV7().String()))
		require.NoError(t, err)
		_, err = f.store.Register(ctx, []byte(f.apiKeyID.String()), session)
		require.NoError(t, err)
	}
	invoke := func() error {
		_, err := f.store.InvokeTask(ctx, store.InvokeTaskParams{ID: uuid.NewV7(), ProjectID: f.projectID, App: "shop", Task: "orders"})
		return err
	}

	register()
	require.NoError(t, invoke())
	f.exec(`UPDATE tasks SET last_registered_at = now() - interval '60 days'`)
	f.exec(`DELETE FROM workers`)

	n, err := f.store.ArchiveStaleTasks(ctx, archiveParams)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	assert.Zero(t, f.count(`SELECT count(*) FROM schedules`))
	assert.Zero(t, f.count(`SELECT count(*) FROM task_triggers`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM run_queue`), "the waiting Run stays")
	require.ErrorIs(t, invoke(), domain.ErrTaskArchived)

	_, err = f.store.InvokeTask(ctx, store.InvokeTaskParams{ID: uuid.NewV7(), ProjectID: f.projectID, App: "shop", Task: "nope"})
	require.ErrorIs(t, err, domain.ErrTaskNotFound)

	apps, err := f.store.ListApps(ctx, f.projectID)
	require.NoError(t, err)
	assert.Empty(t, apps)

	listed, err := f.store.ListTasks(ctx, store.ListTasksParams{ProjectID: f.projectID, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, listed)

	listed, err = f.store.ListTasks(ctx, store.ListTasksParams{ProjectID: f.projectID, Archived: true, Limit: 10})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.NotNil(t, listed[0].ArchivedAt)

	detail, err := f.store.GetTaskDetail(ctx, f.projectID, f.taskID)
	require.NoError(t, err)
	assert.NotNil(t, detail.ArchivedAt)
	assert.Equal(t, 1, detail.WaitingRunCount)

	register()

	detail, err = f.store.GetTaskDetail(ctx, f.projectID, f.taskID)
	require.NoError(t, err)
	assert.Nil(t, detail.ArchivedAt)
	assert.NotNil(t, detail.Schedule)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM task_triggers`))
	require.NoError(t, invoke())
}

func TestIntegrationArchiveSkipsATaskBeingRegistered(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	f.exec(`UPDATE tasks SET last_registered_at = now() - interval '60 days'`)

	tx, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `UPDATE tasks SET last_registered_at = now(), archived_at = NULL`)
	require.NoError(t, err)

	archiveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	n, err := f.store.ArchiveStaleTasks(archiveCtx, archiveParams)
	require.NoError(t, err, "the archive does not wait for the register")
	assert.Zero(t, n)
}

func TestIntegrationFailArchivedRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	old, recent := f.queuedRun("31 days"), f.queuedRun("1 day")
	maxAge := 30 * 24 * time.Hour

	n, err := f.store.FailArchivedRuns(ctx, maxAge, 10)
	require.NoError(t, err)
	assert.Zero(t, n, "the Task is not archived")

	f.exec(`UPDATE tasks SET archived_at = now()`)

	n, err = f.store.FailArchivedRuns(ctx, maxAge, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	status, code := f.runEnd(old)
	assert.Equal(t, "failed", status)
	assert.Equal(t, new("task_archived"), code)
	assert.Empty(t, f.table(old))
	assert.Equal(t, "queue", f.table(recent))
}

func TestIntegrationFailArchivedRunsSkipsATaskBeingRegistered(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	f := newFixture(t)
	runID := f.queuedRun("31 days")
	f.exec(`UPDATE tasks SET archived_at = now()`)

	tx, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `UPDATE tasks SET archived_at = NULL`)
	require.NoError(t, err)

	failCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	n, err := f.store.FailArchivedRuns(failCtx, 30*24*time.Hour, 10)
	require.NoError(t, err, "it does not wait for the register")
	assert.Zero(t, n)
	assert.Equal(t, "queue", f.table(runID))
}
