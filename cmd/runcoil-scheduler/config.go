package main

import (
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/dispatcher"
	"github.com/runcoil/runcoil/internal/health"
	"github.com/runcoil/runcoil/internal/log"
	"github.com/runcoil/runcoil/internal/scheduler"
	"github.com/runcoil/runcoil/internal/services/account"
	runservice "github.com/runcoil/runcoil/internal/services/run"
	"github.com/runcoil/runcoil/internal/store/postgres"
)

// Config is the configuration of the scheduler.
type Config struct {
	Log            log.Config
	Postgres       postgres.Config
	PostgresPooler postgres.PoolerConfig
	Health         health.Config
	Scheduler      scheduler.Config
	Run            runservice.Config
}

// RegisterFlags registers the flags of every section.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	c.Log.RegisterFlags(fs)
	c.Postgres.RegisterFlags(fs)
	c.PostgresPooler.RegisterFlags(fs)
	c.Health.RegisterFlags(fs)
	c.Scheduler.RegisterFlags(fs)
	c.Run.RegisterFlags(fs)
	dispatcher.RegisterWorkerTTL(fs, &c.Scheduler.WorkerTTL)
	account.RegisterSessionMaxInactive(fs, &c.Scheduler.SessionMaxInactive)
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

	if err := c.Scheduler.Validate(); err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}

	if err := c.Run.Validate(); err != nil {
		return fmt.Errorf("idempotency: %w", err)
	}

	if c.Scheduler.WorkerTTL <= 0 {
		return errors.New("dispatcher: worker ttl must be greater than 0")
	}

	if err := account.ValidateSessionMaxInactive(c.Scheduler.SessionMaxInactive); err != nil {
		return fmt.Errorf("account: %w", err)
	}

	if c.Scheduler.RetentionMaxAge < c.Run.IdempotencyWindow {
		return errors.New("retention: max age must be at least idempotency.window")
	}

	return nil
}
