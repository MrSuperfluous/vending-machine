package evaluation

import (
	"slices"
	"testing"
	"time"

	"vending/internal/domain"
)

func TestCommercialGateTreatsExpiredPhysicalStockAsStockout(t *testing.T) {
	baseline := GateSnapshot{SKUs: []GateSKU{{SKUID: "water", Qty: 4, ExpiryRisk: "critical"}}}
	snapshot := GateSnapshot{SKUs: []GateSKU{{SKUID: "water", Qty: 4, ExpiryRisk: "expired"}}}
	decision := ShouldEvaluate(snapshot, &baseline, DefaultPolicy().Gate)
	if !decision.Required || !slices.Contains(decision.Reasons, "stockout:water") {
		t.Fatalf("no stock is saleable: %+v", decision)
	}
}

func TestCommercialGateUsesEachBatchInAMixedSlot(t *testing.T) {
	baseline := GateSnapshot{SKUs: []GateSKU{{
		SKUID: "water", Qty: 5, SellableQty: 4, ExpiryRisk: "expired",
		Batches: []GateBatch{
			{Expiry: "2026-12-08T08:00:00Z", MRPMinor: 3500, CostMinor: 1200, Qty: 1, ExpiryRisk: "expired"},
			{Expiry: "2026-12-10T08:00:00Z", MRPMinor: 4000, CostMinor: 1400, Qty: 4, ExpiryRisk: "near"},
		},
	}}}
	current := GateSnapshot{SKUs: slices.Clone(baseline.SKUs)}
	current.SKUs[0].Batches = slices.Clone(baseline.SKUs[0].Batches)
	current.SKUs[0].Batches[1].ExpiryRisk = "critical"
	decision := ShouldEvaluate(current, &baseline, DefaultPolicy().Gate)
	if !decision.Required || !slices.Contains(decision.Reasons, "expiry_risk_changed:water") ||
		slices.Contains(decision.Reasons, "stockout:water") || decision.Deltas.InventoryUnits != 0 {
		t.Fatalf("an expired batch obscured the remaining batch: %+v", decision)
	}
	current.SKUs[0].Batches[1].CostMinor = 1600
	decision = ShouldEvaluate(current, &baseline, DefaultPolicy().Gate)
	if decision.Deltas.InventoryUnits != 8 {
		t.Fatalf("replacement batch should count four units on either side: %+v", decision)
	}
}

func TestCommercialGateUsesLastEvaluatedSnapshotAndCriticalOverrides(t *testing.T) {
	policy := DefaultPolicy()
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(72 * time.Hour)
	initial := EvaluationContext{Slots: []SKUContext{{
		SKUID: "sku-water", Qty: 8, SellableQty: 8, ExpiryRisk: "fresh", Enabled: true, Health: domain.HealthHealthy,
		Batches: []BatchContext{{PrintedMRP: 3500, UnitCost: 1200, Qty: 8, ExpiresAt: expiry, ExpiryRisk: "fresh"}},
	}}}
	if d := ShouldEvaluate(initial.Snapshot(), nil, policy.Gate); !d.Required || d.Reasons[0] != "first_evaluation" {
		t.Fatalf("first gate = %+v", d)
	}
	baseline := initial.Snapshot()
	copyInitial := func() EvaluationContext {
		current := EvaluationContext{Slots: slices.Clone(initial.Slots)}
		current.Slots[0].Batches = slices.Clone(initial.Slots[0].Batches)
		return current
	}
	current := copyInitial()
	current.Slots[0].Qty--
	current.Slots[0].Batches[0].Qty--
	if d := ShouldEvaluate(current.Snapshot(), &baseline, policy.Gate); d.Required || d.Deltas.InventoryUnits != 1 {
		t.Fatalf("subthreshold gate = %+v", d)
	}
	current.Slots[0].Qty--
	current.Slots[0].Batches[0].Qty--
	if d := ShouldEvaluate(current.Snapshot(), &baseline, policy.Gate); !d.Required || d.Deltas.InventoryUnits != 2 {
		t.Fatalf("cumulative inventory gate = %+v", d)
	}
	current = copyInitial()
	current.Slots[0].Batches[0].UnitCost++
	if d := ShouldEvaluate(current.Snapshot(), &baseline, policy.Gate); d.Deltas.InventoryUnits != 16 {
		t.Fatalf("batch key replacement must count both adjustments: %+v", d)
	}
	current = copyInitial()
	current.Slots[0].ExpiryRisk = "critical"
	if d := ShouldEvaluate(current.Snapshot(), &baseline, policy.Gate); !d.Required {
		t.Fatalf("critical expiry crossing was skipped: %+v", d)
	}
	current.Slots[0].Qty = 0
	current.Slots[0].SellableQty = 0
	current.Slots[0].Batches = nil
	current.Slots[0].ExpiryRisk = "empty"
	empty := current.Snapshot()
	if d := ShouldEvaluate(empty, &baseline, policy.Gate); !d.Required || !slices.Contains(d.Reasons, "stockout:sku-water") {
		t.Fatalf("new stockout was skipped: %+v", d)
	}
	if d := ShouldEvaluate(empty, &empty, policy.Gate); d.Required {
		t.Fatalf("unchanged stockout reopened the gate: %+v", d)
	}
	current.Slots[0].PendingQty = 1
	if d := ShouldEvaluate(current.Snapshot(), &empty, policy.Gate); !d.Required || !slices.Contains(d.Reasons, "pending_supply_changed:sku-water") {
		t.Fatalf("new supply during stockout was skipped: %+v", d)
	}
	if d := ShouldEvaluate(baseline, &empty, policy.Gate); !d.Required || !slices.Contains(d.Reasons, "stockout_resolved:sku-water") {
		t.Fatalf("restored stock was skipped: %+v", d)
	}
	current = copyInitial()
	current.Slots[0].Enabled = false
	unavailable := current.Snapshot()
	if d := ShouldEvaluate(baseline, &unavailable, policy.Gate); !d.Required || !slices.Contains(d.Reasons, "slot_available:sku-water") {
		t.Fatalf("recovered slot was skipped: %+v", d)
	}
}

func TestCommercialGateComparesSKUThresholdsInclusively(t *testing.T) {
	p := DefaultPolicy().Gate
	baseline := GateSnapshot{SKUs: []GateSKU{{SKUID: "water", Qty: 4, ExpiryRisk: "fresh", MarginBPS: 3000}}}
	cases := []struct {
		name      string
		reason    string
		threshold int64
		change    func(*GateSKU, int64)
	}{
		{"demand", "demand_or_velocity_changed:water", p.DemandUnits, func(s *GateSKU, n int64) { s.Demand += n }},
		{"outflow velocity", "demand_or_velocity_changed:water", p.VelocityMilli, func(s *GateSKU, n int64) { s.Outflow += n }},
		{"inflow velocity", "demand_or_velocity_changed:water", p.VelocityMilli, func(s *GateSKU, n int64) { s.Inflow += n }},
		{"pending supply", "pending_supply_changed:water", p.PendingUnits, func(s *GateSKU, n int64) { s.PendingQty += n }},
		{"gross profit", "sku_profitability_changed:water", p.ProfitMinor, func(s *GateSKU, n int64) { s.GrossProfit -= n }},
		{"effective margin", "sku_profitability_changed:water", p.MarginBPS, func(s *GateSKU, n int64) { s.MarginBPS -= n }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current := GateSnapshot{SKUs: append([]GateSKU(nil), baseline.SKUs...)}
			tc.change(&current.SKUs[0], tc.threshold-1)
			if gate := ShouldEvaluate(current, &baseline, p); gate.Required {
				t.Fatalf("just below threshold: %+v", gate)
			}
			tc.change(&current.SKUs[0], 1)
			if gate := ShouldEvaluate(current, &baseline, p); !gate.Required || gate.Reasons[0] != tc.reason {
				t.Fatalf("exact threshold: %+v", gate)
			}
		})
	}
}
