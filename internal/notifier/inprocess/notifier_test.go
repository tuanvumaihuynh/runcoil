package inprocess

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/notifier"
)

func received(ch <-chan struct{}) int {
	n := 0
	for {
		select {
		case <-ch:
			n++
		default:
			return n
		}
	}
}

func subscribe(t *testing.T, n *Notifier, topic notifier.Topic) <-chan struct{} {
	t.Helper()

	ch, err := n.Subscribe(t.Context(), topic)
	require.NoError(t, err)

	return ch
}

func TestSubscribeWakesOnceAtTheStart(t *testing.T) {
	assert.Equal(t, 1, received(subscribe(t, NewNotifier(), notifier.TopicRunQueue)))
}

func TestNotifyWakesEverySubscriberOfTheTopic(t *testing.T) {
	n := NewNotifier()
	first, second := subscribe(t, n, notifier.TopicRunQueue), subscribe(t, n, notifier.TopicRunQueue)
	other := subscribe(t, n, notifier.TopicEventInbox)
	received(first)
	received(second)
	received(other)

	require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))

	assert.Equal(t, 1, received(first))
	assert.Equal(t, 1, received(second))
	assert.Zero(t, received(other))
}

func TestNotifyMergesWakeUpsNobodyHasRead(t *testing.T) {
	n := NewNotifier()
	ch := subscribe(t, n, notifier.TopicRunQueue)

	for range 3 {
		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
	}

	assert.Equal(t, 1, received(ch))
}

func TestSubscribeEndsWithItsContext(t *testing.T) {
	n := NewNotifier()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := n.Subscribe(ctx, notifier.TopicRunQueue)
	require.NoError(t, err)
	kept := subscribe(t, n, notifier.TopicRunQueue)
	received(kept)

	cancel()

	require.Eventually(t, func() bool {
		n.mu.RLock()
		defer n.mu.RUnlock()

		return len(n.subscribers[notifier.TopicRunQueue]) == 1
	}, time.Second, time.Millisecond)
	require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
	assert.Equal(t, 1, received(kept))
}
