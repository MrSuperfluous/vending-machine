package evaluation

import (
	"testing"
	"time"

	"vending/internal/domain"
)

func TestEligibleSpecialistsUseSellableStockAndOrderCapacity(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	policy := DefaultPolicy()
	policy.Procurement.MinQty = 3
	ceiling, cost := int64(3500), int64(1200)
	full := SKUContext{
		Enabled: true, Health: domain.HealthHealthy, Qty: 8, Capacity: 10, PendingQty: 2, SellableQty: 8,
		PriceCeilingMinor: &ceiling, HighestCostMinor: &cost, BasePriceMinor: 3000, SellingPriceMinor: 3000, EffectiveMarginBPS: 6000,
		Batches: []BatchContext{{Qty: 8, ExpiresAt: now.Add(96 * time.Hour), ExpiryRisk: "fresh"}},
	}
	awaiting := SKUContext{Enabled: true, Health: domain.HealthHealthy, Qty: 0, Capacity: 8, PendingQty: 6}
	blocked := SKUContext{Enabled: true, Health: domain.HealthBlocked, Capacity: 12}
	shared := EvaluationContext{ObservedAt: now, Slots: []SKUContext{full, awaiting, blocked}}
	if got := eligibleSpecialists(shared, policy, true); got != (AgentEligibility{Margin: true}) {
		t.Fatalf("fresh stock and insufficient order capacity: %+v", got)
	}
	shared.Slots[0].PendingQty--
	shared.Slots[0].Batches = []BatchContext{
		{Qty: 1, ReservedQty: 1, ExpiresAt: now.Add(time.Minute), ExpiryRisk: "critical"},
		{Qty: 7, ExpiresAt: now.Add(time.Hour), ExpiryRisk: "critical"},
	}
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{Margin: true, Promotion: true, Procurement: true}) {
		t.Fatalf("shared order capacity and sellable at-risk stock: %+v", got)
	}
	shared.Slots[0].Batches[0].ReservedQty = 0
	if got := eligibleSpecialists(shared, policy, false); got.Promotion {
		t.Fatalf("promotion cannot outlast first sellable batch: %+v", got)
	}
	policy.Pricing.MaximumPriceChangeBPS = 0
	shared.Slots[0].DiscountBPS = 100
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{Promotion: true, Procurement: true}) {
		t.Fatalf("active promotion can be reviewed with fixed base price: %+v", got)
	}
}

func TestEligibleSpecialistsRequireSteadyStateEvidence(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	policy := DefaultPolicy()
	ceiling, cost := int64(3500), int64(1200)
	slot := SKUContext{
		Enabled: true, Health: domain.HealthHealthy, Qty: 6, Capacity: 12, SellableQty: 6,
		PriceCeilingMinor: &ceiling, HighestCostMinor: &cost, BasePriceMinor: 3000, SellingPriceMinor: 3000, EffectiveMarginBPS: 6000,
		Batches: []BatchContext{{Qty: 6, ExpiresAt: now.Add(96 * time.Hour), ExpiryRisk: "fresh"}},
	}
	shared := EvaluationContext{ObservedAt: now, Slots: []SKUContext{slot}}
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{}) {
		t.Fatalf("fresh stock with room and no demand has no current opportunity: %+v", got)
	}
	shared.Slots[0].DemandUnits = 1
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{Margin: true, Procurement: true}) {
		t.Fatalf("a single demand observation is enough to keep review available: %+v", got)
	}
	shared.Slots[0] = slot
	shared.Slots[0].SellableQty = 1
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{Procurement: true}) {
		t.Fatalf("last sellable unit should allow replenishment with no observed demand: %+v", got)
	}
	shared.Slots[0].PendingQty = 6
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{}) {
		t.Fatalf("accepted supply uses available order capacity: %+v", got)
	}
	shared.Slots[0].Batches[0].ExpiresAt = now.Add(time.Hour)
	shared.Slots[0].Batches[0].ExpiryRisk = "critical"
	shared.Slots[0].HighestCostMinor = &ceiling
	if got := eligibleSpecialists(shared, policy, false); got != (AgentEligibility{}) {
		t.Fatalf("the minimum margin prohibits a price change or promotion even at the MRP: %+v", got)
	}
}
