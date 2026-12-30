package health

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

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
	checks := healthutil.New()
	s := New(Config{}, slog.New(slog.DiscardHandler), checks)
	checks.Add("part", func(context.Context) error {
		s.Stop()
		return nil
	})

	mux := http.NewServeMux()
	Register(mux, s.logger, s.ready)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
