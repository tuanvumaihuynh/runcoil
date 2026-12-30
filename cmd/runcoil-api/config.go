package main

import (
	"fmt"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/api"
	"github.com/runcoil/runcoil/internal/log"
	"github.com/runcoil/runcoil/internal/services/account"
	runservice "github.com/runcoil/runcoil/internal/services/run"
	"github.com/runcoil/runcoil/internal/services/seed"
	"github.com/runcoil/runcoil/internal/store/postgres"
)

// Config is the configuration of the API.
type Config struct {
	Log            log.Config
	Postgres       postgres.Config
	PostgresPooler postgres.PoolerConfig
	API            api.Config
	Seed           seed.Config
	Account        account.Config
	Run            runservice.Config
}

// RegisterFlags registers the flags of every section.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	c.Log.RegisterFlags(fs)
	c.Postgres.RegisterFlags(fs)
	c.PostgresPooler.RegisterFlags(fs)
	c.API.RegisterFlags(fs)
	c.Seed.RegisterFlags(fs)
	c.Account.RegisterFlags(fs)
	c.Run.RegisterFlags(fs)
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

	if err := c.API.Validate(); err != nil {
		return fmt.Errorf("api: %w", err)
	}

	if err := c.Seed.Validate(); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}

	if err := c.Account.Validate(); err != nil {
		return fmt.Errorf("account: %w", err)
	}

	if err := c.Run.Validate(); err != nil {
		return fmt.Errorf("idempotency: %w", err)
	}

	return nil
}
