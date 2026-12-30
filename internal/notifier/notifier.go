package notifier

import "context"

type Topic string

const (
	TopicRunQueue   Topic = "run_queue"
	TopicEventInbox Topic = "event_inbox"
	TopicCancel     Topic = "cancel"
)

// Notifier is best effort: a signal can be lost, repeated or merged with others.
type Notifier interface {
	// Notify does not wait for subscribers, and sends the signal even when ctx is cancelled.
	Notify(ctx context.Context, topic Topic) error
	// Subscribe returns a channel that already holds one signal, and receives until ctx ends.
	Subscribe(ctx context.Context, topic Topic) (<-chan struct{}, error)
	// Connected reports whether the signals of other servers arrive.
	Connected(ctx context.Context) (bool, error)
}
