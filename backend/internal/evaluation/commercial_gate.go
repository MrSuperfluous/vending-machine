package evaluation

import (
	"math"
	"math/big"
	"time"
)

type GateSnapshot struct {
	SKUs      []GateSKU `json:"skus"`
	NetProfit int64     `json:"net_profit_minor"`
}

type GateSKU struct {
	SKUID       string      `json:"sku_id"`
	Batches     []GateBatch `json:"batches,omitempty"`
	Qty         int64       `json:"qty"`
	ReservedQty int64       `json:"reserved_qty"`
	SellableQty int64       `json:"sellable_qty"`
	Unavailable bool        `json:"slot_unavailable,omitempty"`
	Capacity    int64       `json:"capacity,omitempty"`
	PendingQty  int64       `json:"pending_qty"`
	Demand      int64       `json:"demand_units"`
	Outflow     int64       `json:"outflow_milli_per_day"`
	Inflow      int64       `json:"inflow_milli_per_day"`
	GrossProfit int64       `json:"gross_profit_minor"`
	MarginBPS   int64       `json:"effective_margin_bps"`
	ExpiryRisk  string      `json:"expiry_risk"`
	// The previous snapshot can predate support for multiple batches.
	BatchExpiry string `json:"batch_expiry,omitempty"`
	MRPMinor    int64  `json:"mrp_minor,omitempty"`
	CostMinor   int64  `json:"cost_minor,omitempty"`
}

type GateBatch struct {
	Expiry     string `json:"expires_at"`
	MRPMinor   int64  `json:"printed_mrp_minor"`
	CostMinor  int64  `json:"unit_cost_minor"`
	Qty        int64  `json:"qty"`
	ExpiryRisk string `json:"expiry_risk"`
}

type GateDecision struct {
	Required    bool              `json:"required"`
	Reasons     []string          `json:"reasons"`
	Deltas      GateDeltas        `json:"deltas"`
	Eligibility *AgentEligibility `json:"eligibility,omitempty"`
}

type GateDeltas struct {
	InventoryUnits int64          `json:"inventory_units"`
	NetProfitMinor int64          `json:"net_profit_minor"`
	BySKU          []GateSKUDelta `json:"by_sku"`
}

type GateSKUDelta struct {
	SKUID            string `json:"sku_id"`
	PendingUnits     int64  `json:"pending_units"`
	DemandUnits      int64  `json:"demand_units"`
	OutflowMilli     int64  `json:"outflow_milli_per_day"`
	InflowMilli      int64  `json:"inflow_milli_per_day"`
	GrossMinor       int64  `json:"gross_profit_minor"`
	MarginBPS        int64  `json:"effective_margin_bps"`
	PreviousExpiry   string `json:"previous_expiry_risk,omitempty"`
	CurrentExpiry    string `json:"current_expiry_risk"`
	BatchRiskChanged bool   `json:"batch_risk_changed,omitempty"`
}

func (c EvaluationContext) Snapshot() GateSnapshot {
	result := GateSnapshot{SKUs: make([]GateSKU, 0, len(c.Slots)), NetProfit: c.Profit.NetProfitMinor}
	for _, sku := range c.Slots {
		batches := make([]GateBatch, 0, len(sku.Batches))
		for _, batch := range sku.Batches {
			batches = append(batches, GateBatch{
				Expiry: batch.ExpiresAt.UTC().Format(time.RFC3339Nano), MRPMinor: batch.PrintedMRP,
				CostMinor: batch.UnitCost, Qty: batch.Qty, ExpiryRisk: batch.ExpiryRisk,
			})
		}
		result.SKUs = append(result.SKUs, GateSKU{
			SKUID: sku.SKUID, Batches: batches, Qty: sku.Qty, ReservedQty: sku.ReservedQty, SellableQty: sku.SellableQty,
			Unavailable: !sku.operational(), Capacity: sku.Capacity, PendingQty: sku.PendingQty, Demand: sku.DemandUnits,
			Outflow: sku.OutflowMilliPerDay, Inflow: sku.InflowMilliPerDay, GrossProfit: sku.RealizedGrossMinor,
			MarginBPS: sku.EffectiveMarginBPS, ExpiryRisk: sku.ExpiryRisk,
		})
	}
	return result
}

func ShouldEvaluate(snapshot GateSnapshot, previous *GateSnapshot, p GatePolicy) GateDecision {
	result := GateDecision{Reasons: make([]string, 0), Deltas: GateDeltas{BySKU: make([]GateSKUDelta, 0, len(snapshot.SKUs))}}
	old := GateSnapshot{}
	if previous == nil {
		result.Reasons = append(result.Reasons, "first_evaluation")
	} else {
		old = *previous
	}
	result.Deltas.InventoryUnits = inventoryDelta(snapshot.SKUs, old.SKUs)
	result.Deltas.NetProfitMinor = difference(snapshot.NetProfit, old.NetProfit)
	if result.Deltas.InventoryUnits >= p.InventoryUnits {
		result.Reasons = append(result.Reasons, "inventory_changed")
	}
	if result.Deltas.NetProfitMinor >= p.ProfitMinor {
		result.Reasons = append(result.Reasons, "machine_profit_changed")
	}
	byID := make(map[string]GateSKU, len(old.SKUs))
	for _, sku := range old.SKUs {
		byID[sku.SKUID] = sku
	}
	for _, sku := range snapshot.SKUs {
		prior := byID[sku.SKUID]
		delta := skuDelta(prior, sku)
		result.Deltas.BySKU = append(result.Deltas.BySKU, delta)
		result.Reasons = append(result.Reasons, skuReasons(prior, sku, delta, p)...)
	}
	result.Required = len(result.Reasons) > 0
	if !result.Required {
		result.Reasons = append(result.Reasons, "below_thresholds")
	}
	return result
}

func skuDelta(prev, now GateSKU) GateSKUDelta {
	return GateSKUDelta{
		SKUID: now.SKUID, PendingUnits: difference(now.PendingQty, prev.PendingQty),
		DemandUnits: difference(now.Demand, prev.Demand), OutflowMilli: difference(now.Outflow, prev.Outflow),
		InflowMilli: difference(now.Inflow, prev.Inflow), GrossMinor: difference(now.GrossProfit, prev.GrossProfit),
		MarginBPS: difference(now.MarginBPS, prev.MarginBPS), PreviousExpiry: prev.ExpiryRisk, CurrentExpiry: now.ExpiryRisk,
		BatchRiskChanged: batchRiskChanged(prev, now),
	}
}

func skuReasons(prior, sku GateSKU, d GateSKUDelta, p GatePolicy) []string {
	var reasons []string
	if !sku.Unavailable {
		switch {
		case prior.Unavailable:
			reasons = append(reasons, "slot_available:"+sku.SKUID)
		case sku.stockedOut() && (prior.SKUID == "" || !prior.stockedOut()):
			reasons = append(reasons, "stockout:"+sku.SKUID)
		case !sku.stockedOut() && prior.SKUID != "" && prior.stockedOut():
			reasons = append(reasons, "stockout_resolved:"+sku.SKUID)
		}
		if prior.Capacity > 0 && sku.Capacity > prior.Capacity {
			reasons = append(reasons, "capacity_increased:"+sku.SKUID)
		}
	}
	if d.PendingUnits >= p.PendingUnits {
		reasons = append(reasons, "pending_supply_changed:"+sku.SKUID)
	}
	if d.DemandUnits >= p.DemandUnits || max(d.InflowMilli, d.OutflowMilli) >= p.VelocityMilli {
		reasons = append(reasons, "demand_or_velocity_changed:"+sku.SKUID)
	}
	if d.GrossMinor >= p.ProfitMinor || d.MarginBPS >= p.MarginBPS {
		reasons = append(reasons, "sku_profitability_changed:"+sku.SKUID)
	}
	if d.BatchRiskChanged || (d.PreviousExpiry != "" && d.PreviousExpiry != d.CurrentExpiry) {
		reasons = append(reasons, "expiry_risk_changed:"+sku.SKUID)
	}
	return reasons
}

func (s GateSKU) stockedOut() bool {
	if len(s.Batches) > 0 {
		return s.SellableQty <= 0
	}
	return s.Qty-s.ReservedQty <= 0 || s.ExpiryRisk == "expired"
}

func (s GateSKU) inventoryBatches() []GateBatch {
	if len(s.Batches) > 0 || s.Qty == 0 {
		return s.Batches
	}
	return []GateBatch{{Expiry: s.BatchExpiry, MRPMinor: s.MRPMinor, CostMinor: s.CostMinor, Qty: s.Qty, ExpiryRisk: s.ExpiryRisk}}
}

type batchKey struct {
	sku, expiry string
	mrp, cost   int64
}

func (b GateBatch) key(sku string) batchKey {
	return batchKey{sku, b.Expiry, b.MRPMinor, b.CostMinor}
}

func batchRiskChanged(previous, current GateSKU) bool {
	if previous.SKUID == "" {
		return false
	}
	risks := make(map[batchKey]string, len(previous.Batches))
	for _, batch := range previous.inventoryBatches() {
		risks[batch.key(previous.SKUID)] = batch.ExpiryRisk
	}
	for _, batch := range current.inventoryBatches() {
		risk, found := risks[batch.key(current.SKUID)]
		if (found && risk != batch.ExpiryRisk) || (!found && (batch.ExpiryRisk == "critical" || batch.ExpiryRisk == "expired")) {
			return true
		}
	}
	return false
}

func inventoryDelta(current, previous []GateSKU) int64 {
	delta := make(map[batchKey]int64, len(current)+len(previous))
	for _, sku := range current {
		for _, batch := range sku.inventoryBatches() {
			delta[batch.key(sku.SKUID)] += batch.Qty
		}
	}
	for _, sku := range previous {
		for _, batch := range sku.inventoryBatches() {
			delta[batch.key(sku.SKUID)] -= batch.Qty
		}
	}
	var total int64
	for _, qty := range delta {
		magnitude := difference(qty, 0)
		if magnitude > math.MaxInt64-total {
			return math.MaxInt64
		}
		total += magnitude
	}
	return total
}

func difference(left, right int64) int64 {
	value := new(big.Int).Sub(big.NewInt(left), big.NewInt(right))
	value.Abs(value)
	if value.IsInt64() {
		return value.Int64()
	}
	return math.MaxInt64
}
