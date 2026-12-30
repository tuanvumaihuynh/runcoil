package health

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/pkg/healthutil"
)

func TestServiceServesUntilStop(t *testing.T) {
	var checkErr error
	checks := healthutil.New()
	checks.Add("part", func(context.Context) error { return checkErr })
	s := New(Config{}, slog.New(slog.DiscardHandler), checks)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- s.serve(t.Context(), listener) }()

	get := func(path string) int {
		res, err := http.Get("http://" + listener.Addr().String() + path)
		require.NoError(t, err)
		_, err = io.Copy(io.Discard, res.Body)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())

		return res.StatusCode
	}

	assert.Equal(t, http.StatusOK, get("/livez"))
	assert.Equal(t, http.StatusOK, get("/readyz"))

	checkErr = errors.New("down")
	assert.Equal(t, http.StatusServiceUnavailable, get("/readyz"))

	s.Stop()
	s.Stop()
	require.NoError(t, <-done)
}

func TestNotReadyWhenStoppedDuringTheChecks(t *testing.T) {
	tests := []struct {
		name string
		stop func(s *Service, cancel context.CancelFunc)
	}{
		{name: "stop", stop: func(s *Service, _ context.CancelFunc) { s.Stop() }},
		{name: "context", stop: func(_ *Service, cancel context.CancelFunc) { cancel() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checking, release := make(chan struct{}), make(chan struct{})
			checks := healthutil.New()
			checks.Add("part", func(context.Context) error {
				close(checking)
				<-release

				return nil
			})
			s := New(Config{}, slog.New(slog.DiscardHandler), checks)

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)
			go func() { done <- s.serve(ctx, listener) }()

			status := make(chan int, 1)
			go func() {
				res, err := http.Get("http://" + listener.Addr().String() + "/readyz")
				if err != nil {
					status <- 0
					return
				}

				_ = res.Body.Close()
				status <- res.StatusCode
			}()

			select {
			case <-checking:
			case code := <-status:
				require.Failf(t, "answered before the check ran", "status %d", code)
			}

			tt.stop(s, cancel)
			assert.Eventually(t, func() bool {
				conn, err := net.Dial("tcp", listener.Addr().String())
				if err == nil {
					_ = conn.Close()
				}

				return err != nil
			}, time.Second, time.Millisecond)
			close(release)

			assert.Equal(t, http.StatusServiceUnavailable, <-status)
			require.NoError(t, <-done)
		})
	}
}
