package health

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/pkg/healthutil"
)

// shutdownTimeout is longer than the 5 seconds that Shutdown gives a connection with no
// request yet.
const shutdownTimeout = 10 * time.Second

// Config is the configuration of the health checks of a process that serves no API.
type Config struct {
	Port int
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.IntVar(&c.Port, "health.port", 8081, "Port of the health checks, /livez and /readyz.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}

	return nil
}

// Service serves the health checks on a port of their own.
type Service struct {
	cfg    Config
	logger *slog.Logger
	checks *healthutil.Checks

	stopped  chan struct{}
	stopOnce sync.Once
}

// New creates the health service. Its /readyz runs checks.
func New(cfg Config, logger *slog.Logger, checks *healthutil.Checks) *Service {
	return &Service{cfg: cfg, logger: logger, checks: checks, stopped: make(chan struct{})}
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
	mux := http.NewServeMux()
	Register(mux, s.logger, s.ready)

	srv := &http.Server{
		Handler:           mux,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(listener)
	}()

	s.logger.InfoContext(ctx, "health checks listening", slog.String("addr", listener.Addr().String()))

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

// ready looks at stopped last, since a stop can come while the checks run.
func (s *Service) ready(ctx context.Context) error {
	if err := s.checks.Ready(ctx); err != nil {
		return err
	}

	select {
	case <-s.stopped:
		return errors.New("shutting down")
	default:
		return nil
	}
}

// Stop ends Run. It is safe to call more than once, and before Run.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}
