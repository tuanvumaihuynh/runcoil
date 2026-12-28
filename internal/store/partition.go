package store

import (
	"context"
	"time"
)

// PartitionStore keeps one partition per UTC day of runs, steps and events.
type PartitionStore interface {
	// CreatePartitions creates the partitions of today and the next daysAhead days that do
	// not exist yet, and returns their names. It creates none while another server holds
	// the partition lock.
	CreatePartitions(ctx context.Context, daysAhead int) ([]string, error)
	// MissingPartitions names the partitions of today and the next daysAhead days that do
	// not exist yet.
	MissingPartitions(ctx context.Context, daysAhead int) ([]string, error)
	// DropExpiredPartitions drops the partitions whose rows are all older than maxAge. A
	// partition that still holds a Run that has not ended, or an Event not processed yet,
	// stays. It drops none while another server holds the partition lock. A failure on
	// one table does not stop the others: the result holds what was done, the error
	// joins every failure.
	DropExpiredPartitions(ctx context.Context, maxAge time.Duration) (DropExpiredPartitionsResult, error)
}

// DropExpiredPartitionsResult names the partitions dropped, and the expired ones kept for
// a Run that has not ended or an Event not processed yet.
type DropExpiredPartitionsResult struct {
	Dropped []string
	Kept    []string
}
