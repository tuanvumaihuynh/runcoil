package store

// Topic names what a wake-up is about.
type Topic string

const (
	// TopicRunQueue: a Run was queued.
	TopicRunQueue Topic = "run_queue"
	// TopicEventInbox: an Event waits to be processed.
	TopicEventInbox Topic = "event_inbox"
)

// Notifier wakes loops that poll the database, so they find new work sooner. A wake-up can
// be lost, repeated or merged with others: the database stays the truth, and each loop also
// polls.
type Notifier interface {
	// Notify wakes the subscribers of topic. Call it only after the commit. It never blocks.
	Notify(topic Topic)
	// Subscribe returns a channel that receives after a Notify of topic, once at the start,
	// and whenever wake-ups may have been missed. Call it before any service runs.
	Subscribe(topic Topic) <-chan struct{}
}
