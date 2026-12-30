package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/notifier"
)

type sent struct {
	at     time.Time
	topics []notifier.Topic
}

type fakeChannels struct {
	sendDelay time.Duration
	listenErr error
	lose      chan error
	// drop ends every listen as soon as it is ready.
	drop bool
	// hang keeps every new listen from being ready.
	hang atomic.Bool

	mu      sync.Mutex
	sends   []sent
	listens []listenParams
}

func newFakeChannels() *fakeChannels {
	return &fakeChannels{lose: make(chan error)}
}

func (f *fakeChannels) notify(ctx context.Context, topics []notifier.Topic) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	f.mu.Lock()
	f.sends = append(f.sends, sent{at: time.Now(), topics: slices.Sorted(slices.Values(topics))})
	f.mu.Unlock()

	select {
	case <-time.After(f.sendDelay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeChannels) listen(ctx context.Context, params listenParams) error {
	f.mu.Lock()
	f.listens = append(f.listens, params)
	f.mu.Unlock()

	if f.listenErr != nil {
		return f.listenErr
	}

	if f.hang.Load() {
		<-ctx.Done()
		return ctx.Err()
	}

	params.ready()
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

func (f *fakeChannels) sent() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.sends)
}

func (f *fakeChannels) listened() []listenParams {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.listens)
}

func newTestNotifier(f *fakeChannels) *Notifier {
	n := NewNotifier(slog.New(slog.DiscardHandler), nil, nil)
	n.notifyOthers = f.notify
	n.listenToOthers = f.listen

	return n
}

func run(t *testing.T, f *fakeChannels) *Notifier {
	t.Helper()

	n := newTestNotifier(f)
	done := make(chan error, 1)
	go func() { done <- n.Run(context.WithoutCancel(t.Context())) }()
	t.Cleanup(func() {
		n.Stop()
		require.NoError(t, <-done)
	})
	synctest.Wait()

	return n
}

func subscribe(t *testing.T, n *Notifier, topic notifier.Topic) <-chan struct{} {
	t.Helper()

	ch, err := n.Subscribe(t.Context(), topic)
	require.NoError(t, err)
	synctest.Wait()
	received(ch)

	return ch
}

func connected(t *testing.T, n *Notifier) bool {
	t.Helper()

	ok, err := n.Connected(t.Context())
	require.NoError(t, err)

	return ok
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
		f := newFakeChannels()
		n := run(t, f)
		start := time.Now()

		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
		synctest.Wait()
		for range 5 {
			require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
			require.NoError(t, n.Notify(t.Context(), notifier.TopicEventInbox))
		}
		time.Sleep(time.Second)

		assert.Equal(t, []sent{
			{at: start, topics: []notifier.Topic{notifier.TopicRunQueue}},
			{at: start.Add(sendInterval), topics: []notifier.Topic{notifier.TopicEventInbox, notifier.TopicRunQueue}},
		}, f.sent())
	})
}

func TestNotifyDuringASendIsSentAfterIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		f.sendDelay = time.Hour
		n := run(t, f)
		ch := subscribe(t, n, notifier.TopicRunQueue)

		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
		synctest.Wait()
		received(ch)
		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))

		assert.True(t, received(ch), "the subscriber of this server does not wait for the send")
		assert.Len(t, f.sent(), 1)

		time.Sleep(sendTimeout + sendInterval)
		synctest.Wait()
		assert.Len(t, f.sent(), 2)
	})
}

func TestNotifyWithACancelledContextIsSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := run(t, f)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		require.NoError(t, n.Notify(ctx, notifier.TopicRunQueue))
		synctest.Wait()

		assert.Len(t, f.sent(), 1)
	})
}

func TestStopSendsWhatIsPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := newTestNotifier(f)
		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
		n.Stop()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.NoError(t, n.Run(ctx))

		assert.Len(t, f.sent(), 1)
	})
}

func TestStopSendsAtMostOnceMore(t *testing.T) {
	for range 50 {
		synctest.Test(t, func(t *testing.T) {
			f := newFakeChannels()
			f.sendDelay = time.Hour
			n := newTestNotifier(f)
			done := make(chan error, 1)
			go func() { done <- n.Run(t.Context()) }()

			require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
			synctest.Wait()
			n.Stop()

			ended := false
			for range 10 {
				require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
				time.Sleep(sendTimeout / 2)
				synctest.Wait()
				ended = ended || len(done) == 1
			}

			require.True(t, ended)
			assert.LessOrEqual(t, len(f.sent()), 2)
		})
	}
}

func TestAFailingSendIsLoggedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		n := newTestNotifier(newFakeChannels())
		n.logger = slog.New(slog.NewTextHandler(&logs, nil))
		n.notifyOthers = func(context.Context, []notifier.Topic) error { return errors.New("down") }
		go func() { _ = n.Run(t.Context()) }()

		for range 3 {
			require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
			time.Sleep(time.Second)
			// A signal merged into the send before it leaves a wake with nothing pending.
			n.wake <- struct{}{}
			time.Sleep(time.Second)
		}
		n.Stop()
		synctest.Wait()

		assert.Equal(t, 1, strings.Count(logs.String(), "other servers not notified"))
	})
}

func TestReceiveWakesOnlyForOtherServers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := run(t, f)
		runs := subscribe(t, n, notifier.TopicRunQueue)
		events := subscribe(t, n, notifier.TopicEventInbox)
		received(runs)
		listens := f.listened()
		listen := listens[len(listens)-1]

		listen.receive(n.id, notifier.TopicRunQueue)
		assert.False(t, received(runs), "a signal of its own")

		listen.receive("other", notifier.TopicRunQueue)
		assert.True(t, received(runs))
		assert.False(t, received(events))

		time.Sleep(time.Second)
		assert.Empty(t, f.sent(), "a received signal is not sent on")
	})
}

func TestListenFollowsTheSubscribedTopics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := run(t, f)
		assert.Empty(t, f.listened(), "nothing to listen to")

		runs := subscribe(t, n, notifier.TopicRunQueue)
		subscribe(t, n, notifier.TopicRunQueue)
		require.Len(t, f.listened(), 1)
		assert.Equal(t, []notifier.Topic{notifier.TopicRunQueue}, f.listened()[0].topics)

		received(runs)
		subscribe(t, n, notifier.TopicEventInbox)
		require.Len(t, f.listened(), 2)
		assert.Equal(t, []notifier.Topic{notifier.TopicEventInbox, notifier.TopicRunQueue}, f.listened()[1].topics)
		assert.True(t, received(runs), "signals may have been missed between the two")
	})
}

func TestListeningToANewTopicWakesTheOthersBeforeItConnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := run(t, f)
		runs := subscribe(t, n, notifier.TopicRunQueue)
		received(runs)

		f.hang.Store(true)
		subscribe(t, n, notifier.TopicEventInbox)

		assert.False(t, connected(t, n))
		assert.True(t, received(runs))
	})
}

func TestListenAgainAfterALostConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeChannels()
		n := run(t, f)
		ch := subscribe(t, n, notifier.TopicRunQueue)

		assert.True(t, connected(t, n))

		f.lose <- errors.New("lost")
		synctest.Wait()
		assert.False(t, connected(t, n))
		assert.True(t, received(ch), "the subscribers learn that the connection is lost")

		time.Sleep(2 * firstReconnectDelay)
		synctest.Wait()

		assert.True(t, connected(t, n))
		assert.Len(t, f.listened(), 2)
		assert.True(t, received(ch), "signals may have been missed while the connection was down")
	})
}

func TestListenBacksOff(t *testing.T) {
	tests := map[string]*fakeChannels{
		"no connection":           {listenErr: errors.New("refused")},
		"connection lost at once": {drop: true},
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := run(t, f)
				subscribe(t, n, notifier.TopicRunQueue)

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
		f := newFakeChannels()
		n := run(t, f)
		subscribe(t, n, notifier.TopicRunQueue)

		for i := range 10 {
			time.Sleep(maxReconnectDelay)
			f.lose <- errors.New("lost")
			time.Sleep(2 * firstReconnectDelay)
			synctest.Wait()
			assert.Len(t, f.listened(), i+2)
		}
	})
}
