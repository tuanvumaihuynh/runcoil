package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Pools are the connections of a process. Direct is for what needs a session, and Main for
// every other query. They are the same pool when there is no pooler.
type Pools struct {
	Main   *pgxpool.Pool
	Direct *pgxpool.Pool
}

// NewPools connects to PostgreSQL, and to the pooler if there is one.
func NewPools(ctx context.Context, cfg Config, pooler PoolerConfig) (Pools, error) {
	direct, err := NewPgxPool(ctx, cfg)
	if err != nil {
		return Pools{}, fmt.Errorf("new pgx pool: %w", err)
	}

	if !pooler.Enabled() {
		return Pools{Main: direct, Direct: direct}, nil
	}

	main, err := NewPoolerPool(ctx, cfg, pooler)
	if err != nil {
		direct.Close()
		return Pools{}, fmt.Errorf("new pooler pool: %w", err)
	}

	return Pools{Main: main, Direct: direct}, nil
}

// Close closes both pools.
func (p Pools) Close() {
	p.Main.Close()
	p.Direct.Close()
}
