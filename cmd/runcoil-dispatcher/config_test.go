package main

import (
	"testing"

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
		{name: "dispatcher", modify: func(c *Config) { c.Dispatcher.ClaimInterval = 0 }, want: "dispatcher: claim interval must be greater than 0"},
		{name: "run", modify: func(c *Config) { c.Dispatcher.MaxLostAttempts = 101 }, want: "run: max lost attempts must be between 0 and 100"},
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
