package inprocess

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/pubsub"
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

func subscribe(t *testing.T, p *PubSub, topic pubsub.Topic) <-chan struct{} {
	t.Helper()

	ch, err := p.Subscribe(t.Context(), topic)
	require.NoError(t, err)

	return ch
}

func TestSubscribeWakesOnceAtTheStart(t *testing.T) {
	assert.Equal(t, 1, received(subscribe(t, NewPubSub(), pubsub.TopicRunQueue)))
}

func TestPublishWakesEverySubscriberOfTheTopic(t *testing.T) {
	p := NewPubSub()
	first, second := subscribe(t, p, pubsub.TopicRunQueue), subscribe(t, p, pubsub.TopicRunQueue)
	other := subscribe(t, p, pubsub.TopicEventInbox)
	received(first)
	received(second)
	received(other)

	require.NoError(t, p.Publish(t.Context(), pubsub.TopicRunQueue))

	assert.Equal(t, 1, received(first))
	assert.Equal(t, 1, received(second))
	assert.Zero(t, received(other))
}

func TestPublishMergesWakeUpsNobodyHasRead(t *testing.T) {
	p := NewPubSub()
	ch := subscribe(t, p, pubsub.TopicRunQueue)

	for range 3 {
		require.NoError(t, p.Publish(t.Context(), pubsub.TopicRunQueue))
	}

	assert.Equal(t, 1, received(ch))
}

func TestSubscribeEndsWithItsContext(t *testing.T) {
	p := NewPubSub()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := p.Subscribe(ctx, pubsub.TopicRunQueue)
	require.NoError(t, err)
	kept := subscribe(t, p, pubsub.TopicRunQueue)
	received(kept)

	cancel()

	require.Eventually(t, func() bool {
		p.mu.RLock()
		defer p.mu.RUnlock()

		return len(p.subscribers[pubsub.TopicRunQueue]) == 1
	}, time.Second, time.Millisecond)
	require.NoError(t, p.Publish(t.Context(), pubsub.TopicRunQueue))
	assert.Equal(t, 1, received(kept))
}
