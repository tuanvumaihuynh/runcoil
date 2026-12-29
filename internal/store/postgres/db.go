package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB is what the stores need from the database: statements, and transactions
// that run a function atomically.
type DB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row

	// WithTx runs txFunc in a transaction. It commits when txFunc returns nil
	// and rolls back otherwise. Inside txFunc, WithTx reuses the transaction.
	WithTx(ctx context.Context, txFunc func(DB) error) error

	// WithConn runs connFunc on one connection, for session settings and session locks.
	// The connection is closed after connFunc, so they never go back to the pool. Inside
	// a transaction, WithConn reuses the transaction.
	WithConn(ctx context.Context, connFunc func(DB) error) error
}

var _ DB = (*Client)(nil)

// Client is a DB backed by a connection pool.
type Client struct {
	*pgxpool.Pool
	direct *pgxpool.Pool
}

// txWrapper is a DB inside a transaction. A nested WithTx joins the transaction.
type txWrapper struct {
	pgx.Tx
}

// NewClient wraps pool, and direct for what needs a session. Without a pooler they are the
// same.
func NewClient(pool, direct *pgxpool.Pool) *Client {
	return &Client{Pool: pool, direct: direct}
}

// WithTx runs txFunc in a new transaction.
func (c *Client) WithTx(ctx context.Context, txFunc func(DB) error) error {
	return runTx(ctx, c.Begin, txFunc)
}

// runTx begins a transaction with begin, runs txFunc in it, and commits when txFunc
// returns nil or rolls back otherwise.
func runTx(ctx context.Context, begin func(context.Context) (pgx.Tx, error), txFunc func(DB) error) (err error) {
	tx, err := begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if err != nil {
			rbErr := tx.Rollback(ctx)
			if !errors.Is(rbErr, pgx.ErrTxClosed) {
				err = errors.Join(err, rbErr)
			}
		}
	}()

	if err = txFunc(&txWrapper{Tx: tx}); err != nil {
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func (t *txWrapper) WithTx(_ context.Context, txFunc func(DB) error) error {
	return txFunc(t)
}

func (t *txWrapper) WithConn(_ context.Context, connFunc func(DB) error) error {
	return connFunc(t)
}

// WithConn takes a connection out of the direct pool for connFunc and closes it after.
func (c *Client) WithConn(ctx context.Context, connFunc func(DB) error) error {
	pooled, err := c.direct.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}

	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	return connFunc(&connWrapper{Conn: conn})
}

// connWrapper is a DB on one connection, outside the pool.
type connWrapper struct {
	*pgx.Conn
}

func (c *connWrapper) WithTx(ctx context.Context, txFunc func(DB) error) error {
	return runTx(ctx, c.Begin, txFunc)
}

func (c *connWrapper) WithConn(_ context.Context, connFunc func(DB) error) error {
	return connFunc(c)
}

// isNoRowsError reports whether err is pgx's "no rows" error.
func isNoRowsError(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

const uniqueViolationCode = "23505"

// uniqueViolation returns the constraint that err violates, when err is a unique violation.
func uniqueViolation(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode {
		return pgErr.ConstraintName, true
	}

	return "", false
}
