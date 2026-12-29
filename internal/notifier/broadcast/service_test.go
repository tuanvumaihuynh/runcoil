package broadcast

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

	"github.com/runcoil/runcoil/internal/notifier"
)

type sent struct {
	at     time.Time
	sender string
	topics []notifier.Topic
}

type fakeBroadcaster struct {
	sendDelay time.Duration
	listenErr error
	lose      chan error
	// drop ends every Listen as soon as it is ready.
	drop bool

	mu      sync.Mutex
	sends   []sent
	listens []notifier.ListenParams
}

func newFakeBroadcaster() *fakeBroadcaster {
	return &fakeBroadcaster{lose: make(chan error)}
}

func (f *fakeBroadcaster) Broadcast(ctx context.Context, sender string, topics []notifier.Topic) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	f.mu.Lock()
	f.sends = append(f.sends, sent{at: time.Now(), sender: sender, topics: slices.Sorted(slices.Values(topics))})
	f.mu.Unlock()

	select {
	case <-time.After(f.sendDelay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeBroadcaster) Listen(ctx context.Context, params notifier.ListenParams) error {
	f.mu.Lock()
	f.listens = append(f.listens, params)
	f.mu.Unlock()

	if f.listenErr != nil {
		return f.listenErr
	}

	params.Ready()
	if f.drop {
		return errors.New("dropped")
	}

	select {
	case err := <-f.lose:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeBroadcaster) sent() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.sends)
}

func (f *fakeBroadcaster) listened() []notifier.ListenParams {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.listens)
}

func run(t *testing.T, f *fakeBroadcaster) *Service {
	t.Helper()

	s := New(slog.New(slog.DiscardHandler), f)
	done := make(chan error, 1)
	go func() { done <- s.Run(context.WithoutCancel(t.Context())) }()
	t.Cleanup(func() {
		s.Stop()
		require.NoError(t, <-done)
	})
	synctest.Wait()

	return s
}

func subscribe(t *testing.T, s *Service, topic notifier.Topic) <-chan struct{} {
	t.Helper()

	ch, err := s.Subscribe(t.Context(), topic)
	require.NoError(t, err)
	synctest.Wait()
	received(ch)

	return ch
}

func received(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestNotifyMergesTheSignalsOfOneInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		start := time.Now()

		require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
		synctest.Wait()
		for range 5 {
			require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
			require.NoError(t, s.Notify(t.Context(), notifier.TopicEventInbox))
		}
		time.Sleep(time.Second)

		assert.Equal(t, []sent{
			{at: start, sender: s.id, topics: []notifier.Topic{notifier.TopicRunQueue}},
			{at: start.Add(sendInterval), sender: s.id, topics: []notifier.Topic{notifier.TopicEventInbox, notifier.TopicRunQueue}},
		}, f.sent())
	})
}

func TestNotifyDuringASendIsSentAfterIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		f.sendDelay = time.Hour
		s := run(t, f)
		ch := subscribe(t, s, notifier.TopicRunQueue)

		require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
		synctest.Wait()
		received(ch)
		require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))

		assert.True(t, received(ch), "the subscriber of this server does not wait for the send")
		assert.Len(t, f.sent(), 1)

		time.Sleep(sendTimeout + sendInterval)
		synctest.Wait()
		assert.Len(t, f.sent(), 2)
	})
}

func TestNotifyWithACancelledContextIsSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		require.NoError(t, s.Notify(ctx, notifier.TopicRunQueue))
		synctest.Wait()

		assert.Len(t, f.sent(), 1)
	})
}

func TestStopSendsWhatIsPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := New(slog.New(slog.DiscardHandler), f)
		require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
		s.Stop()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.NoError(t, s.Run(ctx))

		assert.Len(t, f.sent(), 1)
	})
}

func TestStopSendsAtMostOnceMore(t *testing.T) {
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			f := newFakeBroadcaster()
			f.sendDelay = time.Hour
			s := New(slog.New(slog.DiscardHandler), f)
			done := make(chan error, 1)
			go func() { done <- s.Run(t.Context()) }()

			require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
			synctest.Wait()
			s.Stop()

			ended := false
			for range 10 {
				require.NoError(t, s.Notify(t.Context(), notifier.TopicRunQueue))
				time.Sleep(sendTimeout / 2)
				synctest.Wait()
				ended = ended || len(done) == 1
			}

			require.True(t, ended)
			assert.LessOrEqual(t, len(f.sent()), 2)
		})
	}
}

func TestReceiveWakesOnlyForOtherServers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		runs := subscribe(t, s, notifier.TopicRunQueue)
		events := subscribe(t, s, notifier.TopicEventInbox)
		received(runs)
		listens := f.listened()
		listen := listens[len(listens)-1]

		listen.Receive(s.id, notifier.TopicRunQueue)
		assert.False(t, received(runs), "a signal of its own")

		listen.Receive("other", notifier.TopicRunQueue)
		assert.True(t, received(runs))
		assert.False(t, received(events))

		time.Sleep(time.Second)
		assert.Empty(t, f.sent(), "a received signal is not sent on")
	})
}

func TestListenFollowsTheSubscribedTopics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		assert.Empty(t, f.listened(), "nothing to listen to")

		runs := subscribe(t, s, notifier.TopicRunQueue)
		subscribe(t, s, notifier.TopicRunQueue)
		require.Len(t, f.listened(), 1)
		assert.Equal(t, []notifier.Topic{notifier.TopicRunQueue}, f.listened()[0].Topics)

		received(runs)
		subscribe(t, s, notifier.TopicEventInbox)
		require.Len(t, f.listened(), 2)
		assert.Equal(t, []notifier.Topic{notifier.TopicEventInbox, notifier.TopicRunQueue}, f.listened()[1].Topics)
		assert.True(t, received(runs), "signals may have been missed between the two")
	})
}

func TestListenAgainAfterALostConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		ch := subscribe(t, s, notifier.TopicRunQueue)

		f.lose <- errors.New("lost")
		time.Sleep(2 * firstReconnectDelay)
		synctest.Wait()

		assert.Len(t, f.listened(), 2)
		assert.True(t, received(ch), "signals may have been missed while the connection was down")
	})
}

func TestListenBacksOff(t *testing.T) {
	tests := map[string]*fakeBroadcaster{
		"no connection":           {listenErr: errors.New("refused")},
		"connection lost at once": {drop: true},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := run(t, f)
				subscribe(t, s, notifier.TopicRunQueue)

				time.Sleep(time.Minute)
				synctest.Wait()

				assert.Greater(t, len(f.listened()), 10)
				assert.Less(t, len(f.listened()), 40)
			})
		})
	}
}

func TestListenBacksOffAnewAfterALongConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeBroadcaster()
		s := run(t, f)
		subscribe(t, s, notifier.TopicRunQueue)

		for i := range 10 {
			time.Sleep(maxReconnectDelay)
			f.lose <- errors.New("lost")
			time.Sleep(2 * firstReconnectDelay)
			synctest.Wait()
			assert.Len(t, f.listened(), i+2)
		}
	})
}
