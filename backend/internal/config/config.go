package config

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"
	_ "time/tzdata"

	"vending/internal/evaluation"
	"vending/internal/service"
)

type Config struct {
	Command               string
	Addr                  string
	DBPath                string
	StaticDir             string
	LogLevel              slog.Level
	DispenseOutcome       string
	DispenseFailureBPS    int
	MaintenancePolicy     service.MaintenancePolicy
	MaintenanceOutcome    service.RepairOutcome
	MaintenanceRemovalBPS int
	PeriodicEnabled       bool
	PeriodicInterval      time.Duration
	MidnightEnabled       bool
	FeedbackEnabled       bool
	FeedbackInterval      time.Duration
	LLM                   evaluation.LLMConfig
	Policy                evaluation.CommercialPolicy
	Weights               evaluation.AgentWeights
	AttemptTimeout        time.Duration
	LeaseDuration         time.Duration
	Location              *time.Location
}

func Parse(args []string) (Config, error) {
	cfg := Config{Command: "serve"}
	if len(args) > 0 {
		switch args[0] {
		case "migrate", "seed", "serve":
			cfg.Command, args = args[0], args[1:]
		}
	}
	flags := flag.NewFlagSet("vending "+cfg.Command, flag.ContinueOnError)
	flags.StringVar(&cfg.Addr, "addr", env("VENDING_ADDR", "127.0.0.1:8080"), "HTTP listen address")
	flags.StringVar(&cfg.DBPath, "db", env("VENDING_DB_PATH", "data/vending.sqlite"), "SQLite database path")
	flags.StringVar(&cfg.StaticDir, "static", os.Getenv("VENDING_STATIC_DIR"), "directory containing the built frontend")
	if err := flags.Parse(args); err != nil {
		return Config{}, err
	}
	if flags.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected argument %q (commands: serve, migrate, seed)", flags.Arg(0))
	}
	if cfg.DBPath == "" || cfg.Addr == "" {
		return Config{}, fmt.Errorf("database path and address cannot be empty")
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(env("VENDING_LOG_LEVEL", "INFO"))); err != nil {
		return Config{}, fmt.Errorf("parse VENDING_LOG_LEVEL: %w", err)
	}
	cfg.DispenseOutcome = env("VENDING_DISPENSE_OUTCOME", "random")
	switch cfg.DispenseOutcome {
	case "success", "jam", "random":
	default:
		return Config{}, fmt.Errorf("VENDING_DISPENSE_OUTCOME must be success, jam, or random")
	}
	if err := parseMaintenance(&cfg); err != nil {
		return cfg, err
	}
	if err := parseSchedule(&cfg); err != nil {
		return Config{}, err
	}
	if err := parseCommercial(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseSchedule(cfg *Config) error {
	var err error
	if cfg.PeriodicEnabled, err = booleanEnv("VENDING_PERIODIC_ENABLED", "true"); err != nil {
		return err
	}
	if cfg.MidnightEnabled, err = booleanEnv("VENDING_MIDNIGHT_ENABLED", "true"); err != nil {
		return err
	}
	if cfg.FeedbackEnabled, err = booleanEnv("VENDING_FEEDBACK_ENABLED", "true"); err != nil {
		return err
	}
	if cfg.PeriodicInterval, err = durationEnv("VENDING_PERIODIC_INTERVAL", "5m", time.Second); err != nil {
		return err
	}
	if cfg.FeedbackInterval, err = durationEnv("VENDING_FEEDBACK_INTERVAL", "24h", time.Second); err != nil {
		return err
	}
	cfg.Location, err = time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return fmt.Errorf("load scheduler timezone: %w", err)
	}
	return nil
}

func booleanEnv(name, fallback string) (bool, error) {
	value, err := strconv.ParseBool(env(name, fallback))
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return value, nil
}

func durationEnv(name, fallback string, minimum time.Duration) (time.Duration, error) {
	value, err := time.ParseDuration(env(name, fallback))
	if err != nil || value < minimum {
		return 0, fmt.Errorf("%s must be a duration of at least %s", name, minimum)
	}
	return value, nil
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}
