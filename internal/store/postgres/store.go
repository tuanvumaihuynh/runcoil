package postgres

import (
	"context"
	"log/slog"

	"github.com/runcoil/runcoil/internal/pubsub"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

// Store keeps the tables of every subject on db.
type Store struct {
	logger  *slog.Logger
	db      DB
	queries gen.Queries
	pubsub  pubsub.PubSub
}

// NewStore creates a Store on db.
func NewStore(logger *slog.Logger, db DB, queries gen.Queries, ps pubsub.PubSub) *Store {
	return &Store{logger: logger, db: db, queries: queries, pubsub: ps}
}

// publish only logs a failure: the write is already committed, so it must not fail.
func (s *Store) publish(ctx context.Context, topic pubsub.Topic) {
	if err := s.pubsub.Publish(ctx, topic); err != nil {
		s.logger.WarnContext(ctx, "publish failed",
			slog.String("topic", string(topic)),
			slog.Any("error", err),
		)
	}
}
