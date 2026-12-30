package services

import (
	"context"
	"time"
)

// PartitionService keeps the daily partitions.
type PartitionService interface {
	// Prepare makes the partitions of today and the next days that do not exist yet, so that
	// Runs and Events can be written. It fails only when today or tomorrow has no partition.
	// While another server makes them, it waits.
	Prepare(ctx context.Context) error

	// Create makes the partitions of today and the next days that do not exist yet.
	Create(ctx context.Context) error

	// DropExpired drops the partitions whose rows are all older than maxAge and finished.
	DropExpired(ctx context.Context, maxAge time.Duration) error
}
