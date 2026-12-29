package domain

import (
	"encoding/json"
	"time"
)

type MaintenanceMetrics struct {
	AttemptCount        int   `json:"attempt_count"`
	FailedCount         int   `json:"failed_count"`
	ConsecutiveFailures int   `json:"consecutive_failures"`
	FailureRateBPS      int64 `json:"failure_rate_bps"`
}

type MaintenanceRequest struct {
	ID                 string             `json:"id"`
	SlotID             string             `json:"slot_id"`
	Status             string             `json:"status"`
	TriggerReason      string             `json:"trigger_reason"`
	RepairOutcome      string             `json:"repair_outcome,omitempty"`
	Metrics            MaintenanceMetrics `json:"metrics"`
	InventoryLossQty   int64              `json:"inventory_loss_qty"`
	InventoryLossMinor int64              `json:"inventory_loss_minor"`
	RefundedMinor      int64              `json:"refunded_minor"`
	CreatedAt          time.Time          `json:"created_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
	CompletedAt        *time.Time         `json:"completed_at,omitempty"`
}

type MaintenanceEvaluation struct {
	ID, SlotID, DispenseAttemptID, RequestID, TriggerReason string
	Metrics                                                 MaintenanceMetrics
	CreatedAt                                               time.Time
}

type MaintenanceEvent struct {
	ID, RequestID, Kind, IdempotencyKey string
	ResponseJSON                        json.RawMessage
	CreatedAt                           time.Time
}
