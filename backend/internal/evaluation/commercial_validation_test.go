package evaluation

import (
	"slices"
	"testing"
	"time"

	"vending/internal/domain"
)

func TestCombinedPricingUsesAllSellableBatches(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(24 * time.Hour)
	slot := domain.Slot{
		SKUID: "water", Enabled: true, Health: domain.HealthHealthy, Qty: 6, ExpiresAt: &expiry,
		MRPMinor: 1250, SellingPriceMinor: 1000, CostPriceMinor: 500,
		Batches: []domain.Batch{
			{Qty: 2, ExpiresAt: expiry, MRPMinor: 1250, CostPriceMinor: 500},
			{Qty: 2, ExpiresAt: expiry.Add(time.Hour), MRPMinor: 1050, CostPriceMinor: 840},
			{Qty: 2, ExpiresAt: now, MRPMinor: 750, CostPriceMinor: 1200},
		},
	}
	policy := DefaultPolicy().Pricing
	proposed := PriceRecommendation{SKUID: "water", ChangePrice: true, SellingPriceMinor: 1100}
	_, issues := validatePrice(slot, proposed, now, policy)
	if !slices.ContainsFunc(issues, func(issue ValidationIssue) bool { return issue.Code == "selling_price_range" }) {
		t.Fatalf("price exceeding an active batch's printed MRP was accepted: %+v", issues)
	}
	proposed.SellingPriceMinor, proposed.ChangePromotion, proposed.DiscountBPS, proposed.PromotionMinutes = 1000, true, 1000, 60
	_, issues = validatePrice(slot, proposed, now, policy)
	if !slices.ContainsFunc(issues, func(issue ValidationIssue) bool { return issue.Code == "minimum_margin" }) {
		t.Fatalf("promotion falling below the required margin on an active batch was accepted: %+v", issues)
	}
	proposed.DiscountBPS = 100
	next, issues := validatePrice(slot, proposed, now, policy)
	if len(issues) != 0 || next.EffectivePriceMinor != 990 || next.MarginBPS != 1515 {
		t.Fatalf("an expired batch affected valid pricing: %+v, %+v", next, issues)
	}
}

func TestCombinedRecommendationValidatesMarginAfterDiscount(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(48 * time.Hour)
	slot := domain.Slot{
		SKUID: "water", Enabled: true, Health: domain.HealthHealthy, Qty: 4, ExpiresAt: &expiry,
		MRPMinor: 1250, SellingPriceMinor: 1000, CostPriceMinor: 790,
	}
	policy := DefaultPolicy().Pricing
	policy.MaximumPriceChangeBPS = 2500
	combined := PriceRecommendation{SKUID: "water", ChangePrice: true, SellingPriceMinor: 950,
		ChangePromotion: true, DiscountBPS: 500, PromotionMinutes: 60}
	_, issues := validatePrice(slot, combined, now, policy)
	if len(issues) != 2 || issues[0].Code != "minimum_margin" || issues[1].Code != "minimum_margin" {
		t.Fatalf("expected a combined margin conflict for both agents, got %+v", issues)
	}
	combined.DiscountBPS = 100
	next, issues := validatePrice(slot, combined, now, policy)
	if len(issues) != 0 || next.EffectivePriceMinor != 941 {
		t.Fatalf("valid combined recommendation = %+v, issues = %+v", next, issues)
	}
}
