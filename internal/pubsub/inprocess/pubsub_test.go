package inprocess

import (
	"testing"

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

func TestSubscribeWakesOnceAtTheStart(t *testing.T) {
	assert.Equal(t, 1, received(NewPubSub().Subscribe(pubsub.TopicRunQueue)))
}

func TestPublishWakesEverySubscriberOfTheTopic(t *testing.T) {
	p := NewPubSub()
	first, second := p.Subscribe(pubsub.TopicRunQueue), p.Subscribe(pubsub.TopicRunQueue)
	other := p.Subscribe(pubsub.TopicEventInbox)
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
	ch := p.Subscribe(pubsub.TopicRunQueue)

	for range 3 {
		require.NoError(t, p.Publish(t.Context(), pubsub.TopicRunQueue))
	}

	assert.Equal(t, 1, received(ch))
}
