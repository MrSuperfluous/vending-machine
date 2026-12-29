package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"vending/internal/app"
	"vending/internal/config"
	"vending/internal/observability"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	cfg, err := config.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		observability.NewLogger(os.Stderr, slog.LevelInfo).Error("configuration_failed", "operation", "startup", "error", err)
		return 2
	}
	logger := observability.NewLogger(os.Stdout, cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, logger); err != nil {
		logger.Error("application_failed", "operation", cfg.Command, "error", err)
		return 1
	}
	return 0
}
