package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
	"github.com/runcoil/runcoil/internal/store"
)

// fakeRunStore counts the calls of each job. A job with full set returns a full batch
// every time, as a backlog that never ends would.
type fakeRunStore struct {
	store.RunStore

	mu          sync.Mutex
	promotes    int
	expires     int
	fires       int
	fullPromote bool
	promoteErr  error
	timeouts    int
	finalizes   int
	grace       time.Duration
	processes   int
	// eventBatches are the sizes ProcessEvents returns, one per call, then 0.
	eventBatches []int
	processErr   error
	waitExpires  int
	// keyBatches are the sizes DeleteExpiredIdempotencyKeys returns, one per call, then 0.
	keyBatches []int
	keyDeletes int
	// archivedBatches are the sizes FailArchivedRuns returns, one per call, then 0.
	archivedBatches []int
	archivedFails   int
}

func (f *fakeRunStore) FailArchivedRuns(context.Context, time.Duration, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.archivedFails++
	if len(f.archivedBatches) == 0 {
		return 0, nil
	}

	n := f.archivedBatches[0]
	f.archivedBatches = f.archivedBatches[1:]

	return n, nil
}

func (f *fakeRunStore) archivedFailCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.archivedFails
}

func (f *fakeRunStore) DeleteExpiredIdempotencyKeys(context.Context, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.keyDeletes++
	if len(f.keyBatches) == 0 {
		return 0, nil
	}

	n := f.keyBatches[0]
	f.keyBatches = f.keyBatches[1:]

	return n, nil
}

func (f *fakeRunStore) keyDeleteCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.keyDeletes
}

func (f *fakeRunStore) ProcessEvents(context.Context, int) (domain.ProcessedEvents, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.processes++
	if f.processErr != nil {
		return domain.ProcessedEvents{}, f.processErr
	}

	if len(f.eventBatches) == 0 {
		return domain.ProcessedEvents{}, nil
	}

	n := f.eventBatches[0]
	f.eventBatches = f.eventBatches[1:]

	return domain.ProcessedEvents{Events: n}, nil
}

func (f *fakeRunStore) ExpireWaits(context.Context, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.waitExpires++

	return 0, nil
}

func (f *fakeRunStore) RequestTimeoutCancels(context.Context, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.timeouts++

	return 0, nil
}

func (f *fakeRunStore) FinalizeUnackedCancels(_ context.Context, grace time.Duration, _ int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.finalizes++
	f.grace = grace

	return 0, nil
}

func (f *fakeRunStore) PromoteDueDelayed(_ context.Context, limit int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.promotes++
	if f.promoteErr != nil {
		return 0, f.promoteErr
	}

	if f.fullPromote {
		return limit, nil
	}

	return 0, nil
}

func (f *fakeRunStore) ExpireStartDeadlines(context.Context, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.expires++

	return 0, nil
}

func (f *fakeRunStore) FireDueSchedules(context.Context, int) (domain.ScheduleTicks, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fires++

	return domain.ScheduleTicks{Fired: 1}, nil
}

func (f *fakeRunStore) calls() (promotes, expires int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.promotes, f.expires
}

// fakePartitionStore counts the retention passes, and blocks DropExpiredPartitions while
// block is open, as a concurrent detach that waits for a transaction does.
type fakePartitionStore struct {
	mu      sync.Mutex
	creates int
	drops   int
	maxAge  time.Duration
	block   chan struct{}
	err     error
	missing []string
	// missingFor is how many calls of MissingPartitions return missing; 0 is all of them.
	missingFor int
	checks     int
}

func (f *fakePartitionStore) CreatePartitions(_ context.Context, daysAhead int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.creates++
	if f.err != nil {
		return nil, f.err
	}

	return []string{"runs_p20261210"}, nil
}

func (f *fakePartitionStore) MissingPartitions(_ context.Context, daysAhead int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.checks++
	if f.missingFor > 0 && f.checks > f.missingFor {
		return nil, nil
	}

	return f.missing, nil
}

func (f *fakePartitionStore) DropExpiredPartitions(ctx context.Context, maxAge time.Duration) (store.DropExpiredPartitionsResult, error) {
	f.mu.Lock()
	f.drops++
	f.maxAge = maxAge
	block := f.block
	f.mu.Unlock()

	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return store.DropExpiredPartitionsResult{}, ctx.Err()
		}
	}

	return store.DropExpiredPartitionsResult{Dropped: []string{"runs_p20261101"}, Kept: []string{"steps_p20261102"}}, nil
}

func (f *fakePartitionStore) calls() (creates, drops int, maxAge time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.creates, f.drops, f.maxAge
}

// fakeSessionStore keeps the idle time each cleanup of sessions was asked for.
type fakeSessionStore struct {
	store.SessionStore

	mu          sync.Mutex
	maxInactive time.Duration
}

func (f *fakeSessionStore) DeleteEndedSessions(_ context.Context, maxInactive time.Duration, _ int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.maxInactive = maxInactive

	return 0, nil
}

func (f *fakeSessionStore) idle() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.maxInactive
}

// fakeWorkerStore keeps what each sweep of the reaper asked for.
type fakeWorkerStore struct {
	store.WorkerStore

	mu     sync.Mutex
	sweeps int
	ttl    time.Duration
	lost   int
	maxAge time.Duration
}

func (f *fakeWorkerStore) DeleteEndedWorkers(_ context.Context, maxAge time.Duration, _ int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.maxAge = maxAge

	return 0, nil
}

func (f *fakeWorkerStore) endedMaxAge() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.maxAge
}

func (f *fakeWorkerStore) EndDeadWorkers(_ context.Context, ttl time.Duration, maxLost, _ int) (domain.DeadWorkers, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sweeps++
	f.ttl, f.lost = ttl, maxLost

	return domain.DeadWorkers{Ended: 1, Requeued: 2}, nil
}

func (f *fakeWorkerStore) calls() (sweeps int, ttl time.Duration, maxLost int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.sweeps, f.ttl, f.lost
}

// fakeTaskStore keeps what each look for stale Tasks asked for.
type fakeTaskStore struct {
	store.TaskStore

	mu       sync.Mutex
	archives []store.ArchiveStaleTasksParams
}

func (f *fakeTaskStore) ArchiveStaleTasks(_ context.Context, params store.ArchiveStaleTasksParams) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.archives = append(f.archives, params)

	return 1, nil
}

func (f *fakeTaskStore) archiveCalls() []store.ArchiveStaleTasksParams {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.archives)
}

func testConfig() Config {
	return Config{
		RequeueDelayedRunsInterval: 10 * time.Millisecond,
		StartDeadlineCheckInterval: 10 * time.Millisecond,
		DeadWorkerCheckInterval:    10 * time.Millisecond,
		ScheduleCheckInterval:      10 * time.Millisecond,
		TimeoutCheckInterval:       10 * time.Millisecond,
		EventProcessInterval:       10 * time.Millisecond,
		CancelGrace:                time.Minute,
		MaxLostAttempts:            5,
		RetentionMaxAge:            30 * 24 * time.Hour,
		RetentionInterval:          10 * time.Millisecond,
		WorkerTTL:                  20 * time.Millisecond,
		SessionMaxInactive:         time.Hour,
	}
}

func newService(runStore store.RunStore) *Service {
	return New(testConfig(), slog.New(slog.DiscardHandler), runStore, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier())
}

// start runs s until the test ends, and returns the channel Run's error arrives on.
func start(t *testing.T, s *Service) <-chan error {
	t.Helper()

	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background()) }()
	t.Cleanup(s.Stop)

	return done
}

func TestRunCallsEachJobOncePerTick(t *testing.T) {
	store := &fakeRunStore{fullPromote: true}
	s := newService(store)
	start(t, s)

	time.Sleep(105 * time.Millisecond)
	promotes, expires := store.calls()

	assert.LessOrEqual(t, promotes, 11, "a full batch waits for the next tick")
	assert.GreaterOrEqual(t, promotes, 5)
	assert.GreaterOrEqual(t, expires, 5, "a backlog of delayed Runs does not hold up the start deadline check")
}

func TestStopEndsRunDuringABacklog(t *testing.T) {
	store := &fakeRunStore{fullPromote: true}
	s := newService(store)
	done := start(t, s)

	require.Eventually(t, func() bool { p, _ := store.calls(); return p >= 2 }, time.Second, 5*time.Millisecond)

	s.Stop()
	s.Stop()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.FailNow(t, "Run did not return after Stop")
	}
}

func TestAFailedJobIsTriedAgainAtTheNextTick(t *testing.T) {
	store := &fakeRunStore{promoteErr: errors.New("db down")}
	s := newService(store)
	start(t, s)

	require.Eventually(t, func() bool { p, e := store.calls(); return p >= 3 && e >= 3 }, time.Second, 5*time.Millisecond,
		"a failed requeue is tried at each tick, and the start deadline check still runs")
}

func TestTheReaperEndsDeadWorkersWithTheWorkerTTL(t *testing.T) {
	workers := &fakeWorkerStore{}
	s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, workers, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier())
	start(t, s)

	require.Eventually(t, func() bool { n, _, _ := workers.calls(); return n >= 2 }, time.Second, 5*time.Millisecond)

	_, ttl, maxLost := workers.calls()
	assert.Equal(t, 20*time.Millisecond, ttl)
	assert.Equal(t, 5, maxLost)
}

func TestTheReaperWaitsOneTTLAfterTheStart(t *testing.T) {
	cfg := testConfig()
	cfg.WorkerTTL = time.Hour
	workers := &fakeWorkerStore{}
	s := New(cfg, slog.New(slog.DiscardHandler), &fakeRunStore{}, workers, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier())
	start(t, s)

	time.Sleep(60 * time.Millisecond)

	sweeps, _, _ := workers.calls()
	assert.Zero(t, sweeps, "the heartbeats of the workers are stale right after a restart")
}

func TestSchedulesFireAtEachTick(t *testing.T) {
	store := &fakeRunStore{fullPromote: true}
	s := newService(store)
	start(t, s)

	require.Eventually(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()

		return store.fires >= 3
	}, time.Second, 5*time.Millisecond, "a backlog of delayed Runs does not hold up the schedules")
}

func TestReady(t *testing.T) {
	s := newService(&fakeRunStore{})
	require.Error(t, s.Ready(context.Background()), "not running before Run")

	done := start(t, s)
	require.Eventually(t, func() bool { return s.Ready(context.Background()) == nil }, time.Second, 5*time.Millisecond)

	s.Stop()
	require.NoError(t, <-done)
	assert.Error(t, s.Ready(context.Background()), "not running after Stop")
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		want   string
	}{
		{name: "valid", modify: func(*Config) {}},
		{name: "no lost attempts allowed", modify: func(c *Config) { c.MaxLostAttempts = 0 }},
		{name: "requeue", modify: func(c *Config) { c.RequeueDelayedRunsInterval = 0 }, want: "requeue delayed runs interval must be greater than 0"},
		{name: "start deadline", modify: func(c *Config) { c.StartDeadlineCheckInterval = 0 }, want: "start deadline check interval must be greater than 0"},
		{name: "dead worker", modify: func(c *Config) { c.DeadWorkerCheckInterval = 0 }, want: "dead worker check interval must be greater than 0"},
		{name: "schedule", modify: func(c *Config) { c.ScheduleCheckInterval = 0 }, want: "schedule check interval must be greater than 0"},
		{name: "events", modify: func(c *Config) { c.EventProcessInterval = 0 }, want: "event process interval must be greater than 0"},
		{name: "lost attempts negative", modify: func(c *Config) { c.MaxLostAttempts = -1 }, want: "max lost attempts must be between 0 and 100"},
		{name: "lost attempts too many", modify: func(c *Config) { c.MaxLostAttempts = 101 }, want: "max lost attempts must be between 0 and 100"},
		{name: "retention under a day", modify: func(c *Config) { c.RetentionMaxAge = 23 * time.Hour }, want: "retention max age must be between 24h0m0s and 2880h0m0s"},
		{name: "retention interval", modify: func(c *Config) { c.RetentionInterval = 0 }, want: "retention interval must be greater than 0 and at most 24h0m0s"},
		{name: "retention over 120 days", modify: func(c *Config) { c.RetentionMaxAge = 2881 * time.Hour }, want: "retention max age must be between 24h0m0s and 2880h0m0s"},
		{name: "retention interval over a day", modify: func(c *Config) { c.RetentionInterval = 25 * time.Hour }, want: "retention interval must be greater than 0 and at most 24h0m0s"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig()
			tt.modify(&cfg)

			if tt.want == "" {
				assert.NoError(t, cfg.Validate())
				return
			}

			assert.EqualError(t, cfg.Validate(), tt.want)
		})
	}
}

func TestRunCancelsTimedOutAttempts(t *testing.T) {
	runStore := &fakeRunStore{}
	start(t, newService(runStore))

	require.Eventually(t, func() bool {
		runStore.mu.Lock()
		defer runStore.mu.Unlock()

		return runStore.timeouts > 0 && runStore.finalizes > 0
	}, time.Second, 5*time.Millisecond)

	runStore.mu.Lock()
	defer runStore.mu.Unlock()

	assert.Equal(t, time.Minute, runStore.grace)
}

func TestASentEventIsProcessedBeforeTheNextTick(t *testing.T) {
	cfg := testConfig()
	cfg.EventProcessInterval = time.Hour
	runStore := &fakeRunStore{}
	n := inprocess.NewNotifier()
	start(t, New(cfg, slog.New(slog.DiscardHandler), runStore, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, n))

	processes := func() int {
		runStore.mu.Lock()
		defer runStore.mu.Unlock()

		return runStore.processes
	}
	require.Eventually(t, func() bool { return processes() == 1 }, time.Second, time.Millisecond, "at the start")

	require.NoError(t, n.Notify(t.Context(), notifier.TopicEventInbox))
	require.Eventually(t, func() bool { return processes() == 2 }, time.Second, time.Millisecond, "after a wake-up")
}

func TestAFullBatchOfEventsIsFollowedAtOnce(t *testing.T) {
	cfg := testConfig()
	cfg.EventProcessInterval = time.Hour
	runStore := &fakeRunStore{eventBatches: []int{batchSize, batchSize, 1}}
	start(t, New(cfg, slog.New(slog.DiscardHandler), runStore, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier()))

	require.Eventually(t, func() bool {
		runStore.mu.Lock()
		defer runStore.mu.Unlock()

		return runStore.processes == 3
	}, time.Second, time.Millisecond)
}

type connectedNotifier struct{ *inprocess.Notifier }

func (connectedNotifier) Connected(context.Context) (bool, error) { return true, nil }

func TestIdleSlowsTheEventsButNotTheWaits(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "idle", want: 13},
		{name: "failing", err: errors.New("down"), want: 101},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := testConfig()
				cfg.EventProcessInterval = 100 * time.Millisecond
				runStore := &fakeRunStore{processErr: tt.err}
				s := New(cfg, slog.New(slog.DiscardHandler), runStore, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, connectedNotifier{inprocess.NewNotifier()})
				done := make(chan error, 1)
				go func() { done <- s.Run(t.Context()) }()

				time.Sleep(10*time.Second + time.Millisecond)
				s.Stop()
				require.NoError(t, <-done)

				assert.Equal(t, tt.want, runStore.processes)
				assert.Equal(t, 100, runStore.waitExpires)
			})
		})
	}
}

func TestRunProcessesEventsAndExpiresWaits(t *testing.T) {
	runStore := &fakeRunStore{fullPromote: true}
	start(t, newService(runStore))

	require.Eventually(t, func() bool {
		runStore.mu.Lock()
		defer runStore.mu.Unlock()

		return runStore.processes >= 3 && runStore.waitExpires >= 3
	}, time.Second, 5*time.Millisecond, "a backlog of delayed Runs does not hold up the Events")
}

func TestRetentionRunsAtStartAndEachInterval(t *testing.T) {
	partitions := &fakePartitionStore{}
	s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())
	start(t, s)

	require.Eventually(t, func() bool { _, d, _ := partitions.calls(); return d >= 3 }, time.Second, 5*time.Millisecond)

	creates, drops, maxAge := partitions.calls()
	assert.GreaterOrEqual(t, creates, drops, "each pass makes the next days before it drops")
	assert.Equal(t, 30*24*time.Hour, maxAge)
}

func TestAFailedCreateStillDropsInThatPass(t *testing.T) {
	partitions := &fakePartitionStore{err: errors.New("lock timeout")}
	s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())
	start(t, s)

	require.Eventually(t, func() bool { _, d, _ := partitions.calls(); return d >= 3 }, time.Second, 5*time.Millisecond,
		"a failed create does not stop the drop of expired days")
}

func TestASlowDropHoldsUpNoOtherJob(t *testing.T) {
	runs := &fakeRunStore{fullPromote: true}
	partitions := &fakePartitionStore{block: make(chan struct{})}
	s := New(testConfig(), slog.New(slog.DiscardHandler), runs, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())
	done := start(t, s)

	require.Eventually(t, func() bool { p, _ := runs.calls(); return p >= 5 }, time.Second, 5*time.Millisecond,
		"the queue jobs go on while a drop waits")

	s.Stop()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		require.FailNow(t, "Run did not return while a drop waited")
	}
}

func TestPreparePartitionsAtBootToleratesAFailedCreate(t *testing.T) {
	partitions := &fakePartitionStore{err: errors.New("lock timeout")}
	s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())

	require.NoError(t, s.PreparePartitions(context.Background()), "today and tomorrow have their partitions")
}

func TestPreparePartitionsAtBootFailsWithoutTodayOrTomorrow(t *testing.T) {
	partitions := &fakePartitionStore{err: errors.New("lock timeout"), missing: []string{"runs_p20261210"}}
	s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())

	require.ErrorContains(t, s.PreparePartitions(context.Background()), "runs_p20261210")
}

func TestPreparePartitionsAtBootWaitsForAnotherServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		partitions := &fakePartitionStore{missing: []string{"runs_p20261210"}, missingFor: 3}
		s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())

		require.NoError(t, s.PreparePartitions(t.Context()))

		creates, _, _ := partitions.calls()
		assert.Equal(t, 4, creates, "each try also asks for the lock again")
	})
}

func TestPreparePartitionsAtBootStopsWaitingWithTheContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		partitions := &fakePartitionStore{missing: []string{"runs_p20261210"}}
		s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, &fakeTaskStore{}, &fakeSessionStore{}, partitions, inprocess.NewNotifier())

		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		require.ErrorIs(t, s.PreparePartitions(ctx), context.DeadlineExceeded)
	})
}

func TestRetentionDeletesExpiredRowsUntilABatchIsShort(t *testing.T) {
	cfg := testConfig()
	cfg.RetentionInterval = time.Hour
	runs := &fakeRunStore{keyBatches: []int{batchSize, batchSize, 3}}
	workers := &fakeWorkerStore{}
	sessions := &fakeSessionStore{}
	s := New(cfg, slog.New(slog.DiscardHandler), runs, workers, &fakeTaskStore{}, sessions, &fakePartitionStore{}, inprocess.NewNotifier())
	start(t, s)

	require.Eventually(t, func() bool { return workers.endedMaxAge() > 0 }, time.Second, 5*time.Millisecond)

	assert.Equal(t, 3, runs.keyDeleteCalls(), "two full batches, then a short one ends the job")
	assert.Equal(t, time.Hour, sessions.idle())
	assert.Equal(t, 30*24*time.Hour, workers.endedMaxAge())
}

func TestRetentionFailsRunsOfArchivedTasksUntilABatchIsShort(t *testing.T) {
	cfg := testConfig()
	cfg.RetentionInterval = time.Hour
	runs := &fakeRunStore{archivedBatches: []int{batchSize, 3}}
	workers := &fakeWorkerStore{}
	s := New(cfg, slog.New(slog.DiscardHandler), runs, workers, &fakeTaskStore{}, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier())
	start(t, s)

	require.Eventually(t, func() bool { return workers.endedMaxAge() > 0 }, time.Second, 5*time.Millisecond)

	assert.Equal(t, 2, runs.archivedFailCalls())
}

func TestStaleTasksAreArchivedEachMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tasks := &fakeTaskStore{}
		s := New(testConfig(), slog.New(slog.DiscardHandler), &fakeRunStore{}, &fakeWorkerStore{}, tasks, &fakeSessionStore{}, &fakePartitionStore{}, inprocess.NewNotifier())
		done := start(t, s)

		time.Sleep(2*time.Minute + time.Second)
		s.Stop()
		require.NoError(t, <-done)

		want := store.ArchiveStaleTasksParams{Grace: time.Hour, MaxAge: 30 * 24 * time.Hour, BatchSize: batchSize}
		assert.Equal(t, []store.ArchiveStaleTasksParams{want, want}, tasks.archiveCalls())
	})
}
