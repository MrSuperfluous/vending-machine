package service

import (
	"math"

	"vending/internal/domain"
)

func ValidateProcurementPolicy(policy domain.ProcurementPolicy, items []domain.ProcurementItem,
	quote domain.SupplierQuote, slots map[string]domain.Slot) []domain.ValidationIssue {
	issues := []domain.ValidationIssue{}
	var qty int64
	for _, item := range items {
		if item.Qty <= 0 || item.Qty > math.MaxInt64-qty {
			return append(issues, domain.ValidationIssue{
				Code: "quantity_limit", SKUID: item.SKUID, Message: "An order item has an invalid quantity",
			})
		}
		qty += item.Qty
		slot, found := slots[item.SKUID]
		if !found {
			issues = append(issues, domain.ValidationIssue{
				Code: "unknown_sku", SKUID: item.SKUID, Message: "The order references an unknown SKU",
			})
			continue
		}
		if !slot.Enabled || slot.Health != domain.HealthHealthy {
			issues = append(issues, domain.ValidationIssue{
				Code: "unsafe_slot", SKUID: slot.SKUID, Message: "The slot is unavailable for replenishment",
			})
		}
	}
	if qty < policy.MinQty || qty > policy.MaxQty {
		issues = append(issues, domain.ValidationIssue{
			Code: "quantity_limit", Message: "Total order quantity is outside the permitted range",
		})
	}
	if quote.TotalMinor < policy.MinValueMinor || quote.TotalMinor > policy.MaxValueMinor {
		issues = append(issues, domain.ValidationIssue{
			Code: "value_limit", Message: "Order value including freight is outside the permitted range",
		})
	}
	if quote.DeliveryFeeMinor < 0 || quote.DeliveryFeeMinor > policy.MaxDeliveryFeeMinor {
		issues = append(issues, domain.ValidationIssue{
			Code: "delivery_fee_limit", Message: "The delivery fee is outside the permitted range",
		})
	}
	if quote.MinShelfLifeHours < policy.MinShelfLifeHours {
		issues = append(issues, domain.ValidationIssue{
			Code: "expiry_risk", Message: "The supplier guarantees insufficient shelf life at delivery",
		})
	}
	return issues
}
