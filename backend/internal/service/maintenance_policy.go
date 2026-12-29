package service

import "vending/internal/domain"

type MaintenancePolicy struct {
	WindowSize              int
	MinimumAttempts         int
	ConsecutiveThreshold    int
	FailureRateThresholdBPS int64
}

func DefaultMaintenancePolicy() MaintenancePolicy {
	return MaintenancePolicy{WindowSize: 20, MinimumAttempts: 5, ConsecutiveThreshold: 3, FailureRateThresholdBPS: 3000}
}

func (p MaintenancePolicy) Valid() bool {
	return p.WindowSize > 0 && p.MinimumAttempts > 0 && p.MinimumAttempts <= p.WindowSize &&
		p.ConsecutiveThreshold > 0 && p.ConsecutiveThreshold <= p.WindowSize &&
		p.FailureRateThresholdBPS > 0 && p.FailureRateThresholdBPS <= 10_000
}

type MaintenanceDecision struct {
	Metrics  domain.MaintenanceMetrics
	Required bool
	Reason   string
}

// Evaluate receives the most recent completed attempts first.
func (p MaintenancePolicy) Evaluate(attempts []domain.DispenseAttempt) MaintenanceDecision {
	var decision MaintenanceDecision
	for _, attempt := range attempts {
		if decision.Metrics.AttemptCount == p.WindowSize {
			break
		}
		switch attempt.Status {
		case domain.DispenseCompleted:
			decision.Metrics.AttemptCount++
		case domain.DispenseFailed:
			if decision.Metrics.ConsecutiveFailures == decision.Metrics.AttemptCount {
				decision.Metrics.ConsecutiveFailures++
			}
			decision.Metrics.AttemptCount++
			decision.Metrics.FailedCount++
		}
	}
	if decision.Metrics.AttemptCount > 0 {
		decision.Metrics.FailureRateBPS = 10_000 * int64(decision.Metrics.FailedCount) / int64(decision.Metrics.AttemptCount)
	}
	switch {
	case decision.Metrics.ConsecutiveFailures >= p.ConsecutiveThreshold:
		decision.Required, decision.Reason = true, "consecutive_failures"
	case decision.Metrics.AttemptCount >= p.MinimumAttempts && decision.Metrics.FailureRateBPS >= p.FailureRateThresholdBPS:
		decision.Required, decision.Reason = true, "failure_rate"
	}
	return decision
}
