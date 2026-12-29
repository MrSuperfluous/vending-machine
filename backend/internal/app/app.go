package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"vending/internal/adapters"
	"vending/internal/config"
	"vending/internal/evaluation"
	"vending/internal/httpapi"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	startup, cancelStartup := context.WithTimeout(ctx, 10*time.Second)
	defer cancelStartup()
	db, err := sqlite.Open(startup, cfg.DBPath, cfg.LLM.Provider)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(startup); err != nil {
		return err
	}
	switch cfg.Command {
	case "migrate":
		logger.Info("migration_completed", "operation", "migrate", "outcome", "success")
		return nil
	case "seed":
		if err := db.Seed(startup, time.Now().UTC()); err != nil {
			return err
		}
		logger.Info("seed_completed", "operation", "seed", "outcome", "success")
		return nil
	default:
		return serve(ctx, cfg, db, logger)
	}
}

func agentRunner(cfg config.Config) (evaluation.AgentRunner, error) {
	if cfg.LLM.Provider == "fixture" {
		return evaluation.FixtureAgents{Demonstrate: true}, nil
	}
	provider, err := evaluation.NewGroqProvider(cfg.LLM)
	if err != nil {
		return nil, fmt.Errorf("configure commercial provider: %w", err)
	}
	runner, err := evaluation.NewCommercialAgents(provider, cfg.Weights)
	if err != nil {
		return nil, fmt.Errorf("configure commercial agents: %w", err)
	}
	return runner, nil
}

func serve(ctx context.Context, cfg config.Config, db *sqlite.DB, logger *slog.Logger) error {
	runner, err := agentRunner(cfg)
	if err != nil {
		return err
	}
	supplier := adapters.MockSupplier{DeliveryFeeMinor: 1000, LeadTime: 24 * time.Hour}
	worker := evaluation.NewWorker(db, runner, evaluation.WorkerConfig{
		PollInterval: 500 * time.Millisecond, LeaseDuration: cfg.LeaseDuration,
		AttemptTimeout: cfg.AttemptTimeout, RetryDelay: time.Second, MaxAttempts: 3,
		Policy: cfg.Policy, Supplier: supplier,
	}, logger)
	scheduler := evaluation.NewScheduler(db, evaluation.SchedulerConfig{
		PeriodicEnabled: cfg.PeriodicEnabled, PeriodicInterval: cfg.PeriodicInterval,
		DisableMidnight: !cfg.MidnightEnabled, Location: cfg.Location,
		FeedbackEnabled: cfg.FeedbackEnabled, FeedbackInterval: cfg.FeedbackInterval,
	}, worker.Wake, logger)
	manager := service.New(db, adapters.MockPayment{},
		adapters.MockDispenser{Outcome: service.DispenseOutcome(cfg.DispenseOutcome), FailureProbabilityBPS: &cfg.DispenseFailureBPS}, supplier,
		service.Options{
			ProviderMode: runner.Mode(), ProcurementPolicy: cfg.Policy.Procurement, Wake: worker.Wake, Logger: logger,
			MaintenancePolicy: cfg.MaintenancePolicy,
			MaintenanceFixer:  adapters.MockMaintenance{Outcome: cfg.MaintenanceOutcome, RemovalProbabilityBPS: &cfg.MaintenanceRemovalBPS},
		})
	handler := httpapi.New(manager, logger)
	if cfg.StaticDir != "" {
		mux := http.NewServeMux()
		mux.Handle("/api/", handler)
		mux.Handle("/", http.FileServer(http.Dir(cfg.StaticDir)))
		handler = mux
	}
	server := &http.Server{
		Addr: cfg.Addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen for HTTP: %w", err)
	}
	return runServer(ctx, server, listener, worker, scheduler, runner.Mode(), logger)
}

func runServer(ctx context.Context, server *http.Server, listener net.Listener, worker *evaluation.Worker, scheduler *evaluation.Scheduler, providerMode string, logger *slog.Logger) error {
	background, cancelBackground := context.WithCancel(ctx)
	defer cancelBackground()
	var processes sync.WaitGroup
	processes.Add(2)
	go func() {
		defer processes.Done()
		worker.Run(background)
	}()
	go func() {
		defer processes.Done()
		scheduler.Run(background)
	}()
	serverError := make(chan error, 1)
	go func() { serverError <- server.Serve(listener) }()
	logger.Info("server_started", "operation", "serve", "address", listener.Addr().String(), "provider_mode", providerMode)
	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-serverError:
	}
	cancelBackground()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancelShutdown()
	shutdownErr := server.Shutdown(shutdown)
	if shutdownErr != nil {
		_ = server.Close()
	}
	processes.Wait()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", serveErr)
	}
	if shutdownErr != nil {
		return fmt.Errorf("shut down HTTP: %w", shutdownErr)
	}
	logger.Info("server_stopped", "operation", "serve", "outcome", "success")
	return nil
}
