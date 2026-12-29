package config

import (
	"fmt"
	"strconv"

	"vending/internal/service"
)

func parseMaintenance(cfg *Config) error {
	policy := service.DefaultMaintenancePolicy()
	var err error
	if cfg.DispenseFailureBPS, err = integerEnv("VENDING_DISPENSE_FAILURE_BPS", 1000, 0, 10000); err != nil {
		return err
	}
	if cfg.MaintenanceRemovalBPS, err = integerEnv("VENDING_MAINTENANCE_REMOVAL_BPS", 5000, 0, 10000); err != nil {
		return err
	}
	if policy.WindowSize, err = integerEnv("VENDING_MAINTENANCE_WINDOW_ATTEMPTS", policy.WindowSize, 1, 10000); err != nil {
		return err
	}
	if policy.MinimumAttempts, err = integerEnv("VENDING_MAINTENANCE_MIN_ATTEMPTS", policy.MinimumAttempts, 1, policy.WindowSize); err != nil {
		return err
	}
	if policy.ConsecutiveThreshold, err = integerEnv("VENDING_MAINTENANCE_CONSECUTIVE_FAILURES", policy.ConsecutiveThreshold, 1, policy.WindowSize); err != nil {
		return err
	}
	rate, err := integerEnv("VENDING_MAINTENANCE_FAILURE_RATE_BPS", int(policy.FailureRateThresholdBPS), 1, 10000)
	if err != nil {
		return err
	}
	policy.FailureRateThresholdBPS = int64(rate)
	cfg.MaintenancePolicy = policy
	switch env("VENDING_MAINTENANCE_OUTCOME", "random") {
	case "random":
	case "repaired":
		cfg.MaintenanceOutcome = service.RepairRestored
	case "removed_stuck_inventory":
		cfg.MaintenanceOutcome = service.RepairRemovedInventory
	default:
		return fmt.Errorf("VENDING_MAINTENANCE_OUTCOME must be random, repaired, or removed_stuck_inventory")
	}
	return nil
}

func integerEnv(name string, fallback, minimum, maximum int) (int, error) {
	value, err := strconv.Atoi(env(name, strconv.Itoa(fallback)))
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, minimum, maximum)
	}
	return value, nil
}
