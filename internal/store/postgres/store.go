package postgres

import (
	"context"
	"log/slog"

	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
)

// Store keeps the tables of every subject on db.
type Store struct {
	logger   *slog.Logger
	db       DB
	queries  gen.Queries
	notifier notifier.Notifier
}

// NewStore creates a Store on db.
func NewStore(logger *slog.Logger, db DB, queries gen.Queries, n notifier.Notifier) *Store {
	return &Store{logger: logger, db: db, queries: queries, notifier: n}
}

// notify only logs a failure: the write is already committed, so it must not fail.
func (s *Store) notify(ctx context.Context, topic notifier.Topic) {
	if err := s.notifier.Notify(ctx, topic); err != nil {
		s.logger.WarnContext(ctx, "notify failed",
			slog.String("topic", string(topic)),
			slog.Any("error", err),
		)
	}
}
