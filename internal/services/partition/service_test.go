package partition

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/store"
)

type fakePartitionStore struct {
	store.PartitionStore

	creates int
	err     error
	missing []string
	// missingFor is how many calls of MissingPartitions return missing; 0 is all of them.
	missingFor int
	checks     int
}

func (f *fakePartitionStore) CreatePartitions(context.Context, int) ([]string, error) {
	f.creates++

	return nil, f.err
}

func (f *fakePartitionStore) MissingPartitions(context.Context, int) ([]string, error) {
	f.checks++
	if f.missingFor > 0 && f.checks > f.missingFor {
		return nil, nil
	}

	return f.missing, nil
}

func TestPrepareToleratesAFailedCreate(t *testing.T) {
	partitions := &fakePartitionStore{err: errors.New("lock timeout")}
	s := New(slog.New(slog.DiscardHandler), partitions)

	require.NoError(t, s.Prepare(context.Background()), "today and tomorrow have their partitions")
}

func TestPrepareFailsWithoutTodayOrTomorrow(t *testing.T) {
	partitions := &fakePartitionStore{err: errors.New("lock timeout"), missing: []string{"runs_p20261210"}}
	s := New(slog.New(slog.DiscardHandler), partitions)

	require.ErrorContains(t, s.Prepare(context.Background()), "runs_p20261210")
}

func TestPrepareWaitsForAnotherServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		partitions := &fakePartitionStore{missing: []string{"runs_p20261210"}, missingFor: 3}
		s := New(slog.New(slog.DiscardHandler), partitions)

		require.NoError(t, s.Prepare(t.Context()))

		assert.Equal(t, 4, partitions.creates, "each try also asks for the lock again")
	})
}

func TestPrepareStopsWaitingWithTheContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		partitions := &fakePartitionStore{missing: []string{"runs_p20261210"}}
		s := New(slog.New(slog.DiscardHandler), partitions)

		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		require.ErrorIs(t, s.Prepare(ctx), context.DeadlineExceeded)
	})
}
