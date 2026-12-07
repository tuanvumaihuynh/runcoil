package run

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

type fakeInvokeStore struct {
	store.RunStore

	runID uuid.UUID
	err   error

	invoked []store.InvokeTaskParams
}

func (f *fakeInvokeStore) InvokeTask(_ context.Context, params store.InvokeTaskParams) (uuid.UUID, error) {
	f.invoked = append(f.invoked, params)
	return f.runID, f.err
}

func TestInvokeTask(t *testing.T) {
	projectID := uuid.NewV7()
	runID := uuid.NewV7()
	runStore := &fakeInvokeStore{runID: runID}
	key := "order-42"
	delay := time.Minute

	got, err := New(Config{IdempotencyWindow: time.Hour}, runStore).InvokeTask(context.Background(), services.InvokeTaskParams{
		ProjectID:      projectID,
		App:            "shop",
		Task:           "charge",
		Input:          []byte(`{"orderId": 42}`),
		IdempotencyKey: &key,
		Delay:          &delay,
	})
	require.NoError(t, err)
	assert.Equal(t, runID, got)

	require.Len(t, runStore.invoked, 1)
	params := runStore.invoked[0]
	assert.NotEqual(t, uuid.Nil(), params.ID)
	assert.Equal(t, projectID, params.ProjectID)
	assert.Equal(t, "shop", params.App)
	assert.Equal(t, "charge", params.Task)
	assert.Equal(t, []byte(`{"orderId": 42}`), params.Input)
	assert.Equal(t, &delay, params.Delay)
	assert.Equal(t, &key, params.IdempotencyKey)
	assert.Equal(t, time.Hour, params.KeyTTL)
	assert.Len(t, params.Fingerprint, 32)
}

func TestInvokeTaskTakesEmptyValuesAsNone(t *testing.T) {
	runStore := &fakeInvokeStore{}
	zero := time.Duration(0)

	_, err := New(Config{}, runStore).InvokeTask(context.Background(), services.InvokeTaskParams{
		App:   "shop",
		Task:  "charge",
		Input: []byte{},
		Delay: &zero,
	})
	require.NoError(t, err)

	assert.Nil(t, runStore.invoked[0].Input)
	assert.Nil(t, runStore.invoked[0].Delay)
	assert.Equal(t, fingerprint("shop", "charge", nil, nil), runStore.invoked[0].Fingerprint)
}

func TestInvokeTaskRefused(t *testing.T) {
	heldBy := uuid.NewV7()

	tests := []struct {
		name     string
		input    string
		storeErr error
		storeRun uuid.UUID
		wantCode apperr.Code
		wantRun  string
	}{
		{name: "input that is not JSON", input: `{"orderId":`, wantCode: apperr.CodeInvalidRequest},
		{name: "input over the limit", input: `"` + strings.Repeat("a", domain.MaxInputBytes) + `"`, wantCode: apperr.CodeInputTooLarge},
		{name: "an unknown task", storeErr: domain.ErrTaskNotFound, wantCode: apperr.CodeTaskNotFound},
		{
			name:     "a key sent with another request",
			storeErr: domain.ErrIdempotencyConflict,
			storeRun: heldBy,
			wantCode: apperr.CodeIdempotencyConflict,
			wantRun:  heldBy.String(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runStore := &fakeInvokeStore{runID: tt.storeRun, err: tt.storeErr}

			_, err := New(Config{}, runStore).InvokeTask(context.Background(), services.InvokeTaskParams{
				App:   "shop",
				Task:  "charge",
				Input: []byte(tt.input),
			})

			var appErr *apperr.Error
			require.True(t, errors.As(err, &appErr), err)
			assert.Equal(t, tt.wantCode, appErr.Code)
			assert.Equal(t, tt.wantRun, appErr.Details["run_id"])
		})
	}
}

func TestInvokeTaskPassesAnUnexpectedErrorUp(t *testing.T) {
	storeErr := errors.New("down")

	_, err := New(Config{}, &fakeInvokeStore{err: storeErr}).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge"})

	require.ErrorIs(t, err, storeErr)

	var appErr *apperr.Error
	assert.False(t, errors.As(err, &appErr))
}

func TestFingerprint(t *testing.T) {
	minute := time.Minute
	base := fingerprint("shop", "charge", []byte(`{"a":1}`), nil)

	assert.Equal(t, base, fingerprint("shop", "charge", []byte(`{"a":1}`), nil), "the same request")

	for name, other := range map[string][]byte{
		"another app":      fingerprint("shop2", "charge", []byte(`{"a":1}`), nil),
		"another task":     fingerprint("shop", "refund", []byte(`{"a":1}`), nil),
		"another input":    fingerprint("shop", "charge", []byte(`{"a":2}`), nil),
		"no input":         fingerprint("shop", "charge", nil, nil),
		"a delay":          fingerprint("shop", "charge", []byte(`{"a":1}`), &minute),
		"parts that shift": fingerprint("shopc", "harge", []byte(`{"a":1}`), nil),
	} {
		assert.NotEqual(t, base, other, name)
	}
}

func TestInvokeTaskTakesADelayUnderAMicrosecondAsNone(t *testing.T) {
	runStore := &fakeInvokeStore{}
	tiny := 500 * time.Nanosecond
	odd := time.Second + 1500*time.Nanosecond

	_, err := New(Config{}, runStore).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge", Delay: &tiny})
	require.NoError(t, err)
	_, err = New(Config{}, runStore).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge", Delay: &odd})
	require.NoError(t, err)

	assert.Nil(t, runStore.invoked[0].Delay)
	require.NotNil(t, runStore.invoked[1].Delay)
	assert.Equal(t, time.Second+time.Microsecond, *runStore.invoked[1].Delay)
}
