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
		{name: "api", modify: func(c *Config) { c.API.Port = 0 }, want: "api: port must be between 1 and 65535"},
		{name: "bootstrap", modify: func(c *Config) { c.Seed.AdminPassword = "" }, want: "bootstrap: admin password must not be empty"},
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
