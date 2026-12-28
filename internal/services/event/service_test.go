package event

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

type fakeEventStore struct {
	sent []store.SendEventParams
}

func (f *fakeEventStore) SendEvent(_ context.Context, params store.SendEventParams) (uuid.UUID, error) {
	f.sent = append(f.sent, params)
	return params.Event.ID, nil
}

func TestSendEvent(t *testing.T) {
	eventStore := &fakeEventStore{}
	projectID := uuid.NewV7()
	key := "bank/BR-7"

	id, err := New(time.Hour, eventStore, local.NewNotifier()).SendEvent(context.Background(), services.SendEventParams{
		ProjectID:      projectID,
		Name:           "payment.settled",
		Key:            "42",
		Data:           []byte(`{"bankRef": 12345678901234567890}`),
		IdempotencyKey: &key,
	})
	require.NoError(t, err)

	require.Len(t, eventStore.sent, 1)
	sent := eventStore.sent[0]
	assert.Equal(t, id, sent.Event.ID)
	assert.Equal(t, domain.Event{
		ID:        id,
		ProjectID: projectID,
		Name:      "payment.settled",
		Key:       "42",
		Payload:   []byte(`{"bankRef": 12345678901234567890}`),
	}, sent.Event)
	assert.Equal(t, &key, sent.IdempotencyKey)
	assert.Equal(t, time.Hour, sent.KeyTTL)
}

func TestSendEventTakesEmptyDataAsNone(t *testing.T) {
	eventStore := &fakeEventStore{}

	_, err := New(time.Hour, eventStore, local.NewNotifier()).SendEvent(context.Background(), services.SendEventParams{Name: "paid", Data: []byte{}})
	require.NoError(t, err)

	assert.Nil(t, eventStore.sent[0].Event.Payload)
}

func TestSendEventRefused(t *testing.T) {
	tests := []struct {
		name   string
		params services.SendEventParams
		want   apperr.Code
	}{
		{name: "data that is not JSON", params: services.SendEventParams{Name: "paid", Data: []byte(`{`)}, want: apperr.CodeInvalidRequest},
		{
			name:   "data over the limit",
			params: services.SendEventParams{Name: "paid", Data: []byte(strings.Repeat("1", domain.MaxInputBytes+1))},
			want:   apperr.CodeInputTooLarge,
		},
		{name: "a NUL in the name", params: services.SendEventParams{Name: "pa\x00id"}, want: apperr.CodeInvalidRequest},
		{name: "a NUL in the idempotency key", params: services.SendEventParams{Name: "paid", IdempotencyKey: new("\x00")}, want: apperr.CodeInvalidRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eventStore := &fakeEventStore{}

			_, err := New(time.Hour, eventStore, local.NewNotifier()).SendEvent(context.Background(), tt.params)

			var appErr *apperr.Error
			require.True(t, errors.As(err, &appErr))
			assert.Equal(t, tt.want, appErr.Code)
			assert.Empty(t, eventStore.sent)
		})
	}
}
