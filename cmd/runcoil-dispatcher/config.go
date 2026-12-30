package main

import (
	"fmt"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/dispatcher"
	"github.com/runcoil/runcoil/internal/health"
	"github.com/runcoil/runcoil/internal/log"
	"github.com/runcoil/runcoil/internal/scheduler"
	runservice "github.com/runcoil/runcoil/internal/services/run"
	"github.com/runcoil/runcoil/internal/store/postgres"
)

// Config is the configuration of the dispatcher.
type Config struct {
	Log            log.Config
	Postgres       postgres.Config
	PostgresPooler postgres.PoolerConfig
	Health         health.Config
	Dispatcher     dispatcher.Config
	Run            runservice.Config
}

// RegisterFlags registers the flags of every section.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	c.Log.RegisterFlags(fs)
	c.Postgres.RegisterFlags(fs)
	c.PostgresPooler.RegisterFlags(fs)
	c.Health.RegisterFlags(fs)
	c.Dispatcher.RegisterFlags(fs)
	c.Run.RegisterFlags(fs)
	scheduler.RegisterMaxLostAttempts(fs, &c.Dispatcher.MaxLostAttempts)
}

// Validate checks every section of the configuration.
func (c *Config) Validate() error {
	if err := c.Log.Validate(); err != nil {
		return fmt.Errorf("log: %w", err)
	}

	if err := c.Postgres.Validate(); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	if err := c.PostgresPooler.Validate(); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	if err := c.Health.Validate(); err != nil {
		return fmt.Errorf("health: %w", err)
	}

	if err := c.Dispatcher.Validate(); err != nil {
		return fmt.Errorf("dispatcher: %w", err)
	}

	if err := c.Run.Validate(); err != nil {
		return fmt.Errorf("idempotency: %w", err)
	}

	if err := scheduler.ValidateMaxLostAttempts(c.Dispatcher.MaxLostAttempts); err != nil {
		return fmt.Errorf("run: %w", err)
	}

	return nil
}
