package step

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/sdks/go/internal/runstate"
)

func TestOutsideARun(t *testing.T) {
	ctx := context.Background()

	assert.NoError(t, Sleep(ctx, "pause", time.Hour))

	_, err := WaitForEvent[int](ctx, "settled", Match{Event: "paid", Key: "1"}, time.Hour)
	assert.ErrorIs(t, err, ErrWaitTimeout)

	_, err = SendEvent(ctx, "paid", Event{Name: "paid"})
	assert.Error(t, err)
}

func TestSuspendSendsAndUnwinds(t *testing.T) {
	f, ctx := newFakeRun(nil)
	var got []runstate.Suspension
	f.st.Suspend = func(_ context.Context, s runstate.Suspension) { got = append(got, s) }

	assert.True(t, unwound(func() { _ = Sleep(ctx, "pause", time.Minute) }))
	since := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	assert.True(t, unwound(func() {
		_, _ = WaitForEvent[int](ctx, "settled", Match{Event: "paid", Key: "1", Since: since}, time.Hour)
	}))

	require.Len(t, got, 2)
	assert.Equal(t, time.Minute, *got[0].Sleep)
	assert.Equal(t, "settled", got[1].StepID)
	assert.Equal(t, &runstate.WaitRequest{EventName: "paid", EventKey: "1", Timeout: time.Hour, Since: &since}, got[1].Wait)
}

func TestARecordOfAnotherKindRunsTheStep(t *testing.T) {
	_, ctx := newFakeRun(map[string]runstate.Record{"pause": {Type: runstate.TypeDo, Succeeded: true, Output: []byte(`1`)}})
	f, _ := runstate.From(ctx)
	suspended := false
	f.Suspend = func(context.Context, runstate.Suspension) { suspended = true }

	assert.True(t, unwound(func() { _ = Sleep(ctx, "pause", time.Minute) }))
	assert.True(t, suspended, "the code changed from a Do to a sleep")
}

func TestSendEventStoresTheRecord(t *testing.T) {
	f, ctx := newFakeRun(nil)
	var sent []runstate.SendRequest
	f.st.Send = func(_ context.Context, e runstate.SendRequest) (runstate.Record, bool) {
		sent = append(sent, e)
		return runstate.Record{Type: runstate.TypeSend, Succeeded: true, Output: []byte(`"event-1"`)}, true
	}

	id, err := SendEvent(ctx, "paid", Event{Name: "order.paid", Key: "42", Data: map[string]int{"cents": 100}})
	require.NoError(t, err)

	assert.Equal(t, "event-1", id)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"cents":100}`, string(sent[0].Payload))
	rec, ok := f.st.Lookup("paid")
	assert.True(t, ok)
	assert.Equal(t, runstate.TypeSend, rec.Type)
}

func TestTheNewStepsRefuse(t *testing.T) {
	_, ctx := newFakeRun(nil)

	tests := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{name: "a negative sleep", call: func(ctx context.Context) error { return Sleep(ctx, "pause", -time.Second) }},
		{name: "a wait with no key", call: func(ctx context.Context) error {
			_, err := WaitForEvent[int](ctx, "settled", Match{Event: "paid"}, time.Hour)
			return err
		}},
		{name: "a wait with no timeout", call: func(ctx context.Context) error {
			_, err := WaitForEvent[int](ctx, "settled", Match{Event: "paid", Key: "1"}, 0)
			return err
		}},
		{name: "a send with no name", call: func(ctx context.Context) error {
			_, err := SendEvent(ctx, "paid", Event{})
			return err
		}},
		{name: "a NUL in the key", call: func(ctx context.Context) error {
			_, err := SendEvent(ctx, "paid", Event{Name: "paid", Key: "4\x002"})
			return err
		}},
		{name: "data JSON cannot encode", call: func(ctx context.Context) error {
			_, err := SendEvent(ctx, "paid", Event{Name: "paid", Data: make(chan int)})
			return err
		}},
		{name: "inside a Do", call: func(ctx context.Context) error {
			_, err := Do(ctx, "outer", func(ctx context.Context) (int, error) { return 0, Sleep(ctx, "pause", 0) })
			var stepErr *Error
			if assert.ErrorAs(t, err, &stepErr) {
				assert.Contains(t, stepErr.Message, "inside a Do")
			}

			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Error(t, tt.call(ctx))
		})
	}
}

type brokenData struct{}

func (brokenData) MarshalJSON() ([]byte, error) { return nil, errors.New("broken") }

func TestAStoredSendIgnoresItsData(t *testing.T) {
	_, ctx := newFakeRun(map[string]runstate.Record{"paid": {Type: runstate.TypeSend, Succeeded: true, Output: []byte(`"event-0"`)}})

	id, err := SendEvent(ctx, "paid", Event{Name: "paid", Data: brokenData{}})

	require.NoError(t, err)
	assert.Equal(t, "event-0", id)
}
