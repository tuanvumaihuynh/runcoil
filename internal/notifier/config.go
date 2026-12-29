package notifier

import (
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
