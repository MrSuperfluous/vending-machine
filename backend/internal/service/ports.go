package service

import (
	"context"
	"encoding/json"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
)

// Store supplies repositories bound to a single read snapshot or write transaction.
type Store interface {
	Read(context.Context, func(Repository) error) error
	Write(context.Context, func(Repository) error) error
}

type Repository interface {
	Slot(context.Context, string) (domain.Slot, error)
	Slots(context.Context) ([]domain.Slot, error)
	UpdateSlot(context.Context, domain.Slot) error
	InsertBatch(context.Context, domain.Batch) error
	UpdateBatch(context.Context, domain.Batch) error
	Purchase(context.Context, string) (domain.Purchase, error)
	PurchaseByKey(context.Context, string) (domain.Purchase, error)
	SavePurchase(context.Context, domain.Purchase) error
	UpdatePurchase(context.Context, domain.Purchase) error
	PurchasesByReservation(context.Context, string) ([]domain.Purchase, error)
	DispenseAttemptByKey(context.Context, string) (domain.DispenseAttempt, error)
	SaveDispenseAttempt(context.Context, domain.DispenseAttempt) error
	UpdateDispenseAttemptResponse(context.Context, string, json.RawMessage) error
	RecentDispenseAttempts(context.Context, string, int) ([]domain.DispenseAttempt, error)
	MaintenanceRequests(context.Context) ([]domain.MaintenanceRequest, error)
	MaintenanceRequest(context.Context, string) (domain.MaintenanceRequest, error)
	ActiveMaintenanceRequest(context.Context, string) (domain.MaintenanceRequest, error)
	SaveMaintenanceRequest(context.Context, domain.MaintenanceRequest) error
	SaveMaintenanceEvaluation(context.Context, domain.MaintenanceEvaluation) error
	MaintenanceEventByKey(context.Context, string) (domain.MaintenanceEvent, error)
	SaveMaintenanceEvent(context.Context, domain.MaintenanceEvent) error
	Order(context.Context, string) (domain.Order, error)
	OrderByKey(context.Context, string) (domain.Order, error)
	DeliveryByKey(context.Context, string) (domain.Order, error)
	SaveOrder(context.Context, domain.Order) error
	SaveDelivery(context.Context, domain.Order) error
	PendingQty(context.Context) (map[string]int64, error)
	Profit(context.Context) (domain.Profit, error)
	Queue(context.Context, domain.EvaluationRun) error
	Run(context.Context, string) (domain.EvaluationRun, error)
	Runs(context.Context, time.Time, string, int) ([]domain.EvaluationRun, error)
	Steps(context.Context, string) ([]domain.EvaluationStep, error)
	InstrumentationSpans(context.Context, []string) ([]observability.Span, error)
	Action(context.Context, string) (domain.EvaluationAction, error)
	ActionByDecisionKey(context.Context, string) (domain.EvaluationAction, error)
	SaveActionDecision(context.Context, domain.EvaluationAction) error
	PendingActions(context.Context) ([]domain.EvaluationAction, error)
	ActionsForRun(context.Context, string) ([]domain.EvaluationAction, error)
	PendingOrderResponses(context.Context) ([]json.RawMessage, error)
	AttributedProfit(context.Context, string) (domain.RealizedProfit, error)
}

// The purchase workflow calls synchronous, local adapters inside its write
// transaction. Implementations must have no external or irreversible effects.
type Payment interface {
	Authorize(ctx context.Context, purchaseID string, amountMinor int64) error
	Capture(ctx context.Context, purchaseID string) error
	Void(ctx context.Context, purchaseID string) error
}

type DispenseOutcome string

const (
	DispenseSuccess DispenseOutcome = "success"
	DispenseJam     DispenseOutcome = "jam"
)

type Dispenser interface {
	Dispense(ctx context.Context, purchaseID, slotID, batchID string) (DispenseOutcome, error)
}

type QuoteRequestItem struct {
	SKUID                  string
	Qty                    int64
	ReferenceUnitCostMinor int64
}

type QuoteItem = domain.QuoteItem
type SupplierQuote = domain.SupplierQuote

type Supplier interface {
	Quote(ctx context.Context, basket []QuoteRequestItem, now time.Time) (SupplierQuote, error)
}
