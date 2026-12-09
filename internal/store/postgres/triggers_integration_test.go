package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

// register declares the Tasks of app "shop", each with its triggers, and returns their IDs
// by name.
func (f *fixture) register(triggers map[string][]string) map[string]uuid.UUID {
	f.t.Helper()

	reg := domain.Registration{App: "shop", Slots: 1}
	for name, events := range triggers {
		reg.Tasks = append(reg.Tasks, domain.TaskDefinition{Name: name, Triggers: events})
	}

	session, err := domain.NewWorkerSession(reg, []byte(uuid.NewV7().String()))
	require.NoError(f.t, err)

	_, err = f.store.Register(context.Background(), []byte(f.apiKeyID.String()), session)
	require.NoError(f.t, err)

	ids := make(map[string]uuid.UUID, len(triggers))
	for name := range triggers {
		var id uuid.UUID
		err := f.pool.QueryRow(context.Background(),
			`SELECT id FROM tasks WHERE project_id = $1 AND app = 'shop' AND name = $2`, f.projectID, name).Scan(&id)
		require.NoError(f.t, err)

		ids[name] = id
	}

	return ids
}

type triggeredRun struct {
	TaskID uuid.UUID
	Input  []byte
	Table  string
}

// triggeredRuns returns the Runs that eventID started, by Task.
func (f *fixture) triggeredRuns(eventID uuid.UUID) map[uuid.UUID]triggeredRun {
	f.t.Helper()

	rows, err := f.pool.Query(context.Background(),
		`SELECT id, task_id, input FROM runs WHERE source = 'event' AND event_id = $1`, eventID)
	require.NoError(f.t, err)

	type row struct {
		ID     uuid.UUID
		TaskID uuid.UUID
		Input  []byte
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	require.NoError(f.t, err)

	runs := make(map[uuid.UUID]triggeredRun, len(found))
	for _, r := range found {
		require.NotContains(f.t, runs, r.TaskID, "two Runs of one Task for one Event")
		runs[r.TaskID] = triggeredRun{TaskID: r.TaskID, Input: r.Input, Table: f.table(r.ID)}
	}

	return runs
}

func TestIntegrationTriggersStartRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	tasks := f.register(map[string][]string{
		"notify": {"order.created"},
		"audit":  {"order.created", "order.paid"},
		"idle":   nil,
	})

	created := f.event("order.created", "", `{"id":1}`)
	f.send(created)
	paid := f.event("order.paid", "o-1", "")
	f.send(paid)
	other := f.event("order.shipped", "", "")
	f.send(other)

	processed := f.process()
	assert.Equal(t, domain.ProcessedEvents{Events: 3, Started: 3}, processed)

	runs := f.triggeredRuns(created.ID)
	require.Len(t, runs, 2)
	for _, task := range []string{"notify", "audit"} {
		run := runs[tasks[task]]
		assert.JSONEq(t, `{"id":1}`, string(run.Input), task)
		assert.Equal(t, "queue", run.Table, task)
	}

	runs = f.triggeredRuns(paid.ID)
	require.Len(t, runs, 1)
	assert.Contains(t, runs, tasks["audit"])
	assert.Nil(t, runs[tasks["audit"]].Input)

	assert.Empty(t, f.triggeredRuns(other.ID))
	assert.Zero(t, f.count(`SELECT count(*) FROM event_inbox`))
}

func TestIntegrationTriggersFollowRegister(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	before := f.event("order.created", "", "")
	f.send(before)

	tasks := f.register(map[string][]string{"notify": {"order.created", "order.paid"}})
	assert.Equal(t, 2, f.count(`SELECT count(*) FROM task_triggers WHERE task_id = $1`, tasks["notify"]))

	f.register(map[string][]string{"notify": {"order.paid"}})
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM task_triggers WHERE task_id = $1`, tasks["notify"]))

	created := f.event("order.created", "", "")
	f.send(created)
	paid := f.event("order.paid", "", "")
	f.send(paid)
	f.process()

	assert.Empty(t, f.triggeredRuns(before.ID), "an Event stored before the trigger starts nothing")
	assert.Empty(t, f.triggeredRuns(created.ID), "a removed trigger starts nothing")
	assert.Len(t, f.triggeredRuns(paid.ID), 1)

	f.register(map[string][]string{"notify": nil})
	assert.Zero(t, f.count(`SELECT count(*) FROM task_triggers`))
}

func TestIntegrationTriggerOfAnIdempotentEvent(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	f.register(map[string][]string{"notify": {"order.created"}})

	key := "order-1"
	var ids []uuid.UUID
	for range 3 {
		id, err := f.store.SendEvent(context.Background(), store.SendEventParams{
			Event:          f.event("order.created", "", ""),
			IdempotencyKey: &key,
			KeyTTL:         24 * time.Hour,
		})
		require.NoError(t, err)

		ids = append(ids, id)
	}

	f.process()
	assert.Equal(t, []uuid.UUID{ids[0], ids[0], ids[0]}, ids)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM runs WHERE source = 'event'`))
}

// TestIntegrationTriggersOfConcurrentProcessors runs several processors over the same
// inbox: each Event starts exactly one Run per triggered Task.
func TestIntegrationTriggersOfConcurrentProcessors(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	const events = 400

	f := newFixture(t)
	f.register(map[string][]string{"notify": {"order.created"}, "audit": {"order.created"}})

	for i := range events {
		key := ""
		if i%2 == 0 {
			key = fmt.Sprintf("o-%d", i%7)
		}

		f.send(f.event("order.created", key, ""))
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				processed, err := f.store.ProcessEvents(context.Background(), 25)
				if !assert.NoError(t, err) || processed.Events == 0 {
					return
				}
			}
		})
	}
	wg.Wait()

	assert.Equal(t, 2*events, f.count(`SELECT count(*) FROM runs WHERE source = 'event'`))
	assert.Equal(t, 2*events, f.count(`SELECT count(DISTINCT (event_id, task_id)) FROM runs WHERE source = 'event'`))
	assert.Equal(t, 2*events, f.count(`SELECT count(*) FROM run_queue`))
}
