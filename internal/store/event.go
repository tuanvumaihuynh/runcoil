package store

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
)

type EventStore interface {
	SendEvent(ctx context.Context, params SendEventParams) (uuid.UUID, error)
}

// SendEventParams stores Event. With an IdempotencyKey, the key is held for KeyTTL, and a
// later call with the same key returns the Event the key made.
type SendEventParams struct {
	Event          domain.Event
	IdempotencyKey *string
	KeyTTL         time.Duration
}
