package step

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/runcoil/runcoil/sdks/go/internal/runstate"
)

const (
	maxEventNameBytes = 255
	maxEventKeyBytes  = 1024
)

// ErrWaitTimeout is what WaitForEvent returns when its timeout passed with no Event.
var ErrWaitTimeout = errors.New("step: the wait timed out with no event")

var errInStep = errors.New("step: Sleep, WaitForEvent and SendEvent cannot run inside a Do function")

// Match picks the Event a wait takes: the earliest Event named Event with the key Key,
// sent at or after Since. A zero Since means when the Run was created, so an Event sent
// before the Run reached the wait still matches.
type Match struct {
	Event string
	Key   string
	Since time.Time
}

// Event is what SendEvent sends. Data is encoded as JSON; nil sends none. An Event with
// no Key resumes no wait.
type Event struct {
	Name string
	Key  string
	Data any
}

// Sleep pauses the Run for d. The attempt ends and frees its worker's slot, and the Run
// runs again after d, when Sleep returns nil at once. Outside a Run, Sleep returns nil at
// once.
func Sleep(ctx context.Context, id string, d time.Duration) error {
	st, inRun := runstate.From(ctx)
	if !inRun {
		return nil
	}

	if err := checkSuspend(ctx, id); err != nil {
		return err
	}

	if d < 0 {
		return fmt.Errorf("step %q: sleep must not be negative", id)
	}

	stepID, err := nextStepID(ctx, st, id)
	if err != nil {
		return err
	}

	if rec, ok := st.Lookup(stepID); ok && rec.Type == runstate.TypeSleep {
		return nil
	}

	st.Suspend(ctx, runstate.Suspension{StepID: stepID, Sleep: &d})
	runstate.Unwind()

	return nil
}

// WaitForEvent pauses the Run until an Event that m matches is sent, or timeout passes.
// The attempt ends and frees its worker's slot; the Run runs again with the Event, when
// WaitForEvent returns its Data decoded into T, or ErrWaitTimeout. Outside a Run it
// returns ErrWaitTimeout at once.
func WaitForEvent[T any](ctx context.Context, id string, m Match, timeout time.Duration) (T, error) {
	var zero T
	st, inRun := runstate.From(ctx)
	if !inRun {
		return zero, ErrWaitTimeout
	}

	if err := checkSuspend(ctx, id); err != nil {
		return zero, err
	}

	if err := checkEvent(m.Event, m.Key); err != nil {
		return zero, fmt.Errorf("step %q: %w", id, err)
	}

	if m.Key == "" {
		return zero, fmt.Errorf("step %q: a wait needs the event key", id)
	}

	if timeout <= 0 {
		return zero, fmt.Errorf("step %q: timeout must be positive", id)
	}

	stepID, err := nextStepID(ctx, st, id)
	if err != nil {
		return zero, err
	}

	if rec, ok := st.Lookup(stepID); ok && rec.Type == runstate.TypeWait {
		if rec.TimedOut {
			return zero, ErrWaitTimeout
		}

		var v T
		if len(rec.Output) == 0 {
			return v, nil
		}

		if err := json.Unmarshal(rec.Output, &v); err != nil {
			return zero, fmt.Errorf("step %q: decode event data: %w", stepID, err)
		}

		return v, nil
	}

	wait := &runstate.WaitRequest{EventName: m.Event, EventKey: m.Key, Timeout: timeout}
	if !m.Since.IsZero() {
		wait.Since = &m.Since
	}

	st.Suspend(ctx, runstate.Suspension{StepID: stepID, Wait: wait})
	runstate.Unwind()

	return zero, nil
}

// SendEvent sends e and returns its ID. It is a Step: on a replay it returns the stored
// ID and sends nothing. The Run goes on. Outside a Run it returns an error.
func SendEvent(ctx context.Context, id string, e Event) (string, error) {
	st, inRun := runstate.From(ctx)
	if !inRun {
		return "", errors.New("step: SendEvent outside a Run")
	}

	if err := checkSuspend(ctx, id); err != nil {
		return "", err
	}

	if err := checkEvent(e.Name, e.Key); err != nil {
		return "", fmt.Errorf("step %q: %w", id, err)
	}

	var payload []byte
	if e.Data != nil {
		var err error
		if payload, err = json.Marshal(e.Data); err != nil {
			return "", fmt.Errorf("step %q: encode event data: %w", id, err)
		}
	}

	stepID, err := nextStepID(ctx, st, id)
	if err != nil {
		return "", err
	}

	rec, ok := st.Lookup(stepID)
	if !ok || rec.Type != runstate.TypeSend {
		rec, ok = st.Send(ctx, runstate.SendRequest{StepID: stepID, EventName: e.Name, EventKey: e.Key, Payload: payload})
		if !ok || !st.Open() {
			runstate.Unwind()
		}

		st.Store(stepID, rec)
	}

	var eventID string
	if err := json.Unmarshal(rec.Output, &eventID); err != nil {
		return "", fmt.Errorf("step %q: decode event id: %w", stepID, err)
	}

	return eventID, nil
}

func checkSuspend(ctx context.Context, id string) error {
	if runstate.IsInStep(ctx) {
		return errInStep
	}

	return checkID(id)
}

func checkEvent(name, key string) error {
	if name == "" {
		return errors.New("the event name is required")
	}

	if len(name) > maxEventNameBytes || len(key) > maxEventKeyBytes {
		return fmt.Errorf("the event name must be at most %d bytes and its key %d", maxEventNameBytes, maxEventKeyBytes)
	}

	for _, s := range []string{name, key} {
		if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
			return errors.New("the event name and key must be valid UTF-8 with no NUL byte")
		}
	}

	return nil
}
