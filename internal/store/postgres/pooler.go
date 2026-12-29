package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/pflag"
)

const defaultPoolerPort = 6432

// PoolerConfig is the address of a pooler in transaction mode. An empty host means none.
type PoolerConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	DB       string
	SSLMode  string
}

// RegisterFlags declares every key with its default and help text.
func (c *PoolerConfig) RegisterFlags(fs *pflag.FlagSet) {
	fs.StringVar(&c.Host, "postgres.pooler-host", "", "Host of a pooler in transaction mode, such as PgBouncer. Empty for none.")
	fs.IntVar(&c.Port, "postgres.pooler-port", defaultPoolerPort, "Port of the pooler.")
	fs.StringVar(&c.User, "postgres.pooler-user", "", "User at the pooler. Empty for postgres.user.")
	fs.StringVar(&c.Password, "postgres.pooler-password", "", "Password at the pooler. Empty for postgres.password.")
	fs.StringVar(&c.DB, "postgres.pooler-db", "", "Name of the database at the pooler. Empty for postgres.db.")
	fs.StringVar(&c.SSLMode, "postgres.pooler-ssl-mode", "", "TLS mode to the pooler: "+strings.Join(sslModes, ", ")+". Empty for postgres.ssl-mode.")
}

// Validate checks the configuration.
func (c *PoolerConfig) Validate() error {
	if !c.Enabled() {
		if c.Port != defaultPoolerPort || c.User != "" || c.Password != "" || c.DB != "" || c.SSLMode != "" {
			return errors.New("pooler host is required when another pooler setting is set")
		}

		return nil
	}

	if c.Port < 1 || c.Port > 65535 {
		return errors.New("pooler port must be between 1 and 65535")
	}

	if c.SSLMode != "" && !slices.Contains(sslModes, c.SSLMode) {
		return fmt.Errorf("pooler ssl mode must be one of the following values: %s", strings.Join(sslModes, ", "))
	}

	return nil
}

// Enabled reports whether there is a pooler.
func (c *PoolerConfig) Enabled() bool {
	return c.Host != ""
}

// NewPoolerPool creates a pool of connections to the pooler and checks that it answers.
// What needs a session, such as LISTEN, SET or a session lock, does not work on it.
func NewPoolerPool(ctx context.Context, cfg Config, pooler PoolerConfig) (*pgxpool.Pool, error) {
	pgConf, err := poolerPoolConfig(cfg, pooler)
	if err != nil {
		return nil, err
	}

	return newPool(ctx, pgConf)
}

func poolerPoolConfig(cfg Config, pooler PoolerConfig) (*pgxpool.Config, error) {
	pgConf, err := poolConfig(Config{
		Host:     pooler.Host,
		Port:     pooler.Port,
		User:     cmp.Or(pooler.User, cfg.User),
		Password: cmp.Or(pooler.Password, cfg.Password),
		DB:       cmp.Or(pooler.DB, cfg.DB),
		SSLMode:  cmp.Or(pooler.SSLMode, cfg.SSLMode),
		MaxConns: cfg.MaxConns,
	})
	if err != nil {
		return nil, err
	}

	// PgBouncer keeps the name of a statement that failed to prepare, and refuses it from
	// then on. This mode prepares no named statement.
	pgConf.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe

	return pgConf, nil
}
