package service

import (
	"testing"

	"vending/internal/domain"
)

func TestMaintenanceDecisionUsesThresholds(t *testing.T) {
	testCases := []struct {
		name        string
		results     string
		reason      string
		count       int
		failed      int
		consecutive int
		rate        int64
	}{
		{"minimum samples apply to failure rate", "FSFS", "", 4, 2, 1, 5000},
		{"three consecutive failures can trigger at once", "FFF", "consecutive_failures", 3, 3, 3, 10000},
		{"success breaks a failure streak", "SFFF", "", 4, 3, 0, 7500},
		{"rate immediately below threshold", "FSFSSSS", "", 7, 2, 1, 2857},
		{"rate at exact threshold", "FSFSSFSSSS", "failure_rate", 10, 3, 1, 3000},
		{"oldest failures excluded from the window", "SSSSSSSSSSSSSSSSSSSSFFF", "", 20, 0, 0, 0},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			attempts := make([]domain.DispenseAttempt, 0, len(tt.results))
			for _, result := range tt.results {
				status := domain.DispenseCompleted
				if result == 'F' {
					status = domain.DispenseFailed
				}
				attempts = append(attempts, domain.DispenseAttempt{Status: status})
			}
			decision := DefaultMaintenancePolicy().Evaluate(attempts)
			expected := domain.MaintenanceMetrics{
				AttemptCount: tt.count, FailedCount: tt.failed, ConsecutiveFailures: tt.consecutive, FailureRateBPS: tt.rate,
			}
			if decision.Required != (tt.reason != "") || decision.Reason != tt.reason || decision.Metrics != expected {
				t.Fatalf("maintenance decision = %+v, want %s with %+v", decision, tt.reason, expected)
			}
		})
	}
}
