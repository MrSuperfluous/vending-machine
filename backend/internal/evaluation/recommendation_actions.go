package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"vending/internal/domain"
	"vending/internal/service"
)

type validationResult struct {
	Issues   []ValidationIssue
	Accepted []domain.EvaluationAction
	Rejected []domain.EvaluationAction
	Pricing  []domain.PricingChange
}

type actionValidation struct {
	Valid  bool              `json:"valid"`
	Issues []ValidationIssue `json:"issues,omitempty"`
}

func (r *validationResult) add(action domain.EvaluationAction) {
	if action.Status == domain.ActionRejected {
		r.Rejected = append(r.Rejected, action)
	} else {
		r.Accepted = append(r.Accepted, action)
	}
}

// This helper is limited to evidence structs with concrete, JSON-safe fields.
func evidenceJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func validateBatch(ctx context.Context, recommendations Recommendations, fresh ExecutionSnapshot, now time.Time,
	policy CommercialPolicy, supplier service.Supplier) (validationResult, error) {
	result := validationResult{Issues: []ValidationIssue{}}
	slots := make(map[string]domain.Slot, len(fresh.Slots))
	for _, slot := range fresh.Slots {
		slots[slot.SKUID] = slot
	}
	preparePricing(&result, recommendations.Pricing, slots, now, policy.Pricing)
	if len(recommendations.Order) == 0 {
		return result, nil
	}
	if len(result.Issues) > 0 {
		issue := ValidationIssue{AgentProcurement, "", "pricing_plan_not_validated", "Procurement requires a validated combined pricing strategy"}
		result.Issues = append(result.Issues, issue)
		result.add(domain.EvaluationAction{
			Kind: domain.ActionProcurement, Status: domain.ActionRejected, Proposed: evidenceJSON(recommendations.Order),
			Validation: evidenceJSON(actionValidation{Issues: []ValidationIssue{issue}}),
		})
		return result, nil
	}
	action, issues, err := procurementAction(ctx, recommendations.Order, fresh, slots, now, policy.Procurement, supplier)
	if err != nil {
		return result, err
	}
	result.Issues = append(result.Issues, issues...)
	result.add(action)
	return result, nil
}

func preparePricing(result *validationResult, items []PriceRecommendation, slots map[string]domain.Slot, now time.Time, policy PricingPolicy) {
	counts := make(map[string]int, len(items))
	for _, item := range items {
		if item.ChangePrice || item.ChangePromotion {
			counts[item.SKUID]++
		}
	}
	for _, item := range items {
		if !item.ChangePrice && !item.ChangePromotion {
			continue
		}
		var issues []ValidationIssue
		slot, exists := slots[item.SKUID]
		var next priceState
		switch {
		case !exists:
			issues = appendPriceIssues(issues, item, "unknown_sku", "The proposed SKU is not available")
		case counts[item.SKUID] > 1:
			issues = appendPriceIssues(issues, item, "conflicting_sku", "Only one combined strategy per SKU can be applied")
		default:
			next, issues = validatePrice(slot, item, now, policy)
		}
		result.Issues = append(result.Issues, issues...)
		result.recordPricing(item, slot, next, issues, now)
	}
}

func (r *validationResult) recordPricing(item PriceRecommendation, s domain.Slot, next priceState, issues []ValidationIssue, now time.Time) {
	action := domain.EvaluationAction{
		SKUID: s.SKUID, Status: domain.ActionRejected, Proposed: evidenceJSON(item),
		Validation: evidenceJSON(actionValidation{Valid: len(issues) == 0, Issues: issues}),
	}
	if s.SKUID != "" {
		action.Previous = evidenceJSON(slotPriceState(s, now))
	}
	valid := len(issues) == 0
	if valid {
		action.Status = domain.ActionCompleted
		action.Proposed = evidenceJSON(struct {
			Recommendation PriceRecommendation `json:"recommendation"`
			Combined       priceState          `json:"combined"`
		}{item, next})
	}
	estimate := boundedEstimate(item.EstimatedProfitImpactMinor)
	action.EstimatedProfitMinor = &estimate
	priceChanged := next.SellingPriceMinor != s.SellingPriceMinor
	promotionChanged := next.DiscountBPS != s.DiscountBPS || !equalTimes(next.PromotionEndsAt, s.PromotionEndsAt)
	if item.ChangePrice && (!valid || priceChanged) {
		action.Kind = domain.ActionPricing
		r.add(action)
		// Store the combined estimate on only one action per SKU.
		action.EstimatedProfitMinor = nil
	}
	if item.ChangePromotion && (!valid || promotionChanged) {
		action.Kind = domain.ActionPromotion
		r.add(action)
	}
	if valid && (priceChanged || promotionChanged) {
		base := s.BasePriceAt(now)
		activeDiscount := s.DiscountAt(now)
		r.Pricing = append(r.Pricing, domain.PricingChange{
			SKUID: item.SKUID, SlotVersion: s.Version, ExpectedBaseMinor: &base,
			ExpectedDiscountBPS: &activeDiscount, SellingPriceMinor: next.SellingPriceMinor,
			DiscountBPS: next.DiscountBPS, PromotionEndsAt: next.PromotionEndsAt,
		})
	}
}

func equalTimes(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func actionID(runID string, attempt, correction, number int) string {
	return fmt.Sprintf("%s:%d:action:%d:%d", runID, attempt, correction, number)
}

func boundedEstimate(minor int64) int64 {
	return min(max(minor, -1_000_000_000_000), 1_000_000_000_000)
}
