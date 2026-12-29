package domain

import (
	"encoding/json"
	"time"
)

const (
	DispensePending   = "PENDING"
	DispenseFailed    = "FAILED"
	DispenseCompleted = "COMPLETED"
	DispenseCanceled  = "CANCELED"
)

type DispenseAttempt struct {
	ID, PurchaseID, SlotID      string
	Status, FailureReason       string
	IdempotencyKey, RequestHash string
	ResponseJSON                json.RawMessage
	CreatedAt, CompletedAt      time.Time
	Sequence                    int64
}
