package evaluation

import (
	"context"
	"slices"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
	"vending/internal/service"
)

type supplyEvidence struct {
	SKUID    string `json:"sku_id"`
	Qty      int64  `json:"qty"`
	Pending  int64  `json:"pending_qty"`
	Capacity int64  `json:"capacity"`
}

func procurementAction(ctx context.Context, proposals []OrderRecommendation, fresh ExecutionSnapshot, slots map[string]domain.Slot,
	now time.Time, policy domain.ProcurementPolicy, supplier service.Supplier) (domain.EvaluationAction, []ValidationIssue, error) {
	items, basket, issues := procurementBasket(proposals, fresh.Pending, slots)
	var quote domain.SupplierQuote
	if len(issues) == 0 {
		key, err := domain.BasketKey(items)
		if err != nil {
			return domain.EvaluationAction{}, nil, err
		}
		if slices.Contains(fresh.BasketKeys, key) {
			issues = append(issues, ValidationIssue{AgentProcurement, "", "duplicate_proposal", "The same basket is already awaiting approval"})
		} else {
			quoteCtx, execution := observability.StartSpan(ctx, "supplier_quote")
			quote, err = supplier.Quote(quoteCtx, basket, now)
			execution.EndError(err, observability.SpanMetadata{Operation: "proposal_validation"})
			if err != nil {
				return domain.EvaluationAction{}, nil, err
			}
			if err := service.ValidateSupplierQuote(&quote, basket, now); err != nil {
				issues = append(issues, ValidationIssue{AgentProcurement, "", "invalid_supplier_quote", "The supplier did not return valid terms for the basket"})
			} else {
				for _, item := range service.ValidateProcurementPolicy(policy, items, quote, slots) {
					issues = append(issues, ValidationIssue{AgentProcurement, item.SKUID, item.Code, item.Message})
				}
			}
		}
	}

	action := domain.EvaluationAction{
		Kind: domain.ActionProcurement, Status: domain.ActionRejected,
		Previous: evidenceJSON(supplyBefore(items, slots, fresh.Pending)),
		Proposed: evidenceJSON(proposals), Validation: evidenceJSON(actionValidation{Valid: len(issues) == 0, Issues: issues}),
	}
	if len(issues) == 0 {
		action.Status = domain.ActionAwaitingApproval
		action.Proposed = evidenceJSON(domain.ProcurementProposal{Items: items, Quote: quote, QuotedAt: now})
		var estimate int64
		for _, proposal := range proposals {
			estimate += boundedEstimate(proposal.EstimatedProfitImpactMinor)
		}
		action.EstimatedProfitMinor = &estimate
	}
	return action, issues, nil
}

func supplyBefore(items []domain.ProcurementItem, slots map[string]domain.Slot, pending map[string]int64) []supplyEvidence {
	before := make([]supplyEvidence, 0, len(items))
	for _, item := range items {
		if slot, found := slots[item.SKUID]; found {
			before = append(before, supplyEvidence{item.SKUID, slot.Qty, pending[item.SKUID], slot.Capacity})
		}
	}
	return before
}

func procurementBasket(proposals []OrderRecommendation, pending map[string]int64, slots map[string]domain.Slot) (
	[]domain.ProcurementItem, []service.QuoteRequestItem, []ValidationIssue) {
	items := make([]domain.ProcurementItem, 0, len(proposals))
	basket := make([]service.QuoteRequestItem, 0, len(proposals))
	var issues []ValidationIssue
	seen := make(map[string]bool, len(proposals))
	for _, proposal := range proposals {
		sku := proposal.SKUID
		slot, found := slots[sku]
		switch {
		case !found:
			issues = append(issues, ValidationIssue{AgentProcurement, sku, "unknown_sku", "The order includes an unknown SKU"})
		case seen[sku]:
			issues = append(issues, ValidationIssue{AgentProcurement, sku, "duplicate_sku", "The order includes the same SKU more than once"})
		case proposal.Qty <= 0:
			issues = append(issues, ValidationIssue{AgentProcurement, sku, "quantity_limit", "Order quantities must be positive"})
		case proposal.Qty > slot.Capacity-slot.Qty-pending[sku]:
			issues = append(issues, ValidationIssue{AgentProcurement, sku, "capacity_exceeded", "Physical and pending stock leave insufficient capacity"})
		}
		seen[sku] = true
		items = append(items, domain.ProcurementItem{SKUID: sku, Qty: proposal.Qty})
		basket = append(basket, service.QuoteRequestItem{SKUID: sku, Qty: proposal.Qty, ReferenceUnitCostMinor: slot.CostPriceMinor})
	}
	return items, basket, issues
}
