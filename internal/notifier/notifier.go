package notifier

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/pflag"
)

const (
	BackendPostgres  = "postgres"
	BackendInProcess = "inprocess"
)

var backends = []string{BackendPostgres, BackendInProcess}

// Config chooses what carries the signals.
type Config struct {
	Backend string
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.StringVar(&c.Backend, "notifier.backend", BackendPostgres,
		"How servers wake each other for a new Run or Event: "+strings.Join(backends, ", ")+". With inprocess a server wakes only itself, and the others find the work when they next look.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if !slices.Contains(backends, c.Backend) {
		return fmt.Errorf("backend must be one of the following values: %s", strings.Join(backends, ", "))
	}

	return nil
}

type Topic string

const (
	TopicRunQueue   Topic = "run_queue"
	TopicEventInbox Topic = "event_inbox"
)

// Notifier is best effort: a signal can be lost, repeated or merged with others.
type Notifier interface {
	// Notify does not wait for subscribers, and sends the signal even when ctx is cancelled.
	Notify(ctx context.Context, topic Topic) error
	// Subscribe returns a channel that already holds one signal, and receives until ctx ends.
	Subscribe(ctx context.Context, topic Topic) (<-chan struct{}, error)
}

// Broadcaster carries signals between servers. A signal can be lost or repeated.
type Broadcaster interface {
	// Broadcast sends one signal for each topic, naming the server that sends them.
	Broadcast(ctx context.Context, sender string, topics []Topic) error
	// Listen receives until ctx ends or the connection is lost. It does not reconnect.
	Listen(ctx context.Context, params ListenParams) error
}

type ListenParams struct {
	Topics []Topic
	// Ready is called once signals of every topic arrive. Earlier ones may be lost.
	Ready func()
	// Receive must not block.
	Receive func(sender string, topic Topic)
}
