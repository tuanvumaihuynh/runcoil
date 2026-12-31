package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/build"
	"github.com/runcoil/runcoil/internal/dispatcher"
	"github.com/runcoil/runcoil/internal/health"
	"github.com/runcoil/runcoil/internal/log"
	notifierpostgres "github.com/runcoil/runcoil/internal/notifier/postgres"
	"github.com/runcoil/runcoil/internal/services/apikey"
	"github.com/runcoil/runcoil/internal/services/event"
	"github.com/runcoil/runcoil/internal/services/partition"
	runservice "github.com/runcoil/runcoil/internal/services/run"
	"github.com/runcoil/runcoil/internal/store/postgres"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
	"github.com/runcoil/runcoil/pkg/configutil"
	"github.com/runcoil/runcoil/pkg/healthutil"
	"github.com/runcoil/runcoil/pkg/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error running dispatcher: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cfg Config
	loadErr := configutil.Load("runcoil-dispatcher", &cfg, os.Args[1:], os.LookupEnv)
	if errors.Is(loadErr, pflag.ErrHelp) {
		return nil
	}

	if err := errors.Join(loadErr, cfg.Validate()); err != nil {
		return fmt.Errorf("invalid config:\n%w", err)
	}

	logger := log.NewLogger(cfg.Log)

	pools, err := postgres.NewPools(ctx, cfg.Postgres, cfg.PostgresPooler)
	if err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}
	defer pools.Close()

	notifierService := notifierpostgres.NewNotifier(logger, pools.Main, pools.Direct)
	store := postgres.NewStore(logger, postgres.NewClient(pools.Main, pools.Direct), gen.Queries{}, notifierService)

	if err := partition.New(logger, store).Prepare(ctx); err != nil {
		return fmt.Errorf("prepare partitions: %w", err)
	}

	cfg.Dispatcher.MaxConns = int(cfg.Postgres.MaxConns)
	dispatcherService := dispatcher.New(
		cfg.Dispatcher,
		logger,
		store,
		store,
		store,
		notifierService,
		apikey.New(logger, store),
		runservice.New(cfg.Run, store),
		event.New(cfg.Run.IdempotencyWindow, store),
	)

	checks := healthutil.New()
	checks.Add("postgres", pools.Main.Ping)
	checks.Add("dispatcher", dispatcherService.Ready)

	manager := service.NewManager(notifierService, health.New(cfg.Health, logger, checks), dispatcherService)

	logger.InfoContext(ctx, "dispatcher is started",
		slog.String("version", build.Version),
		slog.String("commit", build.Commit),
	)

	if err := manager.Run(ctx); err != nil {
		return fmt.Errorf("run services: %w", err)
	}

	logger.InfoContext(ctx, "dispatcher is stopped")

	return nil
}
