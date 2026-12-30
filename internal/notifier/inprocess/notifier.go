package inprocess

import (
	"context"
	"slices"
	"sync"

	"github.com/runcoil/runcoil/internal/notifier"
)

var _ notifier.Notifier = (*Notifier)(nil)

type Notifier struct {
	mu          sync.RWMutex
	subscribers map[notifier.Topic][]chan struct{}
}

func NewNotifier() *Notifier {
	return &Notifier{subscribers: make(map[notifier.Topic][]chan struct{})}
}

func (n *Notifier) Notify(_ context.Context, topic notifier.Topic) error {
	n.mu.RLock()
	defer n.mu.RUnlock()

	for _, ch := range n.subscribers[topic] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}

	return nil
}

func (n *Notifier) Subscribe(ctx context.Context, topic notifier.Topic) (<-chan struct{}, error) {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.subscribers[topic] = append(n.subscribers[topic], ch)

	context.AfterFunc(ctx, func() {
		n.mu.Lock()
		defer n.mu.Unlock()

		n.subscribers[topic] = slices.DeleteFunc(n.subscribers[topic], func(c chan struct{}) bool { return c == ch })
	})

	return ch, nil
}

func (n *Notifier) Connected(context.Context) (bool, error) {
	return false, nil
}
