package dispatcher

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
	"github.com/runcoil/runcoil/internal/store"
)

type fakeWaitStore struct {
	store.RunStore

	err  error
	sent *domain.SendEventStepParams
}

func (f *fakeWaitStore) Sleep(context.Context, domain.SleepParams) (time.Time, error) {
	return time.Now(), f.err
}

func (f *fakeWaitStore) WaitForEvent(context.Context, domain.WaitParams) (domain.WaitOutcome, error) {
	return domain.WaitOutcome{}, f.err
}

func (f *fakeWaitStore) SendEventStep(_ context.Context, params domain.SendEventStepParams) (domain.StepRecord, error) {
	f.sent = &params
	return domain.StepRecord{StepID: params.StepID, Kind: domain.StepKindSend}, f.err
}

func TestSleepAndWaitFreeTheSlot(t *testing.T) {
	workerID := uuid.New()
	lease := domain.Lease{RunID: uuid.New(), Epoch: 1}

	calls := map[string]func(s *Service) error{
		"sleep": func(s *Service) error {
			return s.Sleep(context.Background(), domain.SleepParams{WorkerID: workerID, Lease: lease, StepID: "cool-off"})
		},
		"wait": func(s *Service) error {
			return s.WaitForEvent(context.Background(), domain.WaitParams{
				WorkerID: workerID, Lease: lease, StepID: "settled", EventName: "paid", EventKey: "42", Timeout: time.Hour,
			})
		},
	}

	tests := []struct {
		name     string
		err      error
		wantErr  apperr.Code
		wantFree int
	}{
		{name: "ends the attempt", wantFree: 1},
		{name: "a stale lease", err: domain.ErrStaleLease, wantErr: apperr.CodeStaleLease, wantFree: 1},
		{name: "a cancelled run", err: domain.ErrRunCancelled, wantErr: apperr.CodeRunCancelled, wantFree: 1},
		{name: "a failed store keeps the slot", err: errors.New("timeout"), wantFree: 0},
	}

	for call, do := range calls {
		for _, tt := range tests {
			t.Run(call+": "+tt.name, func(t *testing.T) {
				s := retryService(0, &fakeWaitStore{err: tt.err})
				s.streams[workerID] = heldStream(workerID, lease)

				err := do(s)
				if tt.err == nil {
					require.NoError(t, err)
				}

				if tt.wantErr != "" {
					var appErr *apperr.Error
					require.True(t, errors.As(err, &appErr))
					assert.Equal(t, tt.wantErr, appErr.Code)
				}

				assert.Equal(t, tt.wantFree, s.streams[workerID].free())
			})
		}
	}
}

func TestSendEventStepKeepsTheSlot(t *testing.T) {
	workerID := uuid.New()
	lease := domain.Lease{RunID: uuid.New(), Epoch: 1}
	runStore := &fakeWaitStore{}
	s := retryService(0, runStore)
	s.streams[workerID] = heldStream(workerID, lease)

	record, err := s.SendEventStep(context.Background(), domain.SendEventStepParams{
		WorkerID: workerID,
		Lease:    lease,
		StepID:   "paid",
		Event:    domain.Event{Name: "order.paid", Key: "42"},
	})
	require.NoError(t, err)

	assert.Equal(t, domain.StepKindSend, record.Kind)
	assert.Zero(t, s.streams[workerID].free())
}

func TestSendEventStepRefused(t *testing.T) {
	tests := []struct {
		name  string
		event domain.Event
		want  apperr.Code
	}{
		{name: "a NUL in the key", event: domain.Event{Name: "paid", Key: "4\x002"}, want: apperr.CodeInvalidRequest},
		{
			name:  "a payload over the limit",
			event: domain.Event{Name: "paid", Payload: []byte(strings.Repeat("1", domain.MaxOutputBytes+1))},
			want:  apperr.CodeOutputTooLarge,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runStore := &fakeWaitStore{}
			s := retryService(0, runStore)

			_, err := s.SendEventStep(context.Background(), domain.SendEventStepParams{StepID: "paid", Event: tt.event})

			var appErr *apperr.Error
			require.True(t, errors.As(err, &appErr))
			assert.Equal(t, tt.want, appErr.Code)
			assert.Nil(t, runStore.sent, "nothing is stored")
		})
	}
}
