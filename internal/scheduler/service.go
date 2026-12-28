package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/store"
)

// batchSize is how many Runs one tick of a job handles. More is left for the next tick.
const batchSize = 500

// workerBatchSize is how many dead worker sessions one tick of the reaper ends. Each may
// hold up to domain.MaxSlots attempts.
const workerBatchSize = 50

// maxLostAttemptsCap bounds run.max-lost-attempts.
const maxLostAttemptsCap = 100

// partitionDaysAhead is how many days after today have their partitions made in advance,
// so a server that misses passes, or a clock near midnight, never meets a day with none.
const partitionDaysAhead = 3

// partitionDaysNeeded is how many days after today must have their partitions for the
// server to start: a write lands in today's partition, or in tomorrow's near midnight.
const partitionDaysNeeded = 1

// minRetentionMaxAge keeps at least one whole day of partitions.
const minRetentionMaxAge = 24 * time.Hour

// maxRetentionMaxAge bounds the number of partitions. A claim locks every partition of
// runs, so with too many of them PostgreSQL runs out of room for locks and claims fail.
const maxRetentionMaxAge = 120 * 24 * time.Hour

// maxRetentionInterval keeps a pass at least once a day, well within the days whose
// partitions a pass makes ahead: a server that went longer would meet a day with none.
const maxRetentionInterval = 24 * time.Hour

// staleTaskGrace is how long no worker may declare a Task, while its App has live workers,
// before the Task is archived. It outlasts a restart and a rolling deploy.
const staleTaskGrace = time.Hour

const staleTaskCheckInterval = time.Minute

// partitionRetryInterval is how often PreparePartitions looks again for partitions that
// another server is making.
const partitionRetryInterval = 500 * time.Millisecond

// Config is how often each job of the scheduler runs, and what the reaper allows.
type Config struct {
	RequeueDelayedRunsInterval time.Duration
	StartDeadlineCheckInterval time.Duration
	DeadWorkerCheckInterval    time.Duration
	ScheduleCheckInterval      time.Duration
	TimeoutCheckInterval       time.Duration
	EventProcessInterval       time.Duration
	// CancelGrace is how long a worker has to answer a cancel before the Run ends without
	// its answer.
	CancelGrace time.Duration
	// MaxLostAttempts is how often a Run may lose its worker before it fails with
	// attempt_lost.
	MaxLostAttempts   int
	RetentionMaxAge   time.Duration
	RetentionInterval time.Duration
	WorkerTTL         time.Duration
	// SessionMaxInactive is how long a dashboard session may go unused, from
	// session.max-inactive.
	SessionMaxInactive time.Duration
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.DurationVar(&c.RequeueDelayedRunsInterval, "scheduler.requeue-delayed-runs-interval", 100*time.Millisecond,
		"How often Runs whose wait is over, such as the backoff before a Step's retry, go back to the queue.")
	fs.DurationVar(&c.StartDeadlineCheckInterval, "scheduler.start-deadline-check-interval", time.Second,
		"How often queued Runs that did not start before their start deadline are failed.")
	fs.DurationVar(&c.DeadWorkerCheckInterval, "scheduler.dead-worker-check-interval", 5*time.Second,
		"How often worker sessions with no heartbeat for longer than dispatcher.worker-ttl are ended, and their Runs go back to the queue.")
	fs.DurationVar(&c.ScheduleCheckInterval, "scheduler.schedule-check-interval", time.Second,
		"How often schedules whose tick has come make their Runs. A cron with seconds fires no more often than this.")
	fs.DurationVar(&c.TimeoutCheckInterval, "scheduler.timeout-check-interval", time.Second,
		"How often attempts past their Task's timeout are cancelled, and cancels with no answer within run.cancel-grace end their Runs.")
	fs.DurationVar(&c.EventProcessInterval, "scheduler.event-process-interval", 100*time.Millisecond,
		"How often waits past their timeout resume, and the longest time before a sent Event is processed. A new Event is processed at once.")
	fs.DurationVar(&c.CancelGrace, "run.cancel-grace", 30*time.Second,
		"How long a worker has to stop a cancelled handler before the server ends the Run itself.")
	fs.IntVar(&c.MaxLostAttempts, "run.max-lost-attempts", 5,
		"How often a Run may lose its worker, which stopped while running it, before the Run fails with attempt_lost.")
	fs.DurationVar(&c.RetentionMaxAge, "retention.max-age", 30*24*time.Hour,
		"How long Runs and Events are kept, counted from their creation. Steps go with their Run. Runs that have not ended stay.")
	fs.DurationVar(&c.RetentionInterval, "retention.interval", time.Hour,
		"How often the partitions of the next days are made and the expired ones dropped.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.RequeueDelayedRunsInterval <= 0 {
		return errors.New("requeue delayed runs interval must be greater than 0")
	}

	if c.StartDeadlineCheckInterval <= 0 {
		return errors.New("start deadline check interval must be greater than 0")
	}

	if c.DeadWorkerCheckInterval <= 0 {
		return errors.New("dead worker check interval must be greater than 0")
	}

	if c.ScheduleCheckInterval <= 0 {
		return errors.New("schedule check interval must be greater than 0")
	}

	if c.TimeoutCheckInterval <= 0 {
		return errors.New("timeout check interval must be greater than 0")
	}

	if c.EventProcessInterval <= 0 {
		return errors.New("event process interval must be greater than 0")
	}

	if c.CancelGrace <= 0 {
		return errors.New("cancel grace must be greater than 0")
	}

	if c.MaxLostAttempts < 0 || c.MaxLostAttempts > maxLostAttemptsCap {
		return fmt.Errorf("max lost attempts must be between 0 and %d", maxLostAttemptsCap)
	}

	if c.RetentionMaxAge < minRetentionMaxAge || c.RetentionMaxAge > maxRetentionMaxAge {
		return fmt.Errorf("retention max age must be between %s and %s", minRetentionMaxAge, maxRetentionMaxAge)
	}

	if c.RetentionInterval <= 0 || c.RetentionInterval > maxRetentionInterval {
		return fmt.Errorf("retention interval must be greater than 0 and at most %s", maxRetentionInterval)
	}

	return nil
}

// Canceller tells workers to stop attempts. The dispatcher is one.
type Canceller interface {
	SendCancels(ctx context.Context, cancels []domain.LeaseCancel)
}

// Service does what is due at a time: it moves Runs whose wait in run_delayed is over to
// the queue, fails queued Runs past their start deadline, ends the sessions of dead
// workers, makes the Runs of schedules whose tick has come, cancels attempts past their
// timeout, resumes the Runs whose Event came or whose wait timed out, and archives the Tasks
// that no worker declares any more. Each batch locks
// its rows with SKIP LOCKED, so several servers can run one each. Apart from those jobs it
// keeps the daily partitions, making the next days and dropping the expired ones, and
// deletes expired idempotency keys, ended sessions and old ended workers, and fails the old
// queued Runs of archived Tasks.
type Service struct {
	cfg            Config
	logger         *slog.Logger
	runStore       store.RunStore
	workerStore    store.WorkerStore
	taskStore      store.TaskStore
	sessionStore   store.SessionStore
	partitionStore store.PartitionStore
	notifier       store.Notifier
	canceller      Canceller

	running  atomic.Bool
	stopped  chan struct{}
	stopOnce sync.Once

	// startedAt is when Run started. The reaper waits one worker TTL from it.
	startedAt time.Time
}

// New creates the scheduler. It does nothing until Run.
func New(
	cfg Config,
	logger *slog.Logger,
	runStore store.RunStore,
	workerStore store.WorkerStore,
	taskStore store.TaskStore,
	sessionStore store.SessionStore,
	partitionStore store.PartitionStore,
	notifier store.Notifier,
	canceller Canceller,
) *Service {
	return &Service{
		cfg:            cfg,
		logger:         logger,
		runStore:       runStore,
		workerStore:    workerStore,
		taskStore:      taskStore,
		sessionStore:   sessionStore,
		partitionStore: partitionStore,
		notifier:       notifier,
		canceller:      canceller,
		stopped:        make(chan struct{}),
	}
}

// PreparePartitions makes the partitions of today and the next days that do not exist yet.
// main calls it at boot, before any Run or Event can be written. It fails only when today
// or tomorrow has no partition: a failure on the days after is logged, and the retention
// pass tries again. While another server holds the partition lock, it waits for that server
// to make them, or for the lock.
func (s *Service) PreparePartitions(ctx context.Context) error {
	for waiting := false; ; waiting = true {
		createErr := s.createPartitions(ctx)
		if createErr != nil {
			s.logger.WarnContext(ctx, "create partitions failed", slog.Any("error", createErr))
		}

		missing, err := s.partitionStore.MissingPartitions(ctx, partitionDaysNeeded)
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
		case <-time.After(partitionRetryInterval):
		}
	}
}

func (s *Service) createPartitions(ctx context.Context) error {
	created, err := s.partitionStore.CreatePartitions(ctx, partitionDaysAhead)
	if len(created) > 0 {
		s.logger.InfoContext(ctx, "partitions created", slog.Any("partitions", created))
	}

	if err != nil {
		return fmt.Errorf("create partitions: %w", err)
	}

	return nil
}

// Run does each job on its own ticker until Stop is called or ctx ends. Each job runs one
// batch per tick, so Stop is seen within one batch, and a backlog in one job never holds
// up the others.
func (s *Service) Run(ctx context.Context) error {
	s.startedAt = time.Now()
	s.running.Store(true)
	defer s.running.Store(false)

	sent := s.notifier.Subscribe(store.TopicEventInbox)

	requeue := time.NewTicker(s.cfg.RequeueDelayedRunsInterval)
	defer requeue.Stop()

	deadlines := time.NewTicker(s.cfg.StartDeadlineCheckInterval)
	defer deadlines.Stop()

	deadWorkers := time.NewTicker(s.cfg.DeadWorkerCheckInterval)
	defer deadWorkers.Stop()

	schedules := time.NewTicker(s.cfg.ScheduleCheckInterval)
	defer schedules.Stop()

	timeouts := time.NewTicker(s.cfg.TimeoutCheckInterval)
	defer timeouts.Stop()

	events := time.NewTicker(s.cfg.EventProcessInterval)
	defer events.Stop()

	staleTasks := time.NewTicker(staleTaskCheckInterval)
	defer staleTasks.Stop()

	// The retention pass runs on its own goroutine: a concurrent detach waits for every
	// transaction that uses the partition, and must not hold up the jobs above.
	retentionCtx, cancelRetention := context.WithCancel(ctx)
	var retention sync.WaitGroup
	retention.Go(func() { s.runRetention(retentionCtx) })

	defer func() {
		cancelRetention()
		retention.Wait()
	}()

	for {
		select {
		case <-s.stopped:
			return nil
		case <-ctx.Done():
			return nil
		case <-requeue.C:
			s.requeueDelayedRuns(ctx)
		case <-deadlines.C:
			s.failRunsPastStartDeadline(ctx)
		case <-deadWorkers.C:
			s.endDeadWorkers(ctx)
		case <-schedules.C:
			s.fireDueSchedules(ctx)
		case <-timeouts.C:
			s.cancelTimedOutAttempts(ctx)
			s.finalizeUnackedCancels(ctx)
		case <-events.C:
			s.processEvents(ctx)
			s.expireWaits(ctx)
		case <-sent:
			s.processEvents(ctx)
		case <-staleTasks.C:
			s.archiveStaleTasks(ctx)
		}
	}
}

// runRetention runs a retention pass when Run starts and then every retention interval,
// until ctx ends.
func (s *Service) runRetention(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.RetentionInterval)
	defer ticker.Stop()

	for {
		s.failArchivedRuns(ctx)
		s.keepPartitions(ctx)
		s.deleteExpiredRows(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// keepPartitions is one retention pass. A failed step is logged and tried again at the
// next pass; a concurrent detach cut short is finished by it.
func (s *Service) keepPartitions(ctx context.Context) {
	if err := s.createPartitions(ctx); err != nil && ctx.Err() == nil {
		s.logger.ErrorContext(ctx, "create partitions failed", slog.Any("error", err))
	}

	res, err := s.partitionStore.DropExpiredPartitions(ctx, s.cfg.RetentionMaxAge)
	if len(res.Dropped) > 0 {
		s.logger.InfoContext(ctx, "expired partitions dropped", slog.Any("partitions", res.Dropped))
	}

	if len(res.Kept) > 0 {
		s.logger.InfoContext(ctx, "expired partitions kept for unfinished work", slog.Any("partitions", res.Kept))
	}

	if err != nil && ctx.Err() == nil {
		s.logger.ErrorContext(ctx, "drop expired partitions failed", slog.Any("error", err))
	}
}

// deleteExpiredRows deletes expired idempotency keys, ended sessions and workers that
// ended longer than the retention ago, a batch at a time until a batch is short.
func (s *Service) deleteExpiredRows(ctx context.Context) {
	jobs := []struct {
		name   string
		delete func(context.Context) (int, error)
	}{
		{"idempotency keys", func(ctx context.Context) (int, error) {
			return s.runStore.DeleteExpiredIdempotencyKeys(ctx, batchSize)
		}},
		{"sessions", func(ctx context.Context) (int, error) {
			return s.sessionStore.DeleteEndedSessions(ctx, s.cfg.SessionMaxInactive, batchSize)
		}},
		{"workers", func(ctx context.Context) (int, error) {
			return s.workerStore.DeleteEndedWorkers(ctx, s.cfg.RetentionMaxAge, batchSize)
		}},
	}

	for _, job := range jobs {
		total := 0
		for ctx.Err() == nil {
			n, err := job.delete(ctx)
			total += n

			if err != nil {
				if ctx.Err() == nil {
					s.logger.ErrorContext(ctx, "delete expired rows failed",
						slog.String("table", job.name),
						slog.Any("error", err),
					)
				}

				break
			}

			if n < batchSize {
				break
			}
		}

		if total > 0 {
			s.logger.InfoContext(ctx, "expired rows deleted",
				slog.String("table", job.name),
				slog.Int("rows", total),
			)
		}
	}
}

// Stop ends Run. It is safe to call more than once, and before Run.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

// Ready reports whether the scheduler runs.
func (s *Service) Ready(_ context.Context) error {
	if !s.running.Load() {
		return errors.New("not running")
	}

	return nil
}

// requeueDelayedRuns puts one batch of Runs whose wait in run_delayed is over, such as
// the backoff before a retry, back in the queue. A failed batch is tried again at the next
// tick.
func (s *Service) requeueDelayedRuns(ctx context.Context) {
	n, err := s.runStore.PromoteDueDelayed(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "requeue delayed runs failed", slog.Any("error", err))
		}

		return
	}

	if n > 0 {
		s.notifier.Notify(ctx, store.TopicRunQueue)
		s.logger.DebugContext(ctx, "delayed runs requeued", slog.Int("runs", n))
	}
}

// failRunsPastStartDeadline fails one batch of queued Runs that did not start before their
// start deadline. A failed batch is tried again at the next tick.
func (s *Service) failRunsPastStartDeadline(ctx context.Context) {
	n, err := s.runStore.ExpireStartDeadlines(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "fail runs past their start deadline failed", slog.Any("error", err))
		}

		return
	}

	if n > 0 {
		s.logger.InfoContext(ctx, "runs failed past their start deadline", slog.Int("runs", n))
	}
}

// endDeadWorkers ends one batch of worker sessions with no heartbeat for longer than the
// worker TTL, and puts the Runs they held back in the queue, or fails the Runs lost too
// often. A failed batch is tried again at the next tick.
//
// It does nothing for one worker TTL after Run starts. While the server was down, nothing
// wrote the heartbeats of its workers, so a worker that reconnects at once still looks
// dead until the first flush after it; the wait gives every live worker a TTL to
// reconnect and send a heartbeat.
func (s *Service) endDeadWorkers(ctx context.Context) {
	if time.Since(s.startedAt) < s.cfg.WorkerTTL {
		return
	}

	dead, err := s.workerStore.EndDeadWorkers(ctx, s.cfg.WorkerTTL, s.cfg.MaxLostAttempts, workerBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "end dead workers failed", slog.Any("error", err))
		}

		return
	}

	if dead.Requeued > 0 {
		s.notifier.Notify(ctx, store.TopicRunQueue)
	}

	if dead.Ended > 0 {
		s.logger.InfoContext(ctx, "dead workers ended",
			slog.Int("workers", dead.Ended),
			slog.Int("runs_requeued", dead.Requeued),
			slog.Int("runs_failed", dead.Failed),
		)
	}
}

// fireDueSchedules fires one batch of schedules whose tick has come. A failed batch is
// tried again at the next tick; the ticks it missed fire once, as after downtime.
func (s *Service) fireDueSchedules(ctx context.Context) {
	ticks, err := s.runStore.FireDueSchedules(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "fire due schedules failed", slog.Any("error", err))
		}

		return
	}

	if ticks.Broken > 0 {
		s.logger.ErrorContext(ctx, "schedules with a cron that cannot be parsed", slog.Int("schedules", ticks.Broken))
	}

	if ticks.Fired > 0 {
		s.notifier.Notify(ctx, store.TopicRunQueue)
	}

	if ticks.Fired > 0 || ticks.Skipped > 0 {
		s.logger.DebugContext(ctx, "schedules fired",
			slog.Int("runs", ticks.Fired),
			slog.Int("skipped", ticks.Skipped),
		)
	}
}

// cancelTimedOutAttempts gives one batch of attempts past their Task's timeout a pending
// cancel, then tells their workers. A failed batch is tried again at the next tick.
func (s *Service) cancelTimedOutAttempts(ctx context.Context) {
	cancels, err := s.runStore.RequestTimeoutCancels(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "cancel timed out attempts failed", slog.Any("error", err))
		}

		return
	}

	if len(cancels) == 0 {
		return
	}

	s.logger.InfoContext(ctx, "timed out attempts cancelled", slog.Int("runs", len(cancels)))
	s.canceller.SendCancels(ctx, cancels)
}

// finalizeUnackedCancels ends one batch of Runs whose worker did not answer their cancel
// within the grace period. A failed batch is tried again at the next tick.
func (s *Service) finalizeUnackedCancels(ctx context.Context) {
	n, err := s.runStore.FinalizeUnackedCancels(ctx, s.cfg.CancelGrace, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "finalize unanswered cancels failed", slog.Any("error", err))
		}

		return
	}

	if n > 0 {
		s.logger.InfoContext(ctx, "runs ended after an unanswered cancel", slog.Int("runs", n))
	}
}

// processEvents starts the triggered Runs and resumes the waiting Runs of one batch of sent
// Events. A failed batch is
// tried again at the next tick.
func (s *Service) processEvents(ctx context.Context) {
	processed, err := s.runStore.ProcessEvents(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "process events failed", slog.Any("error", err))
		}

		return
	}

	if processed.Started > 0 || processed.Resumed > 0 {
		s.notifier.Notify(ctx, store.TopicRunQueue)
	}

	if processed.Events > 0 {
		s.logger.DebugContext(ctx, "events processed",
			slog.Int("events", processed.Events),
			slog.Int("runs_started", processed.Started),
			slog.Int("runs_resumed", processed.Resumed),
		)
	}
}

// expireWaits resumes one batch of Runs whose wait timed out. A failed batch is tried again
// at the next tick.
func (s *Service) expireWaits(ctx context.Context) {
	n, err := s.runStore.ExpireWaits(ctx, batchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "expire waits failed", slog.Any("error", err))
		}

		return
	}

	if n > 0 {
		s.notifier.Notify(ctx, store.TopicRunQueue)
		s.logger.DebugContext(ctx, "waits timed out", slog.Int("runs", n))
	}
}

// archiveStaleTasks archives one batch of Tasks that no worker declares any more. A failed
// batch is tried again at the next tick.
func (s *Service) archiveStaleTasks(ctx context.Context) {
	n, err := s.taskStore.ArchiveStaleTasks(ctx, store.ArchiveStaleTasksParams{
		Grace:     staleTaskGrace,
		MaxAge:    s.cfg.RetentionMaxAge,
		BatchSize: batchSize,
	})
	if err != nil {
		if ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "archive stale tasks failed", slog.Any("error", err))
		}

		return
	}

	if n > 0 {
		s.logger.InfoContext(ctx, "stale tasks archived", slog.Int("tasks", n))
	}
}

// failArchivedRuns fails the queued Runs of archived Tasks older than the retention, a
// batch at a time until a batch is short. It runs before the partitions are dropped, which
// a queued Run would keep.
func (s *Service) failArchivedRuns(ctx context.Context) {
	total := 0
	for ctx.Err() == nil {
		n, err := s.runStore.FailArchivedRuns(ctx, s.cfg.RetentionMaxAge, batchSize)
		total += n

		if err != nil {
			if ctx.Err() == nil {
				s.logger.ErrorContext(ctx, "fail runs of archived tasks failed", slog.Any("error", err))
			}

			break
		}

		if n < batchSize {
			break
		}
	}

	if total > 0 {
		s.logger.InfoContext(ctx, "runs of archived tasks failed", slog.Int("runs", total))
	}
}
