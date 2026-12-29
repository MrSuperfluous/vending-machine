package evaluation

import (
	"time"

	"vending/internal/domain"
)

type priceState struct {
	SellingPriceMinor   int64      `json:"selling_price_minor"`
	BasePriceMinor      int64      `json:"original_selling_price_minor"`
	EffectivePriceMinor int64      `json:"effective_price_minor"`
	DiscountBPS         int64      `json:"discount_bps"`
	PromotionEndsAt     *time.Time `json:"promotion_ends_at"`
	MarginBPS           int64      `json:"effective_margin_bps"`
}

func slotPriceState(s domain.Slot, now time.Time) priceState {
	base := s.BasePriceAt(now)
	effective := domain.DiscountedPrice(base, s.DiscountAt(now))
	_, highestCost, hasSellable := s.PricingLimitsAt(now)
	state := priceState{
		SellingPriceMinor: s.SellingPriceMinor, BasePriceMinor: base, EffectivePriceMinor: effective,
		DiscountBPS: s.DiscountBPS, PromotionEndsAt: s.PromotionEndsAt,
	}
	if hasSellable {
		state.MarginBPS = marginBPS(effective, highestCost)
	}
	return state
}

func validatePrice(s domain.Slot, p PriceRecommendation, now time.Time, policy PricingPolicy) (priceState, []ValidationIssue) {
	prior := slotPriceState(s, now)
	next := prior
	ceiling, highestCost, hasSellable := s.PricingLimitsAt(now)
	var issues []ValidationIssue
	if !s.AvailableAt(now) {
		issues = appendPriceIssues(issues, p, "unsafe_inventory", "Price changes require enabled, healthy, unexpired stock")
	}
	if p.ChangePrice {
		next.SellingPriceMinor = p.SellingPriceMinor
		if p.SellingPriceMinor <= 0 || (hasSellable && p.SellingPriceMinor > ceiling) {
			issues = append(issues, ValidationIssue{AgentMargin, p.SKUID, "selling_price_range", "Selling price must be positive and within the lowest sellable printed MRP"})
		} else if !withinPriceChange(prior.BasePriceMinor, p.SellingPriceMinor, policy.MaximumPriceChangeBPS) {
			issues = append(issues, ValidationIssue{AgentMargin, p.SKUID, "selling_price_change", "The selling-price change exceeds its limit"})
		}
	}
	if p.ChangePromotion {
		var issue *ValidationIssue
		next.DiscountBPS, next.PromotionEndsAt, issue = validatePromotion(s, p, now, policy)
		if issue != nil {
			issues = append(issues, *issue)
		}
	}
	active := next.DiscountBPS
	if active < 0 || active > 10_000 || next.PromotionEndsAt == nil || !now.Before(*next.PromotionEndsAt) {
		active = 0
	}
	if !p.ChangePromotion && active > policy.MaximumDiscountBPS {
		issues = append(issues, ValidationIssue{AgentPromotion, p.SKUID, "discount_limit", "The active discount must be brought within the permitted range"})
	}
	next.BasePriceMinor = max(0, next.SellingPriceMinor)
	if hasSellable {
		next.BasePriceMinor = min(next.BasePriceMinor, ceiling)
	}
	next.EffectivePriceMinor = domain.DiscountedPrice(next.BasePriceMinor, active)
	next.MarginBPS = marginBPS(next.EffectivePriceMinor, highestCost)
	if next.EffectivePriceMinor <= 0 {
		issues = appendPriceIssues(issues, p, "effective_price_positive", "The combined effective price must be positive")
	} else if hasSellable && next.MarginBPS < policy.MinimumMarginBPS {
		issues = appendPriceIssues(issues, p, "minimum_margin", "The effective margin falls below the minimum on a sellable batch")
	}
	if next.EffectivePriceMinor > 0 && !withinPriceChange(prior.EffectivePriceMinor, next.EffectivePriceMinor, policy.MaximumPriceChangeBPS) {
		issues = appendPriceIssues(issues, p, "effective_price_change", "The combined effective-price change exceeds its limit")
	}
	return next, issues
}

func validatePromotion(s domain.Slot, p PriceRecommendation, now time.Time, policy PricingPolicy) (int64, *time.Time, *ValidationIssue) {
	switch {
	case p.DiscountBPS < 0 || p.DiscountBPS > policy.MaximumDiscountBPS:
		return p.DiscountBPS, nil, &ValidationIssue{AgentPromotion, p.SKUID, "discount_limit", "The discount is outside the permitted range"}
	case p.DiscountBPS == 0 && p.PromotionMinutes != 0:
		return 0, nil, &ValidationIssue{AgentPromotion, p.SKUID, "promotion_duration", "Clearing a promotion requires a zero duration"}
	case p.DiscountBPS == 0:
		return 0, nil, nil
	case p.PromotionMinutes < policy.MinimumPromotionMinutes || p.PromotionMinutes > policy.MaximumPromotionMinutes:
		return p.DiscountBPS, nil, &ValidationIssue{AgentPromotion, p.SKUID, "promotion_duration", "The promotion duration is outside the permitted range"}
	}
	end := now.Add(time.Duration(p.PromotionMinutes) * time.Minute)
	if batch, found := s.NextBatchAt(now); found && end.After(batch.ExpiresAt) {
		return p.DiscountBPS, &end, &ValidationIssue{AgentPromotion, p.SKUID, "promotion_after_expiry", "The promotion would outlast the first sellable batch expiry"}
	}
	return p.DiscountBPS, &end, nil
}

func withinPriceChange(prior, next, limit int64) bool {
	// A free price has no usable percentage denominator.
	return prior == 0 || difference(prior, next) <= scaledRatio(prior, limit, 10_000)
}

func appendPriceIssues(issues []ValidationIssue, p PriceRecommendation, code, message string) []ValidationIssue {
	if p.ChangePrice {
		issues = append(issues, ValidationIssue{AgentMargin, p.SKUID, code, message})
	}
	if p.ChangePromotion {
		issues = append(issues, ValidationIssue{AgentPromotion, p.SKUID, code, message})
	}
	return issues
}
