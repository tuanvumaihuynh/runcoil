package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/internal/store"
)

// shutdownTimeout bounds how long a stop waits for the open calls to return and the last
// heartbeats to be written.
const shutdownTimeout = 10 * time.Second

// cancelInterval is how often the dispatcher looks for cancels with no signal.
const cancelInterval = time.Second

// maxSlotsPerClaim bounds the Runs whose inputs one claim reads, and the streams that end
// when it fails.
const maxSlotsPerClaim = 200

// Config is the port of the worker protocol, and the timing of the dispatcher and of the
// worker sessions it holds.
type Config struct {
	Port              int
	ClaimInterval     time.Duration
	HeartbeatInterval time.Duration
	WorkerTTL         time.Duration
	// MaxLostAttempts is the scheduler's run.max-lost-attempts, which main copies here: a
	// Run whose worker dropped it without a result more often fails. It has no key of its
	// own.
	MaxLostAttempts int
	// Retry is the policy of a failed Step whose Run and Step set none.
	Retry RetryConfig
}

// RetryConfig is the server's default retry policy. Jitter spreads each delay by up to
// that fraction, either way, so Steps that failed together do not retry together.
type RetryConfig struct {
	MaxAttempts int
	Delays      []time.Duration
	Jitter      float64
}

// RegisterFlags declares the retry.* keys with their defaults and help text.
func (c *RetryConfig) RegisterFlags(fs *pflag.FlagSet) {
	fs.IntVar(&c.MaxAttempts, "retry.max-attempts", 4, "Attempts of a failed Step, the first one included, when neither the Step nor its Task sets them.")
	fs.DurationSliceVar(&c.Delays, "retry.delays",
		[]time.Duration{5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute, 3 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour},
		"Delays before each retry when neither the Step nor its Task sets them. The last one repeats.")
	fs.Float64Var(&c.Jitter, "retry.jitter", 0.2, "Fraction by which each retry delay is spread either way, from 0 to 1.")
}

// Validate checks the default policy against the limits of every policy, and the jitter.
func (c *RetryConfig) Validate() error {
	if c.MaxAttempts < 1 {
		return errors.New("max attempts must be at least 1")
	}

	if len(c.Delays) == 0 {
		return errors.New("delays must list at least one duration")
	}

	if err := c.Policy().Validate(); err != nil {
		return fmt.Errorf("policy: %w", err)
	}

	if c.Jitter < 0 || c.Jitter > 1 {
		return errors.New("jitter must be between 0 and 1")
	}

	return nil
}

// Policy returns the default policy.
func (c RetryConfig) Policy() domain.RetryPolicy {
	return domain.RetryPolicy{MaxAttempts: c.MaxAttempts, Delays: c.Delays}
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.IntVar(&c.Port, "dispatcher.port", 7070, "Port of the worker protocol and the client API, over HTTP/2.")
	fs.DurationVar(&c.ClaimInterval, "dispatcher.claim-interval", 100*time.Millisecond, "How often the dispatcher looks for queued Runs for the workers with free slots. A new Run or a freed slot also wakes it, so a Run usually starts sooner. While it finds none and hears the other servers, it looks less often, down to once a second.")
	fs.DurationVar(&c.HeartbeatInterval, "dispatcher.heartbeat-interval", 10*time.Second, "How often a worker sends a heartbeat, and the server a keepalive.")
	RegisterWorkerTTL(fs, &c.WorkerTTL)
	c.Retry.RegisterFlags(fs)
}

// RegisterWorkerTTL declares the one key of the section that the scheduler also needs.
func RegisterWorkerTTL(fs *pflag.FlagSet, ttl *time.Duration) {
	fs.DurationVar(ttl, "dispatcher.worker-ttl", 30*time.Second, "With no heartbeat for longer than this, a worker session ends.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}

	if c.ClaimInterval <= 0 {
		return errors.New("claim interval must be greater than 0")
	}

	if c.HeartbeatInterval <= 0 {
		return errors.New("heartbeat interval must be greater than 0")
	}

	if c.WorkerTTL <= c.HeartbeatInterval {
		return errors.New("worker ttl must be longer than the heartbeat interval")
	}

	if err := c.Retry.Validate(); err != nil {
		return fmt.Errorf("retry: %w", err)
	}

	return nil
}

// Service serves the worker protocol on its own port. It holds the streams of the
// connected workers, claims queued Runs for the ones with free slots, and flushes their
// heartbeats.
type Service struct {
	cfg         Config
	logger      *slog.Logger
	workerStore store.WorkerStore
	runStore    store.RunStore
	apiKeyStore store.APIKeyStore
	notifier    notifier.Notifier

	apiKeyService services.APIKeyService
	runService    services.RunService
	eventService  services.EventService

	// id is this dispatcher's. Each stream it holds carries it, and a claim checks it,
	// so only the dispatcher holding a worker's stream claims Runs for that worker.
	id uuid.UUID

	mu      sync.Mutex
	streams map[uuid.UUID]*stream

	beatsMu sync.Mutex
	beats   map[uuid.UUID]time.Time

	keyUsesMu sync.Mutex
	keyUses   map[uuid.UUID]time.Time

	freed chan struct{}

	serving  atomic.Bool
	stopped  chan struct{}
	stopOnce sync.Once
}

// New creates the dispatcher. It serves and claims nothing until Run.
func New(
	cfg Config,
	logger *slog.Logger,
	workerStore store.WorkerStore,
	runStore store.RunStore,
	apiKeyStore store.APIKeyStore,
	n notifier.Notifier,
	apiKeyService services.APIKeyService,
	runService services.RunService,
	eventService services.EventService,
) *Service {
	return &Service{
		cfg:           cfg,
		logger:        logger,
		workerStore:   workerStore,
		runStore:      runStore,
		apiKeyStore:   apiKeyStore,
		notifier:      n,
		apiKeyService: apiKeyService,
		runService:    runService,
		eventService:  eventService,
		id:            uuid.NewV7(),
		streams:       make(map[uuid.UUID]*stream),
		beats:         make(map[uuid.UUID]time.Time),
		keyUses:       make(map[uuid.UUID]time.Time),
		freed:         make(chan struct{}, 1),
		stopped:       make(chan struct{}),
	}
}

// Run serves the worker protocol, claims, flushes heartbeats and records that this
// dispatcher is alive until Stop is called or ctx ends.
func (s *Service) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", s.cfg.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	return s.serve(ctx, listener)
}

func (s *Service) serve(ctx context.Context, listener net.Listener) error {
	if err := s.workerStore.BeatDispatcher(ctx, s.id); err != nil {
		return fmt.Errorf("beat dispatcher: %w", errors.Join(err, listener.Close()))
	}

	srv := s.newHTTPServer()

	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(listener)
	}()

	s.serving.Store(true)
	defer s.serving.Store(false)

	s.logger.InfoContext(ctx, "dispatcher listening",
		slog.String("addr", listener.Addr().String()),
		slog.String("dispatcher_id", s.id.String()),
	)

	err := s.loop(ctx, served)

	s.mu.Lock()
	open := len(s.streams)
	s.mu.Unlock()

	s.logger.InfoContext(ctx, "dispatcher stopping", slog.Int("streams", open))

	// The streams end when stopped is closed, so the shutdown does not wait for them. One
	// drain context bounds the shutdown and the last flush, which runs after the shutdown
	// so it writes the heartbeats that arrived during it.
	s.Stop()

	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if shutdownErr := srv.Shutdown(drainCtx); shutdownErr != nil {
		err = errors.Join(err, fmt.Errorf("shutdown http: %w", errors.Join(shutdownErr, srv.Close())))
	}

	s.flushHeartbeats(drainCtx)
	s.flushKeyUses(drainCtx)

	return err
}

// loop claims, flushes and beats until Stop is called, ctx ends or the server fails.
func (s *Service) loop(ctx context.Context, served <-chan error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	queued, err := s.notifier.Subscribe(ctx, notifier.TopicRunQueue)
	if err != nil {
		return fmt.Errorf("subscribe to the run queue: %w", err)
	}

	cancelled, err := s.notifier.Subscribe(ctx, notifier.TopicCancel)
	if err != nil {
		return fmt.Errorf("subscribe to cancels: %w", err)
	}

	// On a goroutine of its own, so that a slow claim does not hold up a cancel.
	var cancelling sync.WaitGroup
	cancelling.Go(func() { s.cancelLoop(ctx, cancelled) })
	defer func() {
		cancel()
		cancelling.Wait()
	}()

	claim := notifier.NewPollTimer(s.notifier, s.cfg.ClaimInterval)
	defer claim.Stop()

	flush := time.NewTicker(s.cfg.WorkerTTL / 3)
	defer flush.Stop()

	beat := time.NewTicker(s.cfg.HeartbeatInterval)
	defer beat.Stop()

	for {
		select {
		case <-s.stopped:
			return nil
		case <-ctx.Done():
			return nil
		case err := <-served:
			return fmt.Errorf("serve http: %w", err)
		case <-claim.C:
			claim.Next(ctx, s.claimAll(ctx))
		case <-queued:
			s.claimAll(ctx)
			claim.Signal()
		case <-s.freed:
			s.claimAll(ctx)
			claim.Signal()
		case <-flush.C:
			s.flushHeartbeats(ctx)
			s.flushKeyUses(ctx)
		case <-beat.C:
			if err := s.workerStore.BeatDispatcher(ctx, s.id); err != nil {
				s.logger.ErrorContext(ctx, "beat dispatcher failed", slog.Any("error", err))
			}
		}
	}
}

func (s *Service) cancelLoop(ctx context.Context, cancelled <-chan struct{}) {
	ticker := time.NewTicker(cancelInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-cancelled:
		}

		s.sendCancels(ctx)
	}
}

// Ready reports whether the dispatcher takes workers: it serves and is not stopping.
func (s *Service) Ready(_ context.Context) error {
	if s.isStopping() {
		return errors.New("shutting down")
	}

	if !s.serving.Load() {
		return errors.New("not serving")
	}

	return nil
}

// Stop ends the streams and the loops. It is safe to call more than once, and before Run.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

func (s *Service) isStopping() bool {
	select {
	case <-s.stopped:
		return true
	default:
		return false
	}
}

// claimAll claims queued Runs for every stream with free slots and pushes them, and reports
// whether there were any. Streams with the same Tasks share their claims. After a claim that
// leaves slots free, streams with only those Tasks are skipped. That claim may have passed
// over Runs that another server had locked, which a later claim finds.
func (s *Service) claimAll(ctx context.Context) bool {
	found := false
	empty := make(map[uuid.UUID]struct{})
	isEmpty := func(id uuid.UUID) bool {
		_, ok := empty[id]
		return ok
	}

	for _, batch := range claimBatches(s.claimable()) {
		if s.isStopping() {
			break
		}

		if !slices.ContainsFunc(batch.taskIDs, func(id uuid.UUID) bool { return !isEmpty(id) }) {
			continue
		}

		res, ok := s.claim(ctx, batch)
		found = found || len(res.Assigns) > 0
		if ok && res.QueueEmpty {
			for _, id := range batch.taskIDs {
				empty[id] = struct{}{}
			}
		}
	}

	return found
}

// claim claims Runs for the streams of the batch and pushes them. It reports false after an
// error.
func (s *Service) claim(ctx context.Context, batch claimBatch) (domain.ClaimRunsResult, bool) {
	res, err := s.workerStore.ClaimRuns(ctx, domain.ClaimRunsParams{
		DispatcherID: s.id,
		TaskIDs:      batch.taskIDs,
		Streams:      batch.streams,
	})
	if err != nil {
		// The claim may have committed before the error, so the workers reconnect and the
		// reconcile puts what they were never sent back in the queue, counted as lost.
		s.logger.ErrorContext(ctx, "claim runs failed, ending the streams",
			slog.Int("streams", len(batch.streams)),
			slog.Any("error", err),
		)
		for _, st := range batch.streams {
			s.end(st.WorkerID, st.StreamID)
		}

		return domain.ClaimRunsResult{}, false
	}

	// Runs meant for them are still queued.
	if len(res.Fenced) > 0 {
		s.wakeClaim()
	}

	for _, st := range batch.streams {
		if slices.Contains(res.Fenced, st.WorkerID) {
			s.logger.InfoContext(ctx, "stream fenced",
				slog.String("worker_id", st.WorkerID.String()),
				slog.String("stream_id", st.StreamID.String()),
			)
			s.end(st.WorkerID, st.StreamID)

			continue
		}

		s.push(ctx, st.WorkerID, st.StreamID, res.Assigns[st.WorkerID])
	}

	return res, true
}

// claimBatch is the streams of one claim. All have the same Tasks.
type claimBatch struct {
	taskIDs []uuid.UUID
	streams []domain.ClaimStream
	slots   int
}

// claimBatches puts streams with the same Tasks together, up to maxSlotsPerClaim. A stream
// with more slots gets a batch of its own.
func claimBatches(targets []claimTarget) []claimBatch {
	var batches []claimBatch
	last := make(map[string]int) // the batch being filled, by Tasks
	for _, c := range targets {
		var key strings.Builder
		for _, id := range slices.SortedFunc(slices.Values(c.taskIDs), uuid.UUID.Compare) {
			key.Write(id[:])
		}

		i, ok := last[key.String()]
		if !ok || batches[i].slots+c.free > maxSlotsPerClaim {
			i = len(batches)
			last[key.String()] = i
			batches = append(batches, claimBatch{taskIDs: c.taskIDs})
		}

		batches[i].streams = append(batches[i].streams, domain.ClaimStream{WorkerID: c.workerID, StreamID: c.streamID, Slots: c.free})
		batches[i].slots += c.free
	}

	return batches
}

// flushHeartbeats writes the heartbeats received since the last flush.
func (s *Service) flushHeartbeats(ctx context.Context) {
	s.beatsMu.Lock()
	beats := s.beats
	s.beats = make(map[uuid.UUID]time.Time, len(beats))
	s.beatsMu.Unlock()

	if len(beats) == 0 {
		return
	}

	ids := make([]uuid.UUID, 0, len(beats))
	times := make([]time.Time, 0, len(beats))
	for id, at := range beats {
		ids = append(ids, id)
		times = append(times, at)
	}

	if err := s.workerStore.FlushHeartbeats(ctx, ids, times); err != nil {
		s.logger.ErrorContext(ctx, "flush heartbeats failed", slog.Any("error", err))
		s.keepHeartbeats(beats)

		return
	}

	s.logger.DebugContext(ctx, "heartbeats flushed", slog.Int("count", len(ids)))
}

// keepHeartbeats puts back the heartbeats a failed flush did not write, so the next flush
// tries again. A heartbeat received since then is newer and stays.
func (s *Service) keepHeartbeats(beats map[uuid.UUID]time.Time) {
	s.beatsMu.Lock()
	defer s.beatsMu.Unlock()

	for id, at := range beats {
		if newer, ok := s.beats[id]; ok && newer.After(at) {
			continue
		}

		s.beats[id] = at
	}
}

// recordKeyUse notes that a worker registered with the API key. The next flush writes it.
func (s *Service) recordKeyUse(apiKeyID uuid.UUID) {
	s.keyUsesMu.Lock()
	defer s.keyUsesMu.Unlock()

	s.keyUses[apiKeyID] = time.Now()
}

// flushKeyUses writes when each API key was last used, for the keys used since the last
// flush.
func (s *Service) flushKeyUses(ctx context.Context) {
	s.keyUsesMu.Lock()
	uses := s.keyUses
	s.keyUses = make(map[uuid.UUID]time.Time, len(uses))
	s.keyUsesMu.Unlock()

	if len(uses) == 0 {
		return
	}

	ids := make([]uuid.UUID, 0, len(uses))
	times := make([]time.Time, 0, len(uses))
	for id, at := range uses {
		ids = append(ids, id)
		times = append(times, at)
	}

	if err := s.apiKeyStore.TouchAPIKeys(ctx, ids, times); err != nil {
		s.logger.ErrorContext(ctx, "flush api key uses failed", slog.Any("error", err))
		s.keepKeyUses(uses)
	}
}

// keepKeyUses puts back the uses a failed flush did not write, so the next flush tries
// again. A use recorded since then is newer and stays.
func (s *Service) keepKeyUses(uses map[uuid.UUID]time.Time) {
	s.keyUsesMu.Lock()
	defer s.keyUsesMu.Unlock()

	for id, at := range uses {
		if newer, ok := s.keyUses[id]; ok && newer.After(at) {
			continue
		}

		s.keyUses[id] = at
	}
}
