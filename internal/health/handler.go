package health

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const readyTimeout = 2 * time.Second

// Register adds /livez and /readyz to mux. /livez answers while the process serves, and
// /readyz fails while ready returns an error.
func Register(mux *http.ServeMux, logger *slog.Logger, ready func(ctx context.Context) error) {
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		write(w, http.StatusOK, "ok")
	})

	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()

		if err := ready(ctx); err != nil {
			logger.WarnContext(ctx, "readiness check failed", slog.Any("error", err))
			write(w, http.StatusServiceUnavailable, "not ready")

			return
		}

		write(w, http.StatusOK, "ok")
	})
}

func write(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
