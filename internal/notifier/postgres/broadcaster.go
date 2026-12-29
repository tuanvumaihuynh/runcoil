package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/runcoil/runcoil/internal/notifier"
)

const (
	channelPrefix = "runcoil_"

	// connectTimeout bounds connecting and hearing the first signal, and also the answer to
	// a ping.
	connectTimeout = 5 * time.Second
	// pingAfter is how long the connection may stay silent before a ping checks it.
	pingAfter = 15 * time.Second
)

var _ notifier.Broadcaster = (*Broadcaster)(nil)

// Broadcaster sends signals with NOTIFY, on a channel for each topic whose payload is the
// sender.
type Broadcaster struct {
	pool *pgxpool.Pool
}

func NewBroadcaster(pool *pgxpool.Pool) *Broadcaster {
	return &Broadcaster{pool: pool}
}

func (b *Broadcaster) Broadcast(ctx context.Context, sender string, topics []notifier.Topic) error {
	channels := make([]string, len(topics))
	for i, topic := range topics {
		channels[i] = channelPrefix + string(topic)
	}

	if _, err := b.pool.Exec(ctx, `SELECT pg_notify(c, $1) FROM unnest($2::text[]) AS c`, sender, channels); err != nil {
		return fmt.Errorf("notify: %w", err)
	}

	return nil
}

// Listen uses a connection outside the pool.
func (b *Broadcaster) Listen(ctx context.Context, params notifier.ListenParams) error {
	conn, err := b.connect(ctx, params.Topics)
	if err != nil {
		return err
	}
	defer closeConn(ctx, conn)

	params.Ready()

	for {
		n, err := waitForNotification(ctx, conn, pingAfter)
		if err == nil {
			params.Receive(n.sender, n.topic)
			continue
		}

		if ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
			return err
		}

		if err := ping(ctx, conn); err != nil {
			return err
		}
	}
}

func (b *Broadcaster) connect(ctx context.Context, topics []notifier.Topic) (*pgx.Conn, error) {
	setupCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	conn, err := pgx.ConnectConfig(setupCtx, b.pool.Config().ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}

	if err := b.listen(setupCtx, conn, topics); err != nil {
		closeConn(ctx, conn)
		return nil, err
	}

	return conn, nil
}

// listen returns once conn has heard a signal sent through the pool. A connection pooler in
// transaction mode accepts LISTEN and then delivers nothing.
func (b *Broadcaster) listen(ctx context.Context, conn *pgx.Conn, topics []notifier.Topic) error {
	for _, topic := range topics {
		if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channelPrefix + string(topic)}.Sanitize()); err != nil {
			return fmt.Errorf("listen to %s: %w", topic, err)
		}
	}

	probe := uuid.NewV7().String()
	if err := b.Broadcast(ctx, probe, topics[:1]); err != nil {
		return fmt.Errorf("send a signal to itself: %w", err)
	}

	for {
		n, err := waitForNotification(ctx, conn, connectTimeout)
		if err != nil {
			return fmt.Errorf("hear its own signal, which needs a direct connection or session pooling: %w", err)
		}

		if n.sender == probe {
			return nil
		}
	}
}

type notification struct {
	sender string
	topic  notifier.Topic
}

func waitForNotification(ctx context.Context, conn *pgx.Conn, timeout time.Duration) (notification, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	n, err := conn.WaitForNotification(ctx)
	if err != nil {
		return notification{}, fmt.Errorf("wait for notification: %w", err)
	}

	return notification{
		sender: n.Payload,
		topic:  notifier.Topic(strings.TrimPrefix(n.Channel, channelPrefix)),
	}, nil
}

func ping(ctx context.Context, conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	if err := conn.Ping(ctx); err != nil {
		return fmt.Errorf("ping: %w", err)
	}

	return nil
}

func closeConn(ctx context.Context, conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()

	_ = conn.Close(ctx)
}
