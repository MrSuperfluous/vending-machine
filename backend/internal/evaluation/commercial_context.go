package evaluation

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"

	"vending/internal/domain"
)

const commercialState = "commercial"
const machineScope = "machine"

type SaleObservation struct {
	SKUID       string `json:"sku_id"`
	PriceMinor  int64  `json:"price_minor"`
	CostMinor   int64  `json:"cost_minor"`
	DiscountBPS int64  `json:"discount_bps"`
	Dispensed   bool   `json:"dispensed"`
	Units       int64  `json:"units"`
}

type FeedbackLesson struct {
	SKUID     string          `json:"sku_id,omitempty"`
	Text      string          `json:"text"`
	Metrics   json.RawMessage `json:"supporting_metrics"`
	SourceIDs []string        `json:"source_run_ids"`
}

type CommercialSnapshot struct {
	Slots           []domain.Slot
	PendingBySKU    map[string]int64
	Sales           []SaleObservation
	InflowBySKU     map[string]int64
	Profit          domain.Profit
	Baseline        domain.EvaluationState
	Feedback        []FeedbackLesson
	ApprovalBaskets [][]domain.ProcurementItem
}

type ExecutionSnapshot struct {
	Slots      []domain.Slot
	Pending    map[string]int64
	BasketKeys []string
}

// EvaluationContext is computed once and serialized into the run-scoped agent cache.
type EvaluationContext struct {
	ObservedAt      time.Time                  `json:"observed_at"`
	WindowHours     int64                      `json:"window_hours"`
	Slots           []SKUContext               `json:"skus"`
	Profit          ProfitMetrics              `json:"machine_profit"`
	Gate            GateDecision               `json:"gate"`
	Feedback        []FeedbackLesson           `json:"historical_feedback"`
	ApprovalBaskets [][]domain.ProcurementItem `json:"awaiting_approval_baskets"`
}

type ProfitMetrics struct {
	RevenueMinor         int64 `json:"revenue_minor"`
	MerchandiseCOGSMinor int64 `json:"merchandise_cogs_minor"`
	FreightMinor         int64 `json:"freight_minor"`
	InventoryLossMinor   int64 `json:"inventory_loss_minor,omitempty"`
	NetProfitMinor       int64 `json:"net_profit_minor"`
}

type SKUContext struct {
	SKUID               string            `json:"sku_id"`
	Name                string            `json:"name"`
	SlotID              string            `json:"slot_id"`
	Qty                 int64             `json:"qty"`
	ReservedQty         int64             `json:"reserved_qty"`
	SellableQty         int64             `json:"sellable_qty"`
	PendingQty          int64             `json:"pending_qty"`
	Capacity            int64             `json:"capacity"`
	Enabled             bool              `json:"enabled"`
	Health              domain.Health     `json:"health"`
	Batches             []BatchContext    `json:"batches,omitempty"`
	PriceCeilingMinor   *int64            `json:"price_ceiling_minor,omitempty"`
	SellingPriceMinor   int64             `json:"configured_selling_price_minor"`
	BasePriceMinor      int64             `json:"original_selling_price_minor"`
	EffectivePriceMinor int64             `json:"effective_price_minor"`
	HighestCostMinor    *int64            `json:"highest_sellable_unit_cost_minor,omitempty"`
	ReferenceCostMinor  int64             `json:"-"`
	DiscountBPS         int64             `json:"discount_bps"`
	PromotionEndsAt     *time.Time        `json:"promotion_ends_at,omitempty"`
	ExpiryRisk          string            `json:"expiry_risk"`
	DemandUnits         int64             `json:"demand_units"`
	OutflowUnits        int64             `json:"outflow_units"`
	InflowUnits         int64             `json:"inflow_units"`
	OutflowMilliPerDay  int64             `json:"outflow_milli_per_day"`
	InflowMilliPerDay   int64             `json:"inflow_milli_per_day"`
	RealizedGrossMinor  int64             `json:"observed_gross_minor"`
	EffectiveMarginBPS  int64             `json:"effective_margin_bps"`
	HistoricalSales     []SaleObservation `json:"historical_sales,omitempty"`
}

type BatchContext struct {
	Qty         int64     `json:"qty"`
	ReservedQty int64     `json:"reserved_qty"`
	PrintedMRP  int64     `json:"printed_mrp_minor"`
	UnitCost    int64     `json:"unit_cost_minor"`
	ExpiresAt   time.Time `json:"expires_at"`
	ExpiryRisk  string    `json:"expiry_risk"`
}

func buildCommercialContext(raw CommercialSnapshot, now time.Time, policy CommercialPolicy) (EvaluationContext, error) {
	result := EvaluationContext{
		ObservedAt: now.UTC(), WindowHours: policy.WindowHours,
		Profit: ProfitMetrics(raw.Profit), Feedback: raw.Feedback, ApprovalBaskets: raw.ApprovalBaskets,
		Slots: make([]SKUContext, 0, 5),
	}
	if len(raw.Slots) != 5 {
		return result, fmt.Errorf("evaluation requires five physical slots, found %d", len(raw.Slots))
	}
	salesBySKU := make(map[string][]SaleObservation, len(raw.Slots))
	seen := make(map[string]bool, len(raw.Slots))
	for _, sale := range raw.Sales {
		salesBySKU[sale.SKUID] = append(salesBySKU[sale.SKUID], sale)
	}
	for _, slot := range raw.Slots {
		if slot.SKUID == "" || seen[slot.SKUID] || (slot.Qty > 0 && len(slot.InventoryBatches()) == 0) {
			return result, fmt.Errorf("incomplete inventory input for slot %s", slot.ID)
		}
		seen[slot.SKUID] = true
		result.Slots = append(result.Slots, buildSKUContext(slot, raw, salesBySKU[slot.SKUID], now, policy))
	}
	sort.Slice(result.Slots, func(i, j int) bool { return result.Slots[i].SKUID < result.Slots[j].SKUID })
	return result, nil
}

func buildSKUContext(s domain.Slot, raw CommercialSnapshot, sales []SaleObservation, now time.Time, policy CommercialPolicy) SKUContext {
	base, discount := s.BasePriceAt(now), s.DiscountAt(now)
	sku := SKUContext{
		SKUID: s.SKUID, Name: s.SKUName, SlotID: s.ID, Qty: s.Qty, ReservedQty: s.ReservedQty,
		PendingQty: raw.PendingBySKU[s.SKUID], Capacity: s.Capacity, Enabled: s.Enabled, Health: s.Health,
		SellingPriceMinor: s.SellingPriceMinor, BasePriceMinor: base, EffectivePriceMinor: domain.DiscountedPrice(base, discount),
		ReferenceCostMinor: s.CostPriceMinor, DiscountBPS: discount, PromotionEndsAt: s.PromotionEndsAt,
		InflowUnits:     raw.InflowBySKU[s.SKUID],
		HistoricalSales: sales,
	}
	sku.SellableQty = s.SellableQtyAt(now)
	sku.Batches, sku.ExpiryRisk = inventoryContext(s.InventoryBatches(), now, policy.Gate)
	if ceiling, cost, ok := s.PricingLimitsAt(now); ok {
		sku.PriceCeilingMinor, sku.HighestCostMinor = &ceiling, &cost
		sku.EffectiveMarginBPS = marginBPS(sku.EffectivePriceMinor, cost)
	}
	for _, sale := range sales {
		sku.DemandUnits += sale.Units
		if sale.Dispensed {
			sku.OutflowUnits += sale.Units
			sku.RealizedGrossMinor += (sale.PriceMinor - sale.CostMinor) * sale.Units
		}
	}
	sku.OutflowMilliPerDay = scaledRatio(sku.OutflowUnits, 24_000, policy.WindowHours)
	sku.InflowMilliPerDay = scaledRatio(sku.InflowUnits, 24_000, policy.WindowHours)
	return sku
}

func inventoryContext(batches []domain.Batch, now time.Time, p GatePolicy) ([]BatchContext, string) {
	var inventory []BatchContext
	var nearest time.Time
	for _, batch := range batches {
		if batch.Qty == 0 {
			continue
		}
		if len(inventory) == 0 || batch.ExpiresAt.Before(nearest) {
			nearest = batch.ExpiresAt
		}
		inventory = append(inventory, BatchContext{
			Qty: batch.Qty, ReservedQty: batch.ReservedQty, PrintedMRP: batch.MRPMinor,
			UnitCost: batch.CostPriceMinor, ExpiresAt: batch.ExpiresAt, ExpiryRisk: expiryRisk(batch.ExpiresAt, now, p),
		})
	}
	if len(inventory) == 0 {
		return inventory, "empty"
	}
	return inventory, expiryRisk(nearest, now, p)
}

func expiryRisk(expiry, now time.Time, p GatePolicy) string {
	switch {
	case !expiry.After(now):
		return "expired"
	case expiry.Sub(now) <= time.Duration(p.CriticalExpiryHours)*time.Hour:
		return "critical"
	case expiry.Sub(now) <= time.Duration(p.NearExpiryHours)*time.Hour:
		return "near"
	default:
		return "fresh"
	}
}

func marginBPS(price, cost int64) int64 {
	if price <= 0 {
		return 0
	}
	return scaledRatio(price-cost, 10_000, price)
}

func scaledRatio(value, scale, denominator int64) int64 {
	n := new(big.Int).Mul(big.NewInt(value), big.NewInt(scale))
	n.Quo(n, big.NewInt(denominator))
	if n.IsInt64() {
		return n.Int64()
	}
	if n.Sign() < 0 {
		return math.MinInt64
	}
	return math.MaxInt64
}
