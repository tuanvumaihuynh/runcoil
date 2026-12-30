package health

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRegister(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		err      error
		wantCode int
		wantBody string
	}{
		{name: "live", path: "/livez", wantCode: http.StatusOK, wantBody: "ok"},
		{name: "live while not ready", path: "/livez", err: errors.New("down"), wantCode: http.StatusOK, wantBody: "ok"},
		{name: "ready", path: "/readyz", wantCode: http.StatusOK, wantBody: "ok"},
		{name: "not ready", path: "/readyz", err: errors.New("down"), wantCode: http.StatusServiceUnavailable, wantBody: "not ready"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			Register(mux, slog.New(slog.DiscardHandler), func(context.Context) error { return tt.err })

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Equal(t, tt.wantBody, rec.Body.String())
		})
	}
}
