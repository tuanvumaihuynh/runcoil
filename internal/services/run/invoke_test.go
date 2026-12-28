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
	"github.com/runcoil/runcoil/internal/store/local"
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

	got, err := New(Config{IdempotencyWindow: time.Hour}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{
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
}

func TestInvokeTaskTakesEmptyValuesAsNone(t *testing.T) {
	runStore := &fakeInvokeStore{}
	zero := time.Duration(0)

	_, err := New(Config{}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{
		App:   "shop",
		Task:  "charge",
		Input: []byte{},
		Delay: &zero,
	})
	require.NoError(t, err)

	assert.Nil(t, runStore.invoked[0].Input)
	assert.Nil(t, runStore.invoked[0].Delay)
}

func TestInvokeTaskWakesTheClaim(t *testing.T) {
	notifier := local.NewNotifier()
	queued := notifier.Subscribe(store.TopicRunQueue)
	<-queued

	s := New(Config{}, &fakeInvokeStore{}, notifier)
	delay := time.Minute
	_, err := s.InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge", Delay: &delay})
	require.NoError(t, err)
	assert.Empty(t, queued, "a delayed Run is not queued yet")

	_, err = s.InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge"})
	require.NoError(t, err)
	assert.Len(t, queued, 1)
}

func TestInvokeTaskRefused(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		key      *string
		storeErr error
		wantCode apperr.Code
	}{
		{name: "a NUL in the idempotency key", key: new("\x00"), wantCode: apperr.CodeInvalidRequest},
		{name: "input that is not JSON", input: `{"orderId":`, wantCode: apperr.CodeInvalidRequest},
		{name: "input over the limit", input: `"` + strings.Repeat("a", domain.MaxInputBytes) + `"`, wantCode: apperr.CodeInputTooLarge},
		{name: "an unknown task", storeErr: domain.ErrTaskNotFound, wantCode: apperr.CodeTaskNotFound},
		{name: "an archived task", storeErr: domain.ErrTaskArchived, wantCode: apperr.CodeTaskArchived},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runStore := &fakeInvokeStore{err: tt.storeErr}

			_, err := New(Config{}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{
				App:            "shop",
				Task:           "charge",
				Input:          []byte(tt.input),
				IdempotencyKey: tt.key,
			})

			var appErr *apperr.Error
			require.True(t, errors.As(err, &appErr), err)
			assert.Equal(t, tt.wantCode, appErr.Code)
		})
	}
}

func TestInvokeTaskPassesAnUnexpectedErrorUp(t *testing.T) {
	storeErr := errors.New("down")

	_, err := New(Config{}, &fakeInvokeStore{err: storeErr}, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge"})

	require.ErrorIs(t, err, storeErr)

	var appErr *apperr.Error
	assert.False(t, errors.As(err, &appErr))
}

func TestInvokeTaskTakesADelayUnderAMicrosecondAsNone(t *testing.T) {
	runStore := &fakeInvokeStore{}
	tiny := 500 * time.Nanosecond
	odd := time.Second + 1500*time.Nanosecond

	_, err := New(Config{}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge", Delay: &tiny})
	require.NoError(t, err)
	_, err = New(Config{}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{App: "shop", Task: "charge", Delay: &odd})
	require.NoError(t, err)

	assert.Nil(t, runStore.invoked[0].Delay)
	require.NotNil(t, runStore.invoked[1].Delay)
	assert.Equal(t, time.Second+time.Microsecond, *runStore.invoked[1].Delay)
}

func TestInvokeTaskByID(t *testing.T) {
	runStore := &fakeInvokeStore{runID: uuid.NewV7()}
	taskID := uuid.NewV7()

	_, err := New(Config{IdempotencyWindow: time.Hour}, runStore, local.NewNotifier()).InvokeTask(context.Background(), services.InvokeTaskParams{
		ProjectID: uuid.NewV7(),
		TaskID:    &taskID,
	})
	require.NoError(t, err)

	require.Len(t, runStore.invoked, 1)
	assert.Equal(t, &taskID, runStore.invoked[0].TaskID)
	assert.Empty(t, runStore.invoked[0].App)
}
