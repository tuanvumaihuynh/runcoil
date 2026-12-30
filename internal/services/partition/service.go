package partition

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// daysAhead is how many days after today have their partitions made in advance, so a server
// that misses passes, or a clock near midnight, never meets a day with none.
const daysAhead = 3

// daysNeeded is how many days after today must have their partitions for the server to
// start: a write lands in today's partition, or in tomorrow's near midnight.
const daysNeeded = 1

// retryInterval is how often Prepare looks again for partitions that another server is
// making.
const retryInterval = 500 * time.Millisecond

var _ services.PartitionService = (*Service)(nil)

// Service keeps the daily partitions.
type Service struct {
	logger         *slog.Logger
	partitionStore store.PartitionStore
}

// New creates the partition service.
func New(logger *slog.Logger, partitionStore store.PartitionStore) *Service {
	return &Service{logger: logger, partitionStore: partitionStore}
}

// Prepare makes the partitions of today and the next days that do not exist yet, so that Runs
// and Events can be written. It fails only when today or tomorrow has no partition: a failure
// on the days after is logged. While another server holds the partition lock, it waits for
// that server to make them, or for the lock.
func (s *Service) Prepare(ctx context.Context) error {
	for waiting := false; ; waiting = true {
		createErr := s.Create(ctx)
		if createErr != nil {
			s.logger.WarnContext(ctx, "create partitions failed", slog.Any("error", createErr))
		}

		missing, err := s.partitionStore.MissingPartitions(ctx, daysNeeded)
		if err != nil {
			return fmt.Errorf("find missing partitions: %w", err)
		}

		if len(missing) == 0 {
			return nil
		}

		if createErr != nil {
			return fmt.Errorf("partitions missing for today or tomorrow: %v: %w", missing, createErr)
		}

		if !waiting {
			s.logger.InfoContext(ctx, "waiting for another server to make partitions", slog.Any("partitions", missing))
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for partitions %v: %w", missing, ctx.Err())
		case <-time.After(retryInterval):
		}
	}
}

// Create makes the partitions of today and the next days that do not exist yet.
func (s *Service) Create(ctx context.Context) error {
	created, err := s.partitionStore.CreatePartitions(ctx, daysAhead)
	if len(created) > 0 {
		s.logger.InfoContext(ctx, "partitions created", slog.Any("partitions", created))
	}

	if err != nil {
		return fmt.Errorf("create partitions: %w", err)
	}

	return nil
}

// DropExpired drops the partitions whose rows are all older than maxAge and finished.
func (s *Service) DropExpired(ctx context.Context, maxAge time.Duration) error {
	res, err := s.partitionStore.DropExpiredPartitions(ctx, maxAge)
	if len(res.Dropped) > 0 {
		s.logger.InfoContext(ctx, "expired partitions dropped", slog.Any("partitions", res.Dropped))
	}

	if len(res.Kept) > 0 {
		s.logger.InfoContext(ctx, "expired partitions kept for unfinished work", slog.Any("partitions", res.Kept))
	}

	return err
}
