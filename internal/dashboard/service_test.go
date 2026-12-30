package dashboard

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestHandler(t *testing.T, apiURL string) http.Handler {
	t.Helper()

	s, err := New(Config{Port: 3000, APIURL: apiURL}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	s.files = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "files") })

	return s.handler()
}

func TestValidate(t *testing.T) {
	tests := []struct {
		apiURL string
		valid  bool
	}{
		{apiURL: "http://localhost:8080", valid: true},
		{apiURL: "https://api.internal", valid: true},
		{apiURL: ""},
		{apiURL: "localhost:8080"},
		{apiURL: "ftp://api"},
		{apiURL: "http://"},
		{apiURL: "http://api/v1"},
		{apiURL: "http://api?x=1"},
		{apiURL: "http://user:secret@api"},
	}
	for _, tt := range tests {
		t.Run(tt.apiURL, func(t *testing.T) {
			err := (&Config{Port: 3000, APIURL: tt.apiURL}).Validate()

			assert.Equal(t, tt.valid, err == nil, err)
		})
	}

	assert.EqualError(t, (&Config{APIURL: "http://api"}).Validate(), "port must be between 1 and 65535")
}

func TestRequestsToTheAPIArePassedOn(t *testing.T) {
	var got *http.Request
	var body string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "new"})
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "made")
	}))
	defer api.Close()

	req := httptest.NewRequest(http.MethodPost, "http://dash.example/api/v1/projects?a=1&b=%2F", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Origin", "http://dash.example")
	req.Header.Set("Cookie", "session=old")
	rec := httptest.NewRecorder()
	newTestHandler(t, api.URL).ServeHTTP(rec, req)

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "made", rec.Body.String())
	assert.Equal(t, "session=new", rec.Header().Get("Set-Cookie"))

	assert.Equal(t, http.MethodPost, got.Method)
	assert.Equal(t, "/api/v1/projects?a=1&b=%2F", got.URL.String())
	assert.Equal(t, "dash.example", got.Host)
	assert.Equal(t, "http://dash.example", got.Header.Get("Origin"))
	assert.Equal(t, "session=old", got.Header.Get("Cookie"))
	assert.JSONEq(t, `{"name":"x"}`, body)
}

func TestTheDashboardStaysUpWithoutTheAPI(t *testing.T) {
	api := httptest.NewServer(http.NotFoundHandler())
	api.Close()
	h := newTestHandler(t, api.URL)

	tests := []struct {
		path     string
		wantCode int
		wantBody string
	}{
		{path: "/api/v1/me", wantCode: http.StatusBadGateway, wantBody: `"message":"the API does not answer"`},
		{path: "/readyz", wantCode: http.StatusOK, wantBody: "ok"},
		{path: "/livez", wantCode: http.StatusOK, wantBody: "ok"},
		{path: "/projects/1", wantCode: http.StatusOK, wantBody: "files"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			assert.Equal(t, tt.wantCode, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantBody)
		})
	}
}

func TestNotReadyWhenStopped(t *testing.T) {
	s, err := New(Config{Port: 3000, APIURL: "http://localhost:8080"}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	s.Stop()

	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
