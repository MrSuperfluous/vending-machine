package evaluation

import (
	"context"
	"slices"
	"strings"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
)

func reconcile(ctx context.Context, input AgentInput, margin specialistResponse[marginAdvice], promotion specialistResponse[promoAdvice],
	correction []ValidationIssue, emit evidenceWriter) (Recommendations, error) {
	started := time.Now()
	_, reconciliation := observability.StartSpan(ctx, "reconciliation")
	marginBySKU := make(map[string]marginAdvice, len(margin.SKUs))
	for _, sku := range margin.SKUs {
		marginBySKU[sku.SKUID] = sku
	}
	promotionBySKU := make(map[string]promoAdvice, len(promotion.SKUs))
	for _, sku := range promotion.SKUs {
		promotionBySKU[sku.SKUID] = sku
	}
	rec := Recommendations{
		Pricing:       make([]PriceRecommendation, 0, len(input.SKUIDs)),
		MarginSummary: margin.Summary, PromotionSummary: promotion.Summary,
	}
	for _, sku := range input.SKUIDs {
		rec.Pricing = append(rec.Pricing, combinePrice(sku, input.CurrentPricing[sku], marginBySKU[sku], promotionBySKU[sku]))
	}
	reconciliation.End(observability.SpanCompleted, observability.SpanMetadata{})
	if err := emit(AgentEvidence{StepType: "reconciliation", DurationMS: time.Since(started).Milliseconds(),
		Input:  map[string]any{"margin": margin, "promotion": promotion, "validation": correction},
		Output: rec.Pricing}); err != nil {
		return Recommendations{}, err
	}
	return rec, nil
}

func combinePrice(sku string, current CurrentPrice, margin marginAdvice, promo promoAdvice) PriceRecommendation {
	rec := PriceRecommendation{
		SKUID: sku, SellingPriceMinor: current.SellingPriceMinor, DiscountBPS: current.DiscountBPS,
		ChangePrice: margin.ChangePrice, ChangePromotion: promo.ChangePromotion,
	}
	reasons := make([]string, 0, 2)
	if margin.ChangePrice {
		rec.SellingPriceMinor = margin.SellingPriceMinor
		rec.EstimatedProfitImpactMinor = margin.EstimatedProfitImpactMinor
		reasons = append(reasons, margin.Rationale)
	}
	if promo.ChangePromotion {
		rec.DiscountBPS, rec.PromotionMinutes = promo.DiscountBPS, promo.PromotionMinutes
		rec.EstimatedProfitImpactMinor = promo.EstimatedProfitImpactMinor
		reasons = append(reasons, promo.Rationale)
	}
	rec.Rationale = strings.Join(reasons, " ")
	base := rec.SellingPriceMinor
	if current.PriceCeilingMinor != nil {
		base = min(base, *current.PriceCeilingMinor)
	}
	rec.EffectivePriceMinor = effectiveAgentPrice(base, rec.DiscountBPS)
	return rec
}

func effectiveAgentPrice(price, discount int64) int64 {
	if price < 0 || discount < 0 || discount > 10_000 {
		return 0
	}
	return domain.DiscountedPrice(price, discount)
}

func (a *CommercialAgents) Correct(ctx context.Context, input AgentInput, current Recommendations, issues []ValidationIssue,
	emit func(AgentEvidence) error) (Recommendations, error) {
	if len(issues) == 0 {
		return current, nil
	}
	if err := verifyAgentInput(input); err != nil {
		return Recommendations{}, err
	}
	margin, promo, procurement := previousSpecialists(input.SKUIDs, current)
	pricingIssues, promoIssues, orderIssues := classifyIssues(issues)
	var requests []roleRequest
	if len(pricingIssues) > 0 && (input.Eligibility == nil || input.Eligibility.Margin) {
		requests = append(requests, roleRequest{Role: AgentMargin, Phase: "correct_validation", Input: input,
			Own: margin, Peer: promo, Pricing: current.Pricing, Validation: pricingIssues})
	}
	if len(promoIssues) > 0 && (input.Eligibility == nil || input.Eligibility.Promotion) {
		requests = append(requests, roleRequest{Role: AgentPromotion, Phase: "correct_validation", Input: input,
			Own: promo, Peer: margin, Pricing: current.Pricing, Validation: promoIssues})
	}
	if err := recordHandoffs(ctx, requests, emit); err != nil {
		return Recommendations{}, err
	}
	previousPricing := current.Pricing
	if len(requests) > 0 {
		pricing, err := a.runPricingRoles(ctx, requests, roleReply{Margin: margin, Promotion: promo}, emit)
		if err != nil {
			return Recommendations{}, err
		}
		reconciled, err := reconcile(ctx, input, pricing.Margin, pricing.Promotion, issues, emit)
		if err != nil {
			return Recommendations{}, err
		}
		current.Pricing = reconciled.Pricing
		current.MarginSummary = reconciled.MarginSummary
		current.PromotionSummary = reconciled.PromotionSummary
	}
	if (input.Eligibility != nil && !input.Eligibility.Procurement) ||
		(len(orderIssues) == 0 && slices.EqualFunc(previousPricing, current.Pricing, samePricingTerms)) {
		return current, nil
	}
	return a.reviseProcurement(ctx, input, current, &procurement, orderIssues, emit)
}

func samePricingTerms(left, right PriceRecommendation) bool {
	return left.SKUID == right.SKUID && left.ChangePrice == right.ChangePrice && left.SellingPriceMinor == right.SellingPriceMinor &&
		left.ChangePromotion == right.ChangePromotion && left.DiscountBPS == right.DiscountBPS &&
		left.PromotionMinutes == right.PromotionMinutes && left.EffectivePriceMinor == right.EffectivePriceMinor
}

func classifyIssues(issues []ValidationIssue) (margin, promo, order []ValidationIssue) {
	for _, issue := range issues {
		switch issue.Agent {
		case AgentMargin:
			margin = append(margin, issue)
		case AgentPromotion:
			promo = append(promo, issue)
		case AgentProcurement, "order":
			order = append(order, issue)
		default:
			margin, promo = append(margin, issue), append(promo, issue)
		}
	}
	return margin, promo, order
}

func previousSpecialists(skus []string, rec Recommendations) (specialistResponse[marginAdvice],
	specialistResponse[promoAdvice], specialistResponse[OrderRecommendation]) {
	margin := specialistResponse[marginAdvice]{Summary: rec.MarginSummary}
	promo := specialistResponse[promoAdvice]{Summary: rec.PromotionSummary}
	procurement := specialistResponse[OrderRecommendation]{Summary: rec.ProcurementSummary}
	for _, price := range rec.Pricing {
		margin.SKUs = append(margin.SKUs, marginAdvice{
			price.SKUID, price.ChangePrice, price.SellingPriceMinor, price.Rationale, price.EstimatedProfitImpactMinor,
		})
		promo.SKUs = append(promo.SKUs, promoAdvice{
			price.SKUID, price.ChangePromotion, price.DiscountBPS, price.PromotionMinutes, price.Rationale, price.EstimatedProfitImpactMinor,
		})
	}
	for _, sku := range skus {
		index := slices.IndexFunc(rec.Order, func(item OrderRecommendation) bool { return item.SKUID == sku })
		item := OrderRecommendation{SKUID: sku}
		if index >= 0 {
			item = rec.Order[index]
		}
		procurement.SKUs = append(procurement.SKUs, item)
	}
	return margin, promo, procurement
}
