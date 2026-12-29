package service

import (
	"context"
	"fmt"
	"time"

	"vending/internal/domain"
)

type SlotView struct {
	ID                  string        `json:"id"`
	Code                string        `json:"code"`
	SKUID               string        `json:"sku_id"`
	SKUName             string        `json:"sku_name"`
	Health              domain.Health `json:"health"`
	Enabled             bool          `json:"enabled"`
	Capacity            int64         `json:"capacity"`
	Qty                 int64         `json:"qty"`
	ReservedQty         int64         `json:"reserved_qty"`
	SellableQty         int64         `json:"sellable_qty"`
	MRPMinor            *int64        `json:"mrp_minor"`
	SellingPriceMinor   int64         `json:"selling_price_minor"`
	EffectivePriceMinor int64         `json:"effective_price_minor"`
	DiscountBPS         int64         `json:"discount_bps"`
	PromotionEndsAt     *time.Time    `json:"promotion_ends_at,omitempty"`
	PricingRunID        string        `json:"pricing_run_id,omitempty"`
	FaultCount          int64         `json:"fault_count"`
	Available           bool          `json:"available"`
	AvailabilityReason  string        `json:"availability_reason,omitempty"`
}

type ProfitView struct {
	RevenueMinor         int64 `json:"revenue_minor"`
	MerchandiseCOGSMinor int64 `json:"merchandise_cogs_minor"`
	FreightMinor         int64 `json:"freight_minor"`
	InventoryLossMinor   int64 `json:"inventory_loss_minor"`
	NetProfitMinor       int64 `json:"net_profit_minor"`
}

type StateView struct {
	Slots  []SlotView `json:"slots"`
	Profit ProfitView `json:"profit"`
}

func (s *Service) State(ctx context.Context) (StateView, error) {
	var result StateView
	err := s.store.Read(ctx, func(tx Repository) error {
		slots, err := tx.Slots(ctx)
		if err != nil {
			return fmt.Errorf("read machine slots: %w", err)
		}
		profit, err := tx.Profit(ctx)
		if err != nil {
			return fmt.Errorf("read machine profit: %w", err)
		}

		now := s.now().UTC()
		result.Slots = make([]SlotView, 0, len(slots))
		for _, slot := range slots {
			result.Slots = append(result.Slots, slotView(slot, now))
		}
		result.Profit = ProfitView{
			RevenueMinor: profit.RevenueMinor, MerchandiseCOGSMinor: profit.MerchandiseCOGSMinor,
			FreightMinor: profit.FreightMinor, InventoryLossMinor: profit.InventoryLossMinor, NetProfitMinor: profit.NetProfitMinor,
		}
		return nil
	})
	return result, err
}

func slotView(slot domain.Slot, now time.Time) SlotView {
	reason := availabilityReason(slot, now)
	var printedMRP *int64
	if ceiling, _, found := slot.PricingLimitsAt(now); found {
		printedMRP = &ceiling
	}
	return SlotView{
		ID: slot.ID, Code: slot.Code, SKUID: slot.SKUID, SKUName: slot.SKUName,
		Health: slot.Health, Enabled: slot.Enabled, Capacity: slot.Capacity, Qty: slot.Qty,
		ReservedQty: slot.ReservedQty, SellableQty: slot.SellableQtyAt(now), MRPMinor: printedMRP, SellingPriceMinor: slot.BasePriceAt(now),
		EffectivePriceMinor: slot.PriceAt(now), DiscountBPS: slot.DiscountAt(now),
		PromotionEndsAt: slot.PromotionEndsAt, PricingRunID: slot.PricingRunID, FaultCount: slot.FaultCount,
		Available: reason == "", AvailabilityReason: reason,
	}
}

func availabilityReason(slot domain.Slot, now time.Time) string {
	if reason := slotSafetyReason(slot); reason != "" {
		return reason
	}
	if slot.AvailableAt(now) {
		return ""
	}
	if slot.UnreservedQty() <= 0 {
		return "slot_empty"
	}
	return "slot_expired"
}

func slotSafetyReason(slot domain.Slot) string {
	switch {
	case !slot.Enabled:
		return "slot_disabled"
	case slot.Health == domain.HealthLocked:
		return "slot_locked"
	case slot.Health != domain.HealthHealthy:
		return "slot_blocked"
	default:
		return ""
	}
}
