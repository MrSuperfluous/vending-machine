package domain

import "time"

type Health string

const (
	HealthHealthy Health = "healthy"
	HealthBlocked Health = "blocked"
	HealthLocked  Health = "locked"
)

type Slot struct {
	ID, Code, SKUID, SKUName string
	Health                   Health
	Enabled                  bool
	Capacity, Qty            int64
	ReservedQty              int64
	MRPMinor                 int64
	SellingPriceMinor        int64
	CostPriceMinor           int64
	ExpiresAt                *time.Time
	Batches                  []Batch
	DiscountBPS              int64
	PromotionEndsAt          *time.Time
	FaultCount, Version      int64
	PricingRunID             string
	CreatedAt, UpdatedAt     time.Time
}

func (s Slot) UnreservedQty() int64 { return s.Qty - s.ReservedQty }

func (s Slot) AvailableAt(now time.Time) bool {
	return s.Enabled && s.Health == HealthHealthy && s.SellableQtyAt(now) > 0
}

func (s Slot) PriceAt(now time.Time) int64 {
	return DiscountedPrice(s.BasePriceAt(now), s.DiscountAt(now))
}

// BasePriceAt is the single pre-promotion price that all sellable units can use.
func (s Slot) BasePriceAt(now time.Time) int64 {
	ceiling, _, ok := s.PricingLimitsAt(now)
	if !ok {
		return s.SellingPriceMinor
	}
	return min(s.SellingPriceMinor, ceiling)
}

func DiscountedPrice(price, discountBPS int64) int64 {
	// Split the calculation so that intermediate values fit in int64.
	factor := 10_000 - discountBPS
	return (price/10_000)*factor + ((price%10_000)*factor+5_000)/10_000
}

func (s Slot) DiscountAt(now time.Time) int64 {
	if s.DiscountBPS <= 0 || s.PromotionEndsAt == nil || !now.Before(*s.PromotionEndsAt) {
		return 0
	}
	return min(s.DiscountBPS, 10_000)
}
