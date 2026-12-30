package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/api/httperr"
	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/health"
)

// The API gives an answer 10 seconds. apiTimeout bounds a whole request to it, upload and
// answer, and ends before writeTimeout, so that the error can still be written.
const (
	apiTimeout      = 12 * time.Second
	writeTimeout    = 15 * time.Second
	shutdownTimeout = writeTimeout
)

// Config is the configuration of a dashboard served apart from the API.
type Config struct {
	Port   int
	APIURL string
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.IntVar(&c.Port, "ui.port", 3000, "Port of the dashboard and the health checks.")
	fs.StringVar(&c.APIURL, "ui.api-url", "http://localhost:8080", "Address of runcoil-api, which gets the requests to /api.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}

	_, err := parseAPIURL(c.APIURL)

	return err
}

func parseAPIURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || *u != (url.URL{Scheme: u.Scheme, Host: u.Host}) {
		return nil, errors.New("api url must be http:// or https:// and a host, with nothing after it")
	}

	if port, err := strconv.Atoi(u.Port()); strings.HasSuffix(u.Host, ":") || u.Port() != "" && (err != nil || port < 1 || port > 65535) {
		return nil, errors.New("port of the api url must be between 1 and 65535")
	}

	return u, nil
}

// Service serves the dashboard on a port of its own, and passes the requests to /api on, so
// a browser sees one origin.
type Service struct {
	cfg    Config
	logger *slog.Logger
	files  http.Handler
	apiURL *url.URL

	apiTimeout time.Duration

	stopped  chan struct{}
	stopOnce sync.Once
}

// New creates the dashboard service.
func New(cfg Config, logger *slog.Logger) (*Service, error) {
	apiURL, err := parseAPIURL(cfg.APIURL)
	if err != nil {
		return nil, err
	}

	return &Service{
		cfg:    cfg,
		logger: logger,
		files:  Handler(),
		apiURL: apiURL,

		apiTimeout: apiTimeout,

		stopped: make(chan struct{}),
	}, nil
}

// Run serves until Stop is called or ctx ends.
func (s *Service) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", s.cfg.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	return s.serve(ctx, listener)
}

func (s *Service) serve(ctx context.Context, listener net.Listener) error {
	srv := &http.Server{
		Handler:           s.handler(),
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(listener)
	}()

	s.logger.InfoContext(ctx, "dashboard listening",
		slog.String("addr", listener.Addr().String()),
		slog.String("api_url", s.apiURL.String()),
	)

	select {
	case <-s.stopped:
	case <-ctx.Done():
	case err := <-served:
		return fmt.Errorf("serve http: %w", err)
	}

	s.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http: %w", errors.Join(err, srv.Close()))
	}

	return nil
}

// Stop ends Run. It is safe to call more than once, and before Run.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

func (s *Service) handler() http.Handler {
	mux := http.NewServeMux()
	health.Register(mux, s.logger, s.ready)
	mux.Handle("/api/", s.proxy())
	mux.Handle("/", s.files)

	return mux
}

// ready does not ask the API, whose restart would otherwise take the dashboard down too.
func (s *Service) ready(context.Context) error {
	select {
	case <-s.stopped:
		return errors.New("shutting down")
	default:
		return nil
	}
}

func (s *Service) proxy() http.Handler {
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSHandshakeTimeout: 3 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 32,
	}

	proxy := &httputil.ReverseProxy{
		Transport: transport,
		ErrorLog:  slog.NewLogLogger(s.logger.Handler(), slog.LevelWarn),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(s.apiURL)
			// The API compares the Origin of a write with the Host.
			r.Out.Host = r.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(r.Context().Err(), context.Canceled) {
				s.logger.WarnContext(r.Context(), "the api does not answer", slog.Any("error", err))
			}

			httperr.Write(w, http.StatusBadGateway, httperr.New(apperr.CodeInternal, "the API does not answer"))
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.apiTimeout)
		defer cancel()

		proxy.ServeHTTP(w, r.WithContext(ctx))
	})
}
