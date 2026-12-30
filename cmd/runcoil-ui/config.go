package main

import (
	"fmt"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/dashboard"
	"github.com/runcoil/runcoil/internal/log"
)

// Config is the configuration of the dashboard.
type Config struct {
	Log log.Config
	UI  dashboard.Config
}

// RegisterFlags registers the flags of every section.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	c.Log.RegisterFlags(fs)
	c.UI.RegisterFlags(fs)
}

// Validate checks every section of the configuration.
func (c *Config) Validate() error {
	if err := c.Log.Validate(); err != nil {
		return fmt.Errorf("log: %w", err)
	}

	if err := c.UI.Validate(); err != nil {
		return fmt.Errorf("ui: %w", err)
	}

	return nil
}
