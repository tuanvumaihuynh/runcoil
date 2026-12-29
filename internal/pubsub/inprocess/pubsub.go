package inprocess

import (
	"sync"

	"github.com/runcoil/runcoil/internal/pubsub"
)

var _ pubsub.PubSub = (*PubSub)(nil)

// PubSub wakes the loops of its own process.
type PubSub struct {
	mu          sync.RWMutex
	subscribers map[pubsub.Topic][]chan struct{}
}

func NewPubSub() *PubSub {
	return &PubSub{subscribers: make(map[pubsub.Topic][]chan struct{})}
}

func (p *PubSub) Publish(topic pubsub.Topic) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	for _, ch := range p.subscribers[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (p *PubSub) Subscribe(topic pubsub.Topic) <-chan struct{} {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.subscribers[topic] = append(p.subscribers[topic], ch)

	return ch
}
