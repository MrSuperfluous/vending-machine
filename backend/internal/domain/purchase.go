package domain

import (
	"encoding/json"
	"time"
)

type Purchase struct {
	ID, SlotID, SKUID, BatchID               string
	RunID, LastAttemptID                     string
	PriceMinor, CostPriceMinor, ChargedMinor int64
	DiscountBPS                              int64
	PricingRunID                             string
	ExpiresAt                                time.Time
	PaymentStatus, DispenseStatus            string
	ReservationStatus, SimulatorOutcome      string
	IdempotencyKey, RequestHash              string
	ResponseJSON                             json.RawMessage
	CreatedAt, UpdatedAt                     time.Time
}

type Profit struct {
	RevenueMinor, MerchandiseCOGSMinor, FreightMinor, InventoryLossMinor, NetProfitMinor int64
}
