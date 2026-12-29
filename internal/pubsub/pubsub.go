package pubsub

import "context"

type Topic string

const (
	TopicRunQueue   Topic = "run_queue"
	TopicEventInbox Topic = "event_inbox"
)

// PubSub is best effort: a signal can be lost, repeated or merged with others.
type PubSub interface {
	// Publish never blocks, and sends the signal even when ctx is cancelled.
	Publish(ctx context.Context, topic Topic) error
	// Subscribe returns a channel that already holds one signal.
	Subscribe(topic Topic) <-chan struct{}
}
