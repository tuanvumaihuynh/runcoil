package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/api"
	"github.com/runcoil/runcoil/internal/build"
	"github.com/runcoil/runcoil/internal/log"
	notifierpostgres "github.com/runcoil/runcoil/internal/notifier/postgres"
	"github.com/runcoil/runcoil/internal/services/account"
	"github.com/runcoil/runcoil/internal/services/apikey"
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
		fmt.Fprintf(os.Stderr, "error running api: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cfg Config
	loadErr := configutil.Load("runcoil-api", &cfg, os.Args[1:], os.LookupEnv)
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

	seedService := seed.New(cfg.Seed, logger, store)
	if err := seedService.Seed(ctx); err != nil {
		return fmt.Errorf("seed: %w", err)
	}

	if err := partition.New(logger, store).Prepare(ctx); err != nil {
		return fmt.Errorf("prepare partitions: %w", err)
	}

	checks := healthutil.New()
	checks.Add("postgres", pools.Main.Ping)

	cfg.Account.BootstrapAdminUsername = cfg.Seed.AdminUsername
	cfg.Account.BootstrapAdminPassword = cfg.Seed.AdminPassword
	apiService, err := api.New(
		cfg.API,
		logger,
		checks,
		account.New(cfg.Account, store, store, store),
		user.New(store),
		project.New(store, store),
		apikey.New(logger, store),
		worker.New(store),
		runservice.New(cfg.Run, store),
		task.New(store),
		http.NotFoundHandler(),
	)
	if err != nil {
		return fmt.Errorf("new api service: %w", err)
	}

	manager := service.NewManager(notifierService, apiService)

	logger.InfoContext(ctx, "api is started",
		slog.String("version", build.Version),
		slog.String("commit", build.Commit),
	)

	if err := manager.Run(ctx); err != nil {
		return fmt.Errorf("run services: %w", err)
	}

	logger.InfoContext(ctx, "api is stopped")

	return nil
}
