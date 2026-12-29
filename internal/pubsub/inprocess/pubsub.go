package inprocess

import (
	"context"
	"sync"

	"github.com/runcoil/runcoil/internal/pubsub"
)

var _ pubsub.PubSub = (*PubSub)(nil)

type PubSub struct {
	mu          sync.RWMutex
	subscribers map[pubsub.Topic][]chan struct{}
}

func NewPubSub() *PubSub {
	return &PubSub{subscribers: make(map[pubsub.Topic][]chan struct{})}
}

func (p *PubSub) Publish(_ context.Context, topic pubsub.Topic) error {
	p.mu.RLock()
	defer p.mu.RUnlock()

	for _, ch := range p.subscribers[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}

	return nil
}

func (p *PubSub) Subscribe(topic pubsub.Topic) <-chan struct{} {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.subscribers[topic] = append(p.subscribers[topic], ch)

	return ch
}
