package evaluation

import (
	"time"

	"vending/internal/domain"
)

func (s SKUContext) operational() bool {
	return s.Enabled && s.Health == domain.HealthHealthy
}

func eligibleSpecialists(shared EvaluationContext, policy CommercialPolicy, initialReview bool) AgentEligibility {
	var result AgentEligibility
	orderQtyNeeded := policy.Procurement.MinQty
	minimumPromoEnd := shared.ObservedAt.Add(time.Duration(policy.Pricing.MinimumPromotionMinutes) * time.Minute)
	for _, slot := range shared.Slots {
		if !slot.operational() {
			continue
		}
		firstExpiry, atRisk := slot.sellableExpiry(shared.ObservedAt)
		if initialReview || slot.DemandUnits > 0 || slot.SellableQty <= 1 || atRisk {
			room := max(0, max(0, slot.Capacity-slot.Qty)-slot.PendingQty)
			orderQtyNeeded -= min(orderQtyNeeded, room)
		}
		if slot.SellableQty <= 0 {
			continue
		}
		pricingSignal := initialReview || slot.DemandUnits > 0 || atRisk || slot.DiscountBPS > 0 ||
			slot.EffectiveMarginBPS < policy.Pricing.MinimumMarginBPS || slot.SellingPriceMinor > slot.BasePriceMinor ||
			slot.PriceCeilingMinor == nil || slot.HighestCostMinor == nil
		result.Margin = result.Margin || pricingSignal && canChangeBasePrice(slot, policy.Pricing)
		result.Promotion = result.Promotion || slot.DiscountBPS > 0 ||
			(atRisk && !firstExpiry.Before(minimumPromoEnd) && canAddDiscount(slot, policy.Pricing))
	}
	result.Procurement = orderQtyNeeded == 0
	return result
}

func canChangeBasePrice(slot SKUContext, policy PricingPolicy) bool {
	if slot.PriceCeilingMinor == nil || slot.HighestCostMinor == nil {
		return true
	}
	ceiling, cost := *slot.PriceCeilingMinor, *slot.HighestCostMinor
	lowest, highest := int64(1), ceiling
	if slot.BasePriceMinor > 0 {
		step := scaledRatio(slot.BasePriceMinor, policy.MaximumPriceChangeBPS, 10_000)
		lowest = max(lowest, slot.BasePriceMinor-step)
		highest = slot.BasePriceMinor + min(step, ceiling-slot.BasePriceMinor)
	}
	if highest < lowest || marginBPS(highest, cost) < policy.MinimumMarginBPS {
		return false
	}
	return highest != slot.SellingPriceMinor || (lowest < highest && marginBPS(highest-1, cost) >= policy.MinimumMarginBPS)
}

func canAddDiscount(slot SKUContext, policy PricingPolicy) bool {
	if policy.MaximumDiscountBPS == 0 {
		return false
	}
	if slot.PriceCeilingMinor == nil || slot.HighestCostMinor == nil {
		return true
	}
	// Even the highest legal base price must support at least a one-basis-point discount.
	price := domain.DiscountedPrice(*slot.PriceCeilingMinor, 1)
	return price > 0 && marginBPS(price, *slot.HighestCostMinor) >= policy.MinimumMarginBPS
}

func (slot SKUContext) sellableExpiry(now time.Time) (time.Time, bool) {
	var first time.Time
	var atRisk bool
	for _, batch := range slot.Batches {
		if batch.Qty <= batch.ReservedQty || !batch.ExpiresAt.After(now) {
			continue
		}
		if first.IsZero() || batch.ExpiresAt.Before(first) {
			first = batch.ExpiresAt
		}
		atRisk = atRisk || batch.ExpiryRisk == "near" || batch.ExpiryRisk == "critical"
	}
	return first, atRisk
}
