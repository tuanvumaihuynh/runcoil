package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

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

var _ notifier.Notifier = (*Notifier)(nil)

// Notifier wakes the subscribers of its own process at once, and the other servers with
// NOTIFY, on a channel for each topic whose payload is the sender.
type Notifier struct {
	logger *slog.Logger
	pool   *pgxpool.Pool
	direct *pgxpool.Pool
	local  *inprocess.Notifier
	// id tells the signals of this server from those of the others.
	id string

	pendingMu sync.Mutex
	pending   map[notifier.Topic]struct{}
	wake      chan struct{}

	topicsMu sync.Mutex
	topics   map[notifier.Topic]struct{}
	// relisten ends the current listenToOthers, so the next one has the topics added since.
	relisten context.CancelFunc

	connected atomic.Bool

	stopped  chan struct{}
	stopOnce sync.Once

	// Tests replace these two, which need a database.
	notifyOthers   func(ctx context.Context, topics []notifier.Topic) error
	listenToOthers func(ctx context.Context, params listenParams) error
}

// NewNotifier creates the notifier, which sends on pool and listens on a connection to where
// direct connects. Until Run, signals stay in the process.
func NewNotifier(logger *slog.Logger, pool, direct *pgxpool.Pool) *Notifier {
	n := &Notifier{
		logger:   logger,
		pool:     pool,
		direct:   direct,
		local:    inprocess.NewNotifier(),
		id:       uuid.NewV7().String(),
		pending:  make(map[notifier.Topic]struct{}),
		wake:     make(chan struct{}, 1),
		topics:   make(map[notifier.Topic]struct{}),
		relisten: func() {},
		stopped:  make(chan struct{}),
	}
	n.notifyOthers = func(ctx context.Context, topics []notifier.Topic) error {
		return n.notifyChannels(ctx, n.id, topics)
	}
	n.listenToOthers = n.listenToChannels

	return n
}

// Notify does not wait for the send to the other servers, whose failure is only logged.
func (n *Notifier) Notify(ctx context.Context, topic notifier.Topic) error {
	if err := n.local.Notify(ctx, topic); err != nil {
		return fmt.Errorf("notify this server: %w", err)
	}

	n.pendingMu.Lock()
	n.pending[topic] = struct{}{}
	n.pendingMu.Unlock()

	select {
	case n.wake <- struct{}{}:
	default:
	}

	return nil
}

func (n *Notifier) Subscribe(ctx context.Context, topic notifier.Topic) (<-chan struct{}, error) {
	ch, err := n.local.Subscribe(ctx, topic)
	if err != nil {
		return nil, fmt.Errorf("subscribe on this server: %w", err)
	}

	n.topicsMu.Lock()
	defer n.topicsMu.Unlock()

	if _, ok := n.topics[topic]; !ok {
		n.topics[topic] = struct{}{}
		n.relisten()
	}

	return ch, nil
}

func (n *Notifier) Connected(context.Context) (bool, error) {
	return n.connected.Load(), nil
}

// Run sends and receives until Stop is called or ctx ends. The signals still pending then
// are sent.
func (n *Notifier) Run(ctx context.Context) error {
	listenCtx, cancel := context.WithCancel(ctx)

	var listening sync.WaitGroup
	listening.Go(func() { n.listen(listenCtx) })

	n.send(ctx)
	cancel()
	listening.Wait()

	return nil
}

// Stop ends Run. It is safe to call more than once, and before Run.
func (n *Notifier) Stop() {
	n.stopOnce.Do(func() { close(n.stopped) })
}

func (n *Notifier) isStopping() bool {
	select {
	case <-n.stopped:
		return true
	default:
		return false
	}
}

func (n *Notifier) send(ctx context.Context) {
	failing := false
	for {
		select {
		case <-n.wake:
		case <-n.stopped:
		case <-ctx.Done():
		}

		stopping := n.isStopping() || ctx.Err() != nil

		if topics := n.takePending(); len(topics) > 0 {
			err := n.sendTopics(ctx, topics)
			if err != nil && !failing {
				n.logger.WarnContext(ctx, "other servers not notified, they find new work when they next look", slog.Any("error", err))
			}
			failing = err != nil
		}

		if stopping {
			return
		}

		select {
		case <-time.After(sendInterval):
		case <-n.stopped:
		case <-ctx.Done():
		}
	}
}

func (n *Notifier) takePending() []notifier.Topic {
	n.pendingMu.Lock()
	defer n.pendingMu.Unlock()

	topics := slices.Collect(maps.Keys(n.pending))
	clear(n.pending)

	return topics
}

func (n *Notifier) sendTopics(ctx context.Context, topics []notifier.Topic) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()

	if err := n.notifyOthers(ctx, topics); err != nil {
		return fmt.Errorf("notify the other servers: %w", err)
	}

	return nil
}

func (n *Notifier) listen(ctx context.Context) {
	delay := firstReconnectDelay
	down := false
	for ctx.Err() == nil {
		listenCtx, topics := n.nextListen(ctx)
		if len(topics) == 0 {
			<-listenCtx.Done()
			continue
		}

		var readyAt time.Time
		err := n.listenToOthers(listenCtx, listenParams{
			topics: topics,
			ready: func() {
				n.logger.InfoContext(ctx, "listening to the other servers", slog.Any("topics", topics))
				readyAt = time.Now()
				down = false
				n.connected.Store(true)

				for _, topic := range topics {
					n.wakeLocal(ctx, topic)
				}
			},
			receive: func(sender string, topic notifier.Topic) {
				if sender != n.id {
					n.wakeLocal(ctx, topic)
				}
			},
		})

		// A subscriber that polls less often while connected must not finish a long wait.
		if n.connected.Swap(false) {
			for _, topic := range topics {
				n.wakeLocal(ctx, topic)
			}
		}

		if listenCtx.Err() != nil {
			continue
		}

		if !down {
			n.logger.WarnContext(ctx, "not listening to the other servers, their new work is found by looking", slog.Any("error", err))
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
func (n *Notifier) nextListen(ctx context.Context) (context.Context, []notifier.Topic) {
	n.topicsMu.Lock()
	defer n.topicsMu.Unlock()

	n.relisten()

	listenCtx, cancel := context.WithCancel(ctx)
	n.relisten = cancel

	return listenCtx, slices.Sorted(maps.Keys(n.topics))
}

func (n *Notifier) wakeLocal(ctx context.Context, topic notifier.Topic) {
	if err := n.local.Notify(ctx, topic); err != nil {
		n.logger.WarnContext(ctx, "notify this server failed",
			slog.String("topic", string(topic)),
			slog.Any("error", err),
		)
	}
}
