package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/configtest"
	"github.com/runcoil/runcoil/pkg/configutil"
)

func TestDefaultsAreValid(t *testing.T) {
	cfg := configtest.Defaults[Config](t)

	assert.NoError(t, cfg.Validate())
}

func TestValidateNamesTheSection(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		want   string
	}{
		{name: "log", modify: func(c *Config) { c.Log.Format = "xml" }, want: "log: format must be text or json"},
		{name: "postgres", modify: func(c *Config) { c.Postgres.Port = 0 }, want: "postgres: port must be between 1 and 65535"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := configtest.Defaults[Config](t)
			tt.modify(&cfg)

			assert.EqualError(t, cfg.Validate(), tt.want)
		})
	}
}

func TestLoadReportsEveryBadValue(t *testing.T) {
	var cfg Config
	err := configutil.Load("test", &cfg, nil, func(key string) (string, bool) {
		v, ok := map[string]string{"POSTGRES_PORT": "tcp://x", "LOG_LEVEL": "loud"}[key]
		return v, ok
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "POSTGRES_PORT: postgres.port")
	assert.Contains(t, err.Error(), "LOG_LEVEL: log.level")
}

func TestExamplesHoldTheDefaults(t *testing.T) {
	configtest.CheckExamples[Config](t)
}
