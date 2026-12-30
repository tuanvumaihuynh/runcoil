package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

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

type listenParams struct {
	topics []notifier.Topic
	// ready is called once signals of every topic arrive. Earlier ones may be lost.
	ready func()
	// receive must not block.
	receive func(sender string, topic notifier.Topic)
}

func (n *Notifier) notifyChannels(ctx context.Context, sender string, topics []notifier.Topic) error {
	channels := make([]string, len(topics))
	for i, topic := range topics {
		channels[i] = channelPrefix + string(topic)
	}

	if _, err := n.pool.Exec(ctx, `SELECT pg_notify(c, $1) FROM unnest($2::text[]) AS c`, sender, channels); err != nil {
		return fmt.Errorf("notify: %w", err)
	}

	return nil
}

// listenToChannels receives until ctx ends or its connection, which is outside the pool, is
// lost. It does not reconnect.
func (n *Notifier) listenToChannels(ctx context.Context, params listenParams) error {
	conn, err := n.connectToChannels(ctx, params.topics)
	if err != nil {
		return err
	}
	defer closeConn(ctx, conn)

	params.ready()

	for {
		signal, err := waitForNotification(ctx, conn, pingAfter)
		if err == nil {
			params.receive(signal.sender, signal.topic)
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

func (n *Notifier) connectToChannels(ctx context.Context, topics []notifier.Topic) (*pgx.Conn, error) {
	setupCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	conn, err := pgx.ConnectConfig(setupCtx, n.direct.Config().ConnConfig)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}

	if err := n.startListening(setupCtx, conn, topics); err != nil {
		closeConn(ctx, conn)
		return nil, err
	}

	return conn, nil
}

// startListening returns once conn has heard a signal sent through the pool. A connection
// pooler in transaction mode accepts LISTEN and then delivers nothing.
func (n *Notifier) startListening(ctx context.Context, conn *pgx.Conn, topics []notifier.Topic) error {
	for _, topic := range topics {
		if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channelPrefix + string(topic)}.Sanitize()); err != nil {
			return fmt.Errorf("listen to %s: %w", topic, err)
		}
	}

	probe := uuid.NewV7().String()
	if err := n.notifyChannels(ctx, probe, topics[:1]); err != nil {
		return fmt.Errorf("send a signal to itself: %w", err)
	}

	for {
		signal, err := waitForNotification(ctx, conn, connectTimeout)
		if err != nil {
			return fmt.Errorf("hear its own signal, which needs a direct connection or session pooling: %w", err)
		}

		if signal.sender == probe {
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
