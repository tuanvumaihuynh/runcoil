// Package pubsub wakes loops when there is new work for them in the database.
package pubsub

// Topic names what a wake-up is about.
type Topic string

const (
	// TopicRunQueue: a Run was queued.
	TopicRunQueue Topic = "run_queue"
	// TopicEventInbox: an Event waits to be processed.
	TopicEventInbox Topic = "event_inbox"
)

// PubSub wakes loops that poll the database, so they find new work sooner. It carries no
// data, and a wake-up can be lost, repeated or merged with others: the database stays the
// truth, and each loop also polls.
type PubSub interface {
	// Publish wakes the subscribers of topic. Call it only after the commit. It never blocks.
	Publish(topic Topic)
	// Subscribe returns a channel that receives after a Publish of topic, once at the start,
	// and whenever wake-ups may have been missed. Call it before any service runs.
	Subscribe(topic Topic) <-chan struct{}
}
