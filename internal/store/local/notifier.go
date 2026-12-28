package local

import (
	"context"
	"sync"

	"github.com/runcoil/runcoil/internal/store"
)

var _ store.Notifier = (*Notifier)(nil)

// Notifier wakes the loops of its own process.
type Notifier struct {
	mu          sync.RWMutex
	subscribers map[store.Topic][]chan struct{}
}

func NewNotifier() *Notifier {
	return &Notifier{subscribers: make(map[store.Topic][]chan struct{})}
}

func (n *Notifier) Notify(_ context.Context, topic store.Topic) {
	n.mu.RLock()
	defer n.mu.RUnlock()

	for _, ch := range n.subscribers[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (n *Notifier) Subscribe(topic store.Topic) <-chan struct{} {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.subscribers[topic] = append(n.subscribers[topic], ch)

	return ch
}
