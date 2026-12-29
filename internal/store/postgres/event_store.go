package postgres

import (
	"context"
	"fmt"
	"uuid"

	"github.com/runcoil/runcoil/internal/pubsub"
	"github.com/runcoil/runcoil/internal/store"
)

var _ store.EventStore = (*Store)(nil)

const idempotencyScopeEvent = "event"

// SendEvent stores an Event in one transaction with the claim of its idempotency key. A
// key another call already holds returns that call's Event.
func (s *Store) SendEvent(ctx context.Context, params store.SendEventParams) (uuid.UUID, error) {
	eventID := params.Event.ID
	created := false
	err := s.db.WithTx(ctx, func(tx DB) error {
		if params.IdempotencyKey != nil {
			heldBy, claimed, err := s.claimIdempotencyKey(ctx, tx, idempotencyClaim{
				ProjectID: params.Event.ProjectID,
				Scope:     idempotencyScopeEvent,
				Key:       *params.IdempotencyKey,
				TargetID:  params.Event.ID,
				TTL:       params.KeyTTL,
			})
			if err != nil {
				return err
			}

			if !claimed {
				eventID = heldBy
				return nil
			}
		}

		created = true

		return s.createEvent(ctx, tx, params.Event)
	})
	if err != nil {
		return uuid.Nil(), fmt.Errorf("send event in transaction: %w", err)
	}

	if created {
		s.pubsub.Publish(ctx, pubsub.TopicEventInbox)
	}

	return eventID, nil
}
