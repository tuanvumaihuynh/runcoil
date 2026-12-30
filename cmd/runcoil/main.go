package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/api"
	"github.com/runcoil/runcoil/internal/build"
	"github.com/runcoil/runcoil/internal/dashboard"
	"github.com/runcoil/runcoil/internal/dispatcher"
	"github.com/runcoil/runcoil/internal/log"
	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
	notifierpostgres "github.com/runcoil/runcoil/internal/notifier/postgres"
	"github.com/runcoil/runcoil/internal/scheduler"
	"github.com/runcoil/runcoil/internal/services/account"
	"github.com/runcoil/runcoil/internal/services/apikey"
	"github.com/runcoil/runcoil/internal/services/event"
	"github.com/runcoil/runcoil/internal/services/partition"
	"github.com/runcoil/runcoil/internal/services/project"
	runservice "github.com/runcoil/runcoil/internal/services/run"
	"github.com/runcoil/runcoil/internal/services/seed"
	"github.com/runcoil/runcoil/internal/services/task"
	"github.com/runcoil/runcoil/internal/services/user"
	"github.com/runcoil/runcoil/internal/services/worker"
	"github.com/runcoil/runcoil/internal/store/postgres"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
	"github.com/runcoil/runcoil/pkg/configutil"
	"github.com/runcoil/runcoil/pkg/healthutil"
	"github.com/runcoil/runcoil/pkg/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error running application: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cfg Config
	loadErr := configutil.Load("runcoil", &cfg, os.Args[1:], os.LookupEnv)
	if errors.Is(loadErr, pflag.ErrHelp) {
		return nil
	}

	if err := errors.Join(loadErr, cfg.Validate()); err != nil {
		return fmt.Errorf("invalid config:\n%w", err)
	}

	logger := log.NewLogger(cfg.Log)

	direct, err := postgres.NewPgxPool(ctx, cfg.Postgres)
	if err != nil {
		return fmt.Errorf("new pgx pool: %w", err)
	}
	defer direct.Close()

	pool := direct
	if cfg.PostgresPooler.Enabled() {
		pool, err = postgres.NewPoolerPool(ctx, cfg.Postgres, cfg.PostgresPooler)
		if err != nil {
			return fmt.Errorf("new pooler pool: %w", err)
		}
		defer pool.Close()
	}

	if cfg.AutoMigrate {
		logger.InfoContext(ctx, "running migrations")

		if err := postgres.Migrate(direct); err != nil {
			return fmt.Errorf("run migrations: %w", err)
		}
	}

	db := postgres.NewClient(pool, direct)
	queries := gen.Queries{}

	manager := service.NewManager()

	var wakeups notifier.Notifier = inprocess.NewNotifier()
	if cfg.Notifier.Backend == notifier.BackendPostgres {
		pgNotifier := notifierpostgres.NewNotifier(logger, pool, direct)
		manager.Add(pgNotifier.Run, pgNotifier.Stop)
		wakeups = pgNotifier
	}

	store := postgres.NewStore(logger, db, queries, wakeups)

	seedService := seed.New(cfg.Seed, logger, store)
	if err := seedService.Seed(ctx); err != nil {
		return fmt.Errorf("seed: %w", err)
	}

	partitionService := partition.New(logger, store)
	if err := partitionService.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare partitions: %w", err)
	}

	cfg.Account.BootstrapAdminUsername = cfg.Seed.AdminUsername
	cfg.Account.BootstrapAdminPassword = cfg.Seed.AdminPassword
	accountService := account.New(cfg.Account, store, store, store)
	userService := user.New(store)
	projectService := project.New(store, store)
	apiKeyService := apikey.New(logger, store)
	workerService := worker.New(store)
	runService := runservice.New(cfg.Run, store)
	taskService := task.New(store)
	eventService := event.New(cfg.Run.IdempotencyWindow, store)

	cfg.Dispatcher.MaxLostAttempts = cfg.Scheduler.MaxLostAttempts
	dispatcherService := dispatcher.New(
		cfg.Dispatcher,
		logger,
		store,
		store,
		store,
		wakeups,
		apiKeyService,
		runService,
		eventService,
	)

	cfg.Scheduler.WorkerTTL = cfg.Dispatcher.WorkerTTL
	cfg.Scheduler.SessionMaxInactive = cfg.Account.SessionMaxInactive
	schedulerService := scheduler.New(cfg.Scheduler, logger, store, store, store, store, partitionService, wakeups)

	// The API serves the health checks of the whole process, so the probes call one port.
	checks := healthutil.New()
	checks.Add("postgres", pool.Ping)
	checks.Add("dispatcher", dispatcherService.Ready)
	checks.Add("scheduler", schedulerService.Ready)

	apiService, err := api.New(
		cfg.API,
		logger,
		checks,
		accountService,
		userService,
		projectService,
		apiKeyService,
		workerService,
		runService,
		taskService,
		dashboard.Handler(),
	)
	if err != nil {
		return fmt.Errorf("new api service: %w", err)
	}

	// The scheduler and the dispatcher stop first, so /readyz fails while the API still
	// answers it.
	manager.Add(apiService.Run, apiService.Stop)
	manager.Add(dispatcherService.Run, dispatcherService.Stop)
	manager.Add(schedulerService.Run, schedulerService.Stop)

	logger.InfoContext(ctx, "server is started",
		slog.String("version", build.Version),
		slog.String("commit", build.Commit),
	)

	if err := manager.Run(ctx); err != nil {
		return fmt.Errorf("run services: %w", err)
	}

	logger.InfoContext(ctx, "server is stopped")

	return nil
}
