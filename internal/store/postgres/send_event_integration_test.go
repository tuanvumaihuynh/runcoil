package postgres_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

func TestIntegrationSendEventStep(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	lease := f.leasedRun(workerID)
	ctx := context.Background()

	first, err := f.store.SendEventStep(ctx, domain.SendEventStepParams{
		WorkerID: workerID, Lease: lease, StepID: "paid", Event: f.event("order.paid", "42", `{"cents":100}`),
	})
	require.NoError(t, err)

	again, err := f.store.SendEventStep(ctx, domain.SendEventStepParams{
		WorkerID: workerID, Lease: lease, StepID: "paid", Event: f.event("order.paid", "42", `{"cents":100}`),
	})
	require.NoError(t, err)

	assert.Equal(t, first, again, "a resend returns the first record")
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM events`), "a resend stores no second Event")
	assert.Equal(t, "lease", f.table(lease.RunID), "the attempt goes on")

	var eventID string
	require.NoError(t, json.Unmarshal(first.Output, &eventID))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM events WHERE id = $1 AND project_id = $2`, eventID, f.projectID))
}

func TestIntegrationSendEventFromAStepWakesAWait(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	workerID := f.worker()
	waiting := f.leasedRun(workerID)
	sending := f.leasedRun(workerID)
	f.wait(workerID, waiting, "42", time.Hour)

	_, err := f.store.SendEventStep(context.Background(), domain.SendEventStepParams{
		WorkerID: workerID, Lease: sending, StepID: "settle", Event: f.event("payment.settled", "42", `"ok"`),
	})
	require.NoError(t, err)
	f.process()

	assert.Equal(t, "queue", f.table(waiting.RunID))
}

func TestIntegrationSendEventIdempotencyKey(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	f := newFixture(t)
	key := "bank/BR-7"
	ctx := context.Background()

	first, err := f.store.SendEvent(ctx, store.SendEventParams{Event: f.event("payment.settled", "42", `1`), IdempotencyKey: &key, KeyTTL: time.Hour})
	require.NoError(t, err)

	again, err := f.store.SendEvent(ctx, store.SendEventParams{Event: f.event("payment.settled", "43", `2`), IdempotencyKey: &key, KeyTTL: time.Hour})
	require.NoError(t, err)

	assert.Equal(t, first, again)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM events`))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM event_inbox`))
}
