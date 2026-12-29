package evaluation

import (
	"fmt"

	"vending/internal/domain"
)

type CommercialPolicy struct {
	Gate               GatePolicy               `json:"gate"`
	Pricing            PricingPolicy            `json:"pricing"`
	Procurement        domain.ProcurementPolicy `json:"procurement"`
	WindowHours        int64                    `json:"window_hours"`
	FeedbackWindowDays int64                    `json:"feedback_window_days"`
}

type GatePolicy struct {
	InventoryUnits      int64 `json:"inventory_units"`
	DemandUnits         int64 `json:"demand_units"`
	VelocityMilli       int64 `json:"velocity_milli_per_day"`
	PendingUnits        int64 `json:"pending_units"`
	ProfitMinor         int64 `json:"profit_minor"`
	MarginBPS           int64 `json:"margin_bps"`
	NearExpiryHours     int64 `json:"near_expiry_hours"`
	CriticalExpiryHours int64 `json:"critical_expiry_hours"`
}

type PricingPolicy struct {
	MaximumPriceChangeBPS   int64 `json:"maximum_price_change_bps"`
	MaximumDiscountBPS      int64 `json:"maximum_discount_bps"`
	MinimumMarginBPS        int64 `json:"minimum_margin_bps"`
	MinimumPromotionMinutes int64 `json:"minimum_promotion_minutes"`
	MaximumPromotionMinutes int64 `json:"maximum_promotion_minutes"`
}

func DefaultPolicy() CommercialPolicy {
	return CommercialPolicy{
		Gate: GatePolicy{
			InventoryUnits: 2, DemandUnits: 2, VelocityMilli: 2_000, PendingUnits: 1,
			ProfitMinor: 5000, MarginBPS: 300, NearExpiryHours: 72, CriticalExpiryHours: 24,
		},
		Pricing: PricingPolicy{
			MaximumPriceChangeBPS: 1_000, MaximumDiscountBPS: 2_000, MinimumMarginBPS: 1_500,
			MinimumPromotionMinutes: 15, MaximumPromotionMinutes: 4_320,
		},
		Procurement: domain.DefaultProcurementPolicy(), WindowHours: 24, FeedbackWindowDays: 14,
	}
}

func (p CommercialPolicy) Validate() error {
	if p.WindowHours < 1 || p.WindowHours > 720 || p.FeedbackWindowDays < 1 || p.FeedbackWindowDays > 90 {
		return fmt.Errorf("commercial history windows are outside allowed bounds")
	}
	g := p.Gate
	if min(g.InventoryUnits, g.DemandUnits, g.VelocityMilli, g.PendingUnits, g.ProfitMinor, g.MarginBPS) < 1 ||
		g.CriticalExpiryHours < 1 || g.NearExpiryHours < g.CriticalExpiryHours || g.NearExpiryHours > 720 {
		return fmt.Errorf("commercial gate requires positive thresholds and valid expiry windows")
	}
	price := p.Pricing
	if min(price.MaximumPriceChangeBPS, price.MaximumDiscountBPS, price.MinimumMarginBPS) < 0 ||
		max(price.MaximumPriceChangeBPS, price.MaximumDiscountBPS, price.MinimumMarginBPS) >= 10_000 ||
		price.MinimumPromotionMinutes < 1 || price.MaximumPromotionMinutes < price.MinimumPromotionMinutes ||
		price.MaximumPromotionMinutes > 43_200 {
		return fmt.Errorf("commercial pricing limits are invalid")
	}
	order := p.Procurement
	if order.MinQty < 1 || order.MaxQty < order.MinQty || order.MinValueMinor < 0 ||
		order.MaxValueMinor < order.MinValueMinor || order.MaxDeliveryFeeMinor < 0 ||
		order.MinShelfLifeHours < 0 || order.MinShelfLifeHours > 720 {
		return fmt.Errorf("commercial procurement limits are invalid")
	}
	return nil
}
