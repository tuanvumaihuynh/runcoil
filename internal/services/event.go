package services

import (
	"context"
	"uuid"
)

type EventService interface {
	SendEvent(ctx context.Context, params SendEventParams) (uuid.UUID, error)
}

// SendEventParams sends an Event in a project. Key and IdempotencyKey are optional; Data
// is JSON text, or empty for none.
type SendEventParams struct {
	ProjectID      uuid.UUID
	Name           string
	Key            string
	Data           []byte
	IdempotencyKey *string
}
