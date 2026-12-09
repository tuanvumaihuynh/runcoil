package store

import (
	"context"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/domain"
)

// SessionStore keeps the dashboard sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, tokenHash []byte, userID uuid.UUID, passwordHash string, maxLifetime time.Duration) error
	GetSessionUserAndTouch(ctx context.Context, tokenHash []byte, maxInactive time.Duration) (domain.User, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	// DeleteEndedSessions deletes at most batchSize sessions past their lifetime or idle
	// longer than maxInactive, and returns how many.
	DeleteEndedSessions(ctx context.Context, maxInactive time.Duration, batchSize int) (int, error)
}
