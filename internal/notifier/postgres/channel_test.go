package postgres

import (
	"fmt"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/notifier"
)

func TestSendsOnThePoolAndListensDirectly(t *testing.T) {
	topics := []notifier.Topic{notifier.TopicRunQueue}
	n := NewNotifier(slog.New(slog.DiscardHandler), lazyPool(t, 1), lazyPool(t, 2))

	err := n.notifyChannels(t.Context(), "server-1", topics)
	require.ErrorContains(t, err, "127.0.0.1:1 ")

	err = n.listenToChannels(t.Context(), listenParams{topics: topics})
	require.ErrorContains(t, err, "127.0.0.1:2 ")
}

// lazyPool is a pool to a port where nothing listens. The error of a query names the port.
func lazyPool(t *testing.T, port int) *pgxpool.Pool {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), fmt.Sprintf("postgres://runcoil@127.0.0.1:%d/runcoil?sslmode=disable", port))
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return pool
}
