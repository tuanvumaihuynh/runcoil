package local

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/runcoil/runcoil/internal/store"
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
	assert.Equal(t, 1, received(NewNotifier().Subscribe(store.TopicRunQueue)))
}

func TestNotifyWakesEverySubscriberOfTheTopic(t *testing.T) {
	n := NewNotifier()
	first, second := n.Subscribe(store.TopicRunQueue), n.Subscribe(store.TopicRunQueue)
	other := n.Subscribe(store.TopicEventInbox)
	received(first)
	received(second)
	received(other)

	n.Notify(context.Background(), store.TopicRunQueue)

	assert.Equal(t, 1, received(first))
	assert.Equal(t, 1, received(second))
	assert.Zero(t, received(other))
}

func TestNotifyMergesWakeUpsNobodyHasRead(t *testing.T) {
	n := NewNotifier()
	ch := n.Subscribe(store.TopicRunQueue)

	for range 3 {
		n.Notify(context.Background(), store.TopicRunQueue)
	}

	assert.Equal(t, 1, received(ch))
}
