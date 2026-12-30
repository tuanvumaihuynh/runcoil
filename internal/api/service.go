package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/api/gen"
	"github.com/runcoil/runcoil/internal/api/middleware"
	"github.com/runcoil/runcoil/internal/api/swagger"
	"github.com/runcoil/runcoil/internal/health"
	"github.com/runcoil/runcoil/internal/services"
	"github.com/runcoil/runcoil/openapi"
	"github.com/runcoil/runcoil/pkg/healthutil"
)

const (
	shutdownTimeout = 10 * time.Second

	sessionCookieName = "runcoil_session"
	maxBodyBytes      = 1 << 20
)

// Config is the configuration of the API server.
type Config struct {
	Port         int
	SecureCookie bool
	Swagger      bool
}

// RegisterFlags declares every key with its default and help text.
func (c *Config) RegisterFlags(fs *pflag.FlagSet) {
	fs.IntVar(&c.Port, "api.port", 8080, "Port of the API and the health checks.")
	fs.BoolVar(&c.SecureCookie, "api.secure-cookie", false, "Send the session cookie over HTTPS only. Turn it on when the dashboard is served over HTTPS.")
	fs.BoolVar(&c.Swagger, "api.swagger", false, "Serve the API docs with Swagger UI at /docs.")
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}

	return nil
}

// Service serves the dashboard API and the health checks of the process.
type Service struct {
	cfg            Config
	logger         *slog.Logger
	checks         *healthutil.Checks
	accountService services.AccountService
	userService    services.UserService
	projectService services.ProjectService
	apiKeyService  services.APIKeyService
	workerService  services.WorkerService
	runService     services.RunService
	taskService    services.TaskService
	// dashboardHandler serves every path outside the API.
	dashboardHandler http.Handler

	spec       *openapi3.T
	operations map[string]middleware.Operation

	stopped  chan struct{}
	stopOnce sync.Once
}

// New creates the API service. Its /readyz runs checks.
func New(
	cfg Config,
	logger *slog.Logger,
	checks *healthutil.Checks,
	accountService services.AccountService,
	userService services.UserService,
	projectService services.ProjectService,
	apiKeyService services.APIKeyService,
	workerService services.WorkerService,
	runService services.RunService,
	taskService services.TaskService,
	dashboardHandler http.Handler,
) (*Service, error) {
	spec, err := openapi3.NewLoader().LoadFromData(openapi.Spec)
	if err != nil {
		return nil, fmt.Errorf("load openapi spec: %w", err)
	}

	operations, err := middleware.Operations(spec)
	if err != nil {
		return nil, fmt.Errorf("read operations: %w", err)
	}

	return &Service{
		cfg:              cfg,
		logger:           logger,
		checks:           checks,
		accountService:   accountService,
		userService:      userService,
		projectService:   projectService,
		apiKeyService:    apiKeyService,
		workerService:    workerService,
		runService:       runService,
		taskService:      taskService,
		dashboardHandler: dashboardHandler,
		spec:             spec,
		operations:       operations,
		stopped:          make(chan struct{}),
	}, nil
}

// Run serves until Stop is called or ctx ends, then shuts the HTTP server down.
func (s *Service) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", s.cfg.Port))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	return s.serve(ctx, listener)
}

func (s *Service) serve(ctx context.Context, listener net.Listener) error {
	srv := s.newHTTPServer()

	served := make(chan error, 1)
	go func() {
		served <- srv.Serve(listener)
	}()

	s.logger.InfoContext(ctx, "api server listening", slog.String("addr", listener.Addr().String()))

	select {
	case <-s.stopped:
	case <-ctx.Done():
	case err := <-served:
		return fmt.Errorf("serve http: %w", err)
	}

	s.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http: %w", errors.Join(err, srv.Close()))
	}

	return nil
}

// Stop starts a graceful shutdown. It is safe to call more than once, and before Run.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
}

func (s *Service) newHTTPServer() *http.Server {
	mux := http.NewServeMux()
	health.Register(mux, s.logger, s.ready)
	mux.Handle("/api/", s.apiHandler())
	mux.Handle("/", s.dashboardHandler)

	if s.cfg.Swagger {
		swagger.Register(mux, openapi.Spec)
	} else {
		mux.Handle("/docs", http.NotFoundHandler())
		mux.Handle("/docs/", http.NotFoundHandler())
	}

	return &http.Server{
		Handler:           mux,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
}

func (s *Service) apiHandler() http.Handler {
	strict := gen.NewStrictHandlerWithOptions(
		s.newHandler(),
		// The last middleware wraps the others, so it runs first: CheckPermission, then
		// AuthorizeProject.
		[]gen.StrictMiddlewareFunc{
			middleware.AuthorizeProject(s.operations, s.accountService),
			middleware.CheckPermission(s.operations),
		},
		gen.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  s.handleRequestError,
			ResponseErrorHandlerFunc: s.handleResponseError,
		},
	)

	routes := gen.HandlerWithOptions(strict, gen.StdHTTPServerOptions{
		BaseURL:          "/api/v1",
		BaseRouter:       http.NewServeMux(),
		ErrorHandlerFunc: s.handleRequestError,
	})

	return middleware.Chain(routes,
		middleware.LogRequest(s.logger),
		middleware.Recover(),
		middleware.LimitBody(maxBodyBytes),
		middleware.CheckOrigin(),
		middleware.Authenticate(sessionCookieName, s.accountService, s.handleResponseError),
		middleware.ValidateRequest(s.spec, "/api/v1"),
	)
}

var _ gen.StrictServerInterface = (*handler)(nil)

type handler struct {
	*authHandler
	*projectHandler
	*userHandler
	*memberHandler
	*apiKeyHandler
	*workerHandler
	*runHandler
	*taskHandler
	*versionHandler
}

func (s *Service) newHandler() *handler {
	return &handler{
		authHandler:    newAuthHandler(s.accountService, s.cfg.SecureCookie),
		projectHandler: newProjectHandler(s.projectService),
		userHandler:    newUserHandler(s.userService),
		memberHandler:  newMemberHandler(s.projectService),
		apiKeyHandler:  newAPIKeyHandler(s.apiKeyService),
		workerHandler:  newWorkerHandler(s.workerService),
		runHandler:     newRunHandler(s.runService),
		taskHandler:    newTaskHandler(s.taskService),
		versionHandler: newVersionHandler(),
	}
}

func (s *Service) ready(ctx context.Context) error {
	select {
	case <-s.stopped:
		return errors.New("shutting down")
	default:
	}

	if err := s.checks.Ready(ctx); err != nil {
		return fmt.Errorf("checks: %w", err)
	}

	return nil
}
