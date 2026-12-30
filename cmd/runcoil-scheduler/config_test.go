package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/runcoil/runcoil/internal/configtest"
)

func TestValidateNamesTheSection(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		want   string
	}{
		{name: "defaults", modify: func(*Config) {}},
		{name: "health", modify: func(c *Config) { c.Health.Port = 0 }, want: "health: port must be between 1 and 65535"},
		{name: "worker ttl", modify: func(c *Config) { c.Scheduler.WorkerTTL = 0 }, want: "dispatcher: worker ttl must be greater than 0"},
		{name: "session", modify: func(c *Config) { c.Scheduler.SessionMaxInactive = 0 }, want: "account: max inactive must be at least 5m"},
		{name: "retention", modify: func(c *Config) { c.Run.IdempotencyWindow = 60 * 24 * time.Hour }, want: "retention: max age must be at least idempotency.window"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := configtest.Defaults[Config](t)
			tt.modify(&cfg)

			err := cfg.Validate()
			if tt.want == "" {
				assert.NoError(t, err)
				return
			}

			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestExamplesHoldTheDefaults(t *testing.T) {
	configtest.CheckExamples[Config](t)
}
