package evaluation

import (
	"slices"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
)

func TestProcurementRequiresValidCombinedPricing(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(72 * time.Hour)
	snapshot := ExecutionSnapshot{Slots: []domain.Slot{{
		SKUID: "water", Enabled: true, Health: domain.HealthHealthy, Qty: 4, Capacity: 8, ExpiresAt: &expiry,
		MRPMinor: 1250, SellingPriceMinor: 1000, CostPriceMinor: 790,
	}}}
	recommendations := Recommendations{
		Pricing: []PriceRecommendation{{
			SKUID: "water", ChangePrice: true, SellingPriceMinor: 950,
			ChangePromotion: true, DiscountBPS: 500, PromotionMinutes: 60,
		}},
		Order: []OrderRecommendation{{SKUID: "water", Qty: 2}},
	}
	policy := DefaultPolicy()
	supplier := adapters.MockSupplier{DeliveryFeeMinor: 100}

	result, err := validateBatch(t.Context(), recommendations, snapshot, now, policy, supplier)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Accepted) != 0 || !slices.ContainsFunc(result.Rejected, func(action domain.EvaluationAction) bool {
		return action.Kind == domain.ActionProcurement && action.Status == domain.ActionRejected
	}) || !slices.ContainsFunc(result.Issues, func(issue ValidationIssue) bool {
		return issue.Agent == AgentProcurement && issue.Code == "pricing_plan_not_validated"
	}) {
		t.Fatalf("invalid combined pricing did not block procurement: %+v", result)
	}

	recommendations.Pricing[0].DiscountBPS = 100
	result, err = validateBatch(t.Context(), recommendations, snapshot, now, policy, supplier)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Issues) != 0 || !slices.ContainsFunc(result.Accepted, func(action domain.EvaluationAction) bool {
		return action.Kind == domain.ActionProcurement && action.Status == domain.ActionAwaitingApproval
	}) {
		t.Fatalf("valid combined pricing did not permit procurement approval: %+v", result)
	}
}
