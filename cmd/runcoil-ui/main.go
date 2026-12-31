package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/pflag"

	"github.com/runcoil/runcoil/internal/build"
	"github.com/runcoil/runcoil/internal/dashboard"
	"github.com/runcoil/runcoil/internal/log"
	"github.com/runcoil/runcoil/pkg/configutil"
	"github.com/runcoil/runcoil/pkg/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error running dashboard: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cfg Config
	loadErr := configutil.Load("runcoil-ui", &cfg, os.Args[1:], os.LookupEnv)
	if errors.Is(loadErr, pflag.ErrHelp) {
		return nil
	}

	if err := errors.Join(loadErr, cfg.Validate()); err != nil {
		return fmt.Errorf("invalid config:\n%w", err)
	}

	logger := log.NewLogger(cfg.Log)

	dashboardService, err := dashboard.New(cfg.UI, logger)
	if err != nil {
		return fmt.Errorf("new dashboard service: %w", err)
	}

	logger.InfoContext(ctx, "dashboard is started",
		slog.String("version", build.Version),
		slog.String("commit", build.Commit),
	)

	if err := service.NewManager(dashboardService).Run(ctx); err != nil {
		return fmt.Errorf("run services: %w", err)
	}

	logger.InfoContext(ctx, "dashboard is stopped")

	return nil
}
