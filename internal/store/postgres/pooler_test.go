package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/pkg/configutil"
)

func TestPoolerConfigDefaults(t *testing.T) {
	var cfg PoolerConfig
	require.NoError(t, configutil.Load("test", &cfg, nil, func(string) (string, bool) { return "", false }))

	assert.False(t, cfg.Enabled())
	assert.NoError(t, cfg.Validate())
}

func TestPoolerConfigValidate(t *testing.T) {
	tests := []struct {
		name string
		cfg  PoolerConfig
		want string
	}{
		{name: "port without a host", cfg: PoolerConfig{Port: 6433}, want: "pooler host is required when another pooler setting is set"},
		{name: "user without a host", cfg: PoolerConfig{Port: 6432, User: "app"}, want: "pooler host is required when another pooler setting is set"},
		{name: "password without a host", cfg: PoolerConfig{Port: 6432, Password: "secret"}, want: "pooler host is required when another pooler setting is set"},
		{name: "db without a host", cfg: PoolerConfig{Port: 6432, DB: "app"}, want: "pooler host is required when another pooler setting is set"},
		{name: "ssl mode without a host", cfg: PoolerConfig{Port: 6432, SSLMode: "require"}, want: "pooler host is required when another pooler setting is set"},
		{name: "port", cfg: PoolerConfig{Host: "pooler"}, want: "pooler port must be between 1 and 65535"},
		{name: "ssl mode", cfg: PoolerConfig{Host: "pooler", Port: 6432, SSLMode: "prefer"}, want: "pooler ssl mode must be one of the following values: disable, require, verify-full"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.EqualError(t, tt.cfg.Validate(), tt.want)
		})
	}
}

func TestPoolerTakesWhatItDoesNotSetFromTheDatabase(t *testing.T) {
	cfg := validConfig()
	cfg.User = "direct-user"
	cfg.Password = "direct-password"
	cfg.DB = "direct-db"
	cfg.SSLMode = "require"
	cfg.MaxConns = 7

	got, err := poolerPoolConfig(cfg, PoolerConfig{Host: "pooler", Port: 6432})

	require.NoError(t, err)
	assert.Equal(t, "pooler", got.ConnConfig.Host)
	assert.Equal(t, uint16(6432), got.ConnConfig.Port)
	assert.Equal(t, "direct-user", got.ConnConfig.User)
	assert.Equal(t, "direct-password", got.ConnConfig.Password)
	assert.Equal(t, "direct-db", got.ConnConfig.Database)
	assert.NotNil(t, got.ConnConfig.TLSConfig)
	assert.Equal(t, int32(7), got.MaxConns)
}

func TestPoolerSettingsWin(t *testing.T) {
	cfg := validConfig()
	cfg.SSLMode = "require"

	got, err := poolerPoolConfig(cfg, PoolerConfig{
		Host:     "pooler",
		Port:     6432,
		User:     "pooler-user",
		Password: "pooler-password",
		DB:       "pooler-db",
		SSLMode:  "disable",
	})

	require.NoError(t, err)
	assert.Equal(t, "pooler-user", got.ConnConfig.User)
	assert.Equal(t, "pooler-password", got.ConnConfig.Password)
	assert.Equal(t, "pooler-db", got.ConnConfig.Database)
	assert.Nil(t, got.ConnConfig.TLSConfig)
}

func TestWithConnConnectsDirectly(t *testing.T) {
	client := NewClient(lazyPool(t, 1), lazyPool(t, 2))

	_, err := client.Exec(t.Context(), "SELECT 1")
	require.ErrorContains(t, err, "127.0.0.1:1 ")

	err = client.WithConn(t.Context(), func(DB) error { return nil })
	require.ErrorContains(t, err, "127.0.0.1:2 ")
}

// lazyPool is a pool to a port where nothing listens. The error of a query names the port.
func lazyPool(t *testing.T, port int) *pgxpool.Pool {
	t.Helper()

	cfg := validConfig()
	cfg.Host = "127.0.0.1"
	cfg.Port = port

	pgConf, err := poolConfig(cfg)
	require.NoError(t, err)

	pool, err := pgxpool.NewWithConfig(t.Context(), pgConf)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return pool
}

func TestPoolerPreparesNoNamedStatement(t *testing.T) {
	got, err := poolerPoolConfig(validConfig(), PoolerConfig{Host: "pooler", Port: 6432})

	require.NoError(t, err)
	assert.Equal(t, pgx.QueryExecModeCacheDescribe, got.ConnConfig.DefaultQueryExecMode)
}
