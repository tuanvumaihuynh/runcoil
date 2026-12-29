package broadcast

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
)

const (
	// sendInterval is the shortest time between two sends. Signals in between go together.
	sendInterval = 10 * time.Millisecond
	sendTimeout  = time.Second

	firstReconnectDelay = 100 * time.Millisecond
	maxReconnectDelay   = 5 * time.Second
)

var _ notifier.Notifier = (*Service)(nil)

// Service is a Notifier whose signals also reach the other servers, through a Broadcaster.
// Subscribers of its own process get them without it.
type Service struct {
	logger      *slog.Logger
	broadcaster notifier.Broadcaster
	local       *inprocess.Notifier
	// id tells the signals of this server from those of the others.
	id string

	pendingMu sync.Mutex
	pending   map[notifier.Topic]struct{}
	wake      chan struct{}

	topicsMu sync.Mutex
	topics   map[notifier.Topic]struct{}
	// relisten ends the current Listen, so the next one has the topics added since.
	relisten context.CancelFunc

	stopped  chan struct{}
	stopOnce sync.Once
}

// New creates the service. Until Run, signals stay in the process.
func New(logger *slog.Logger, broadcaster notifier.Broadcaster) *Service {
	return &Service{
		logger:      logger,
		broadcaster: broadcaster,
		local:       inprocess.NewNotifier(),
		id:          uuid.NewV7().String(),
		pending:     make(map[notifier.Topic]struct{}),
		wake:        make(chan struct{}, 1),
		topics:      make(map[notifier.Topic]struct{}),
		relisten:    func() {},
		stopped:     make(chan struct{}),
	}
}

// Notify does not wait for the send to the other servers, whose failure is only logged.
func (s *Service) Notify(ctx context.Context, topic notifier.Topic) error {
	if err := s.local.Notify(ctx, topic); err != nil {
		return fmt.Errorf("notify this server: %w", err)
	}

	s.pendingMu.Lock()
	s.pending[topic] = struct{}{}
	s.pendingMu.Unlock()

	select {
	case s.wake <- struct{}{}:
	default:
	}

	return nil
}

func (s *Service) Subscribe(ctx context.Context, topic notifier.Topic) (<-chan struct{}, error) {
	ch, err := s.local.Subscribe(ctx, topic)
	if err != nil {
		return nil, fmt.Errorf("subscribe on this server: %w", err)
	}

	s.topicsMu.Lock()
	defer s.topicsMu.Unlock()

	if _, ok := s.topics[topic]; !ok {
		s.topics[topic] = struct{}{}
		s.relisten()
	}

	return ch, nil
}

// Run sends and receives until Stop is called or ctx ends. The signals still pending then
// are sent.
func (s *Service) Run(ctx context.Context) error {
	listenCtx, cancel := context.WithCancel(ctx)

	var listening sync.WaitGroup
	listening.Go(func() { s.listen(listenCtx) })

	s.send(ctx)
	cancel()
	listening.Wait()

	return nil
}

// Stop ends Run. It is safe to call more than once, and before Run.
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

func (s *Service) send(ctx context.Context) {
	failing := false
	for {
		select {
		case <-s.wake:
		case <-s.stopped:
		case <-ctx.Done():
		}

		stopping := s.isStopping() || ctx.Err() != nil

		err := s.sendPending(ctx)
		if err != nil && !failing {
			s.logger.WarnContext(ctx, "broadcast failed, other servers find new work when they next look", slog.Any("error", err))
		}
		failing = err != nil

		if stopping {
			return
		}

		select {
		case <-time.After(sendInterval):
		case <-s.stopped:
		case <-ctx.Done():
		}
	}
}

func (s *Service) sendPending(ctx context.Context) error {
	s.pendingMu.Lock()
	topics := slices.Collect(maps.Keys(s.pending))
	clear(s.pending)
	s.pendingMu.Unlock()

	if len(topics) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()

	if err := s.broadcaster.Broadcast(ctx, s.id, topics); err != nil {
		return fmt.Errorf("broadcast: %w", err)
	}

	return nil
}

func (s *Service) listen(ctx context.Context) {
	delay := firstReconnectDelay
	down := false
	for ctx.Err() == nil {
		listenCtx, topics := s.nextListen(ctx)
		if len(topics) == 0 {
			<-listenCtx.Done()
			continue
		}

		var readyAt time.Time
		err := s.broadcaster.Listen(listenCtx, notifier.ListenParams{
			Topics: topics,
			Ready: func() {
				s.logger.InfoContext(ctx, "listening to the other servers", slog.Any("topics", topics))
				readyAt = time.Now()
				down = false

				for _, topic := range topics {
					s.wakeLocal(ctx, topic)
				}
			},
			Receive: func(sender string, topic notifier.Topic) {
				if sender != s.id {
					s.wakeLocal(ctx, topic)
				}
			},
		})
		if listenCtx.Err() != nil {
			continue
		}

		if !down {
			s.logger.WarnContext(ctx, "not listening to the other servers, their new work is found by looking", slog.Any("error", err))
			down = true
		}

		if !readyAt.IsZero() && time.Since(readyAt) >= maxReconnectDelay {
			delay = firstReconnectDelay
		}

		select {
		case <-time.After(delay/2 + rand.N(delay)): //nolint:gosec // Jitter needs no secure random.
		case <-listenCtx.Done():
		}

		delay = min(2*delay, maxReconnectDelay)
	}
}

// nextListen returns the topics to listen to, and a context that ends when one is added.
func (s *Service) nextListen(ctx context.Context) (context.Context, []notifier.Topic) {
	s.topicsMu.Lock()
	defer s.topicsMu.Unlock()

	s.relisten()

	listenCtx, cancel := context.WithCancel(ctx)
	s.relisten = cancel

	return listenCtx, slices.Sorted(maps.Keys(s.topics))
}

func (s *Service) wakeLocal(ctx context.Context, topic notifier.Topic) {
	if err := s.local.Notify(ctx, topic); err != nil {
		s.logger.WarnContext(ctx, "notify this server failed",
			slog.String("topic", string(topic)),
			slog.Any("error", err),
		)
	}
}
