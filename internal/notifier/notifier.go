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
