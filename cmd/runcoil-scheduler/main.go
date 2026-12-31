package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/build"
	"github.com/runcoil/runcoil/internal/health"
	"github.com/runcoil/runcoil/internal/log"
	notifierpostgres "github.com/runcoil/runcoil/internal/notifier/postgres"
	"github.com/runcoil/runcoil/internal/scheduler"
	"github.com/runcoil/runcoil/internal/services/partition"
	"github.com/runcoil/runcoil/internal/store/postgres"
	"github.com/runcoil/runcoil/internal/store/postgres/gen"
	"github.com/runcoil/runcoil/pkg/configutil"
	"github.com/runcoil/runcoil/pkg/healthutil"
	"github.com/runcoil/runcoil/pkg/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error running scheduler: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cfg Config
	loadErr := configutil.Load("runcoil-scheduler", &cfg, os.Args[1:], os.LookupEnv)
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

	partitionService := partition.New(logger, store)
	if err := partitionService.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare partitions: %w", err)
	}

	schedulerService := scheduler.New(cfg.Scheduler, logger, store, store, store, store, partitionService, notifierService)

	checks := healthutil.New()
	checks.Add("postgres", pools.Main.Ping)
	checks.Add("scheduler", schedulerService.Ready)

	manager := service.NewManager(notifierService, health.New(cfg.Health, logger, checks), schedulerService)

	logger.InfoContext(ctx, "scheduler is started",
		slog.String("version", build.Version),
		slog.String("commit", build.Commit),
	)

	if err := manager.Run(ctx); err != nil {
		return fmt.Errorf("run services: %w", err)
	}

	logger.InfoContext(ctx, "scheduler is stopped")

	return nil
}
