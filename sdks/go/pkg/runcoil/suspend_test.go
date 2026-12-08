package runcoil

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/sdks/go/pkg/step"
)

type settled struct {
	BankRef string `json:"bankRef"`
}

func waitingHandler(after *atomic.Bool) map[string]Handler {
	return map[string]Handler{
		"order": HandlerFunc(func(ctx context.Context, _ orderInput) (orderOutput, error) {
			if err := step.Sleep(ctx, "cool-off", time.Minute); err != nil {
				return orderOutput{}, err
			}

			got, err := step.WaitForEvent[settled](ctx, "settled", step.Match{Event: "payment.settled", Key: "42"}, time.Hour)
			if errors.Is(err, step.ErrWaitTimeout) {
				return orderOutput{Receipt: "timed out"}, nil
			}

			if err != nil {
				return orderOutput{}, err
			}

			id, err := step.SendEvent(ctx, "paid", step.Event{Name: "order.paid", Key: "42", Data: got})
			if err != nil {
				return orderOutput{}, err
			}

			after.Store(true)

			return orderOutput{Receipt: got.BankRef + "/" + id}, nil
		}),
	}
}

func TestSleepEndsTheAttempt(t *testing.T) {
	f, url := newFakeServer(t)
	st := newFakeStream()
	f.streams <- st

	var after atomic.Bool
	w := startWorker(t, url, waitingHandler(&after))
	st.send <- assignMsg("run-1", 1, "order", `{}`)

	assert.Equal(t, "cool-off", f.waitSuspend(t))
	f.attemptEnded(t, w, "run-1")
	assert.False(t, after.Load())

	f.mu.Lock()
	defer f.mu.Unlock()

	require.Len(t, f.sleeps, 1)
	assert.Equal(t, time.Minute, f.sleeps[0].GetDuration().AsDuration())
	assert.Equal(t, &runcoilv1.Lease{RunId: "run-1", Epoch: 1}, f.sleeps[0].GetLease())
}

func TestAWokenRunWaitsForItsEvent(t *testing.T) {
	f, url := newFakeServer(t)
	st := newFakeStream()
	f.streams <- st

	var after atomic.Bool
	w := startWorker(t, url, waitingHandler(&after))
	slept := &runcoilv1.StepRecord{StepId: "cool-off", Kind: runcoilv1.StepRecord_KIND_SLEEP, WakeAt: timestamppb.Now()}
	st.send <- assignMsg("run-1", 2, "order", `{}`, slept)

	assert.Equal(t, "settled", f.waitSuspend(t))
	f.attemptEnded(t, w, "run-1")

	f.mu.Lock()
	defer f.mu.Unlock()

	assert.Empty(t, f.sleeps, "a stored sleep does not sleep again")
	require.Len(t, f.waits, 1)
	assert.Equal(t, "payment.settled", f.waits[0].GetEventName())
	assert.Equal(t, "42", f.waits[0].GetEventKey())
	assert.Equal(t, time.Hour, f.waits[0].GetTimeout().AsDuration())
	assert.Nil(t, f.waits[0].GetSince())
}

func TestAResolvedWaitReturnsTheEventAndSends(t *testing.T) {
	f, url := newFakeServer(t)
	st := newFakeStream()
	f.streams <- st

	var after atomic.Bool
	startWorker(t, url, waitingHandler(&after))
	st.send <- assignMsg("run-1", 3, "order", `{}`,
		&runcoilv1.StepRecord{StepId: "cool-off", Kind: runcoilv1.StepRecord_KIND_SLEEP},
		&runcoilv1.StepRecord{
			StepId: "settled",
			Kind:   runcoilv1.StepRecord_KIND_WAIT,
			Result: &runcoilv1.StepRecord_Output{Output: []byte(`{"bankRef":"BR-7"}`)},
		},
	)

	run := f.waitRun(t)
	assert.JSONEq(t, `{"receipt":"BR-7/event-1"}`, string(run.GetOutput()))

	f.mu.Lock()
	defer f.mu.Unlock()

	require.Len(t, f.sends, 1)
	assert.Equal(t, "order.paid", f.sends[0].GetEventName())
	assert.JSONEq(t, `{"bankRef":"BR-7"}`, string(f.sends[0].GetPayload()))
}

func TestATimedOutWaitReturnsErrWaitTimeout(t *testing.T) {
	f, url := newFakeServer(t)
	st := newFakeStream()
	f.streams <- st

	var after atomic.Bool
	startWorker(t, url, waitingHandler(&after))
	st.send <- assignMsg("run-1", 3, "order", `{}`,
		&runcoilv1.StepRecord{StepId: "cool-off", Kind: runcoilv1.StepRecord_KIND_SLEEP},
		&runcoilv1.StepRecord{StepId: "settled", Kind: runcoilv1.StepRecord_KIND_WAIT, TimedOut: true},
	)

	run := f.waitRun(t)
	assert.JSONEq(t, `{"receipt":"timed out"}`, string(run.GetOutput()))
}

func TestAStoredSendIsNotSentAgain(t *testing.T) {
	f, url := newFakeServer(t)
	st := newFakeStream()
	f.streams <- st

	var after atomic.Bool
	startWorker(t, url, waitingHandler(&after))
	st.send <- assignMsg("run-1", 4, "order", `{}`,
		&runcoilv1.StepRecord{StepId: "cool-off", Kind: runcoilv1.StepRecord_KIND_SLEEP},
		&runcoilv1.StepRecord{
			StepId: "settled",
			Kind:   runcoilv1.StepRecord_KIND_WAIT,
			Result: &runcoilv1.StepRecord_Output{Output: []byte(`{"bankRef":"BR-7"}`)},
		},
		&runcoilv1.StepRecord{
			StepId: "paid",
			Kind:   runcoilv1.StepRecord_KIND_SEND,
			Result: &runcoilv1.StepRecord_Output{Output: []byte(`"event-0"`)},
		},
	)

	run := f.waitRun(t)
	assert.JSONEq(t, `{"receipt":"BR-7/event-0"}`, string(run.GetOutput()))

	f.mu.Lock()
	defer f.mu.Unlock()

	assert.Empty(t, f.sends)
}
