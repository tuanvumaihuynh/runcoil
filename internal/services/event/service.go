package event

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

var ErrKeyHasNUL = apperr.Invalid(apperr.CodeInvalidRequest, "idempotency key must not contain a NUL byte").
	WithDetail("field", "idempotencyKey")

var ErrDataNotJSON = apperr.Invalid(apperr.CodeInvalidRequest, "data is not JSON").WithDetail("field", "data")

var _ services.EventService = (*Service)(nil)

type Service struct {
	idempotencyWindow time.Duration
	eventStore        store.EventStore
	notifier          store.Notifier
}

func New(idempotencyWindow time.Duration, eventStore store.EventStore, notifier store.Notifier) *Service {
	return &Service{idempotencyWindow: idempotencyWindow, eventStore: eventStore, notifier: notifier}
}

// SendEvent stores an Event and returns its ID. With an idempotency key, a call within the
// idempotency window with a key already used returns the Event that key made, whatever the
// rest of the request.
func (s *Service) SendEvent(ctx context.Context, params services.SendEventParams) (uuid.UUID, error) {
	data := params.Data
	if len(data) == 0 {
		data = nil
	}

	if len(data) > domain.MaxInputBytes {
		return uuid.Nil(), apperr.Invalid(apperr.CodeInputTooLarge,
			fmt.Sprintf("data is %d bytes, over the limit of %d bytes", len(data), domain.MaxInputBytes))
	}

	if data != nil && !json.Valid(data) {
		return uuid.Nil(), ErrDataNotJSON
	}

	if params.IdempotencyKey != nil && strings.ContainsRune(*params.IdempotencyKey, 0) {
		return uuid.Nil(), ErrKeyHasNUL
	}

	event := domain.Event{
		ID:        uuid.NewV7(),
		ProjectID: params.ProjectID,
		Name:      params.Name,
		Key:       params.Key,
		Payload:   data,
	}
	if err := event.Validate(); err != nil {
		return uuid.Nil(), apperr.Invalid(apperr.CodeInvalidRequest, err.Error())
	}

	id, err := s.eventStore.SendEvent(ctx, store.SendEventParams{
		Event:          event,
		IdempotencyKey: params.IdempotencyKey,
		KeyTTL:         s.idempotencyWindow,
	})
	if err != nil {
		return uuid.Nil(), fmt.Errorf("send event: %w", err)
	}

	s.notifier.Notify(ctx, store.TopicEventInbox)

	return id, nil
}
