package domain

import (
	"testing"
	"time"
)

func TestPriceAt(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	end := now.Add(time.Hour)
	slot := Slot{SellingPriceMinor: 101, MRPMinor: 105, DiscountBPS: 5000, PromotionEndsAt: &end}
	if got := slot.PriceAt(now); got != 51 {
		t.Errorf("active promotion rounded half-up to %d paise, want 51", got)
	}
	if got := slot.PriceAt(end); got != 101 {
		t.Errorf("price at promotion end = %d, want 101", got)
	}
	slot.DiscountBPS = 10_000
	if got := slot.PriceAt(now); got != 0 {
		t.Errorf("fully discounted price = %d, want 0", got)
	}
}

func TestAvailableAt(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Hour)
	healthy := Slot{Enabled: true, Health: HealthHealthy, Qty: 2, ReservedQty: 1, ExpiresAt: &expiry}
	cases := []struct {
		name string
		edit func(*Slot)
		now  time.Time
		want bool
	}{
		{"available", func(*Slot) {}, now, true},
		{"blocked", func(s *Slot) { s.Health = HealthBlocked }, now, false},
		{"locked", func(s *Slot) { s.Health = HealthLocked }, now, false},
		{"disabled", func(s *Slot) { s.Enabled = false }, now, false},
		{"reserved", func(s *Slot) { s.ReservedQty = 2 }, now, false},
		{"expiry boundary", func(*Slot) {}, expiry, false},
		{"missing expiry", func(s *Slot) { s.ExpiresAt = nil }, now, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slot := healthy
			tc.edit(&slot)
			if got := slot.AvailableAt(tc.now); got != tc.want {
				t.Errorf("available = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestMixedBatchEligibilityAndPricing(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	promotionEnd := now.Add(time.Hour)
	slot := Slot{
		Enabled: true, Health: HealthHealthy, SellingPriceMinor: 3500,
		DiscountBPS: 1000, PromotionEndsAt: &promotionEnd,
		Batches: []Batch{
			{ID: "later", Qty: 2, MRPMinor: 3200, CostPriceMinor: 1900, ExpiresAt: now.Add(3 * time.Hour)},
			{ID: "first", Qty: 2, ReservedQty: 1, MRPMinor: 3500, CostPriceMinor: 1300, ExpiresAt: now.Add(time.Hour)},
			{ID: "same-expiry", Qty: 1, MRPMinor: 3600, CostPriceMinor: 1300, ExpiresAt: now.Add(time.Hour)},
			{ID: "reserved", Qty: 1, ReservedQty: 1, MRPMinor: 1000, CostPriceMinor: 2200, ExpiresAt: now.Add(time.Minute)},
			{ID: "expired", Qty: 4, MRPMinor: 500, CostPriceMinor: 3000, ExpiresAt: now},
		},
	}
	batch, ok := slot.NextBatchAt(now)
	if !ok || batch.ID != "first" || slot.SellableQtyAt(now) != 4 || !slot.AvailableAt(now) {
		t.Fatalf("first batch = %q (%t), sellable units = %d", batch.ID, ok, slot.SellableQtyAt(now))
	}
	ceiling, cost, ok := slot.PricingLimitsAt(now)
	if !ok || ceiling != 3200 || cost != 1900 || slot.BasePriceAt(now) != 3200 || slot.PriceAt(now) != 2880 {
		t.Fatalf("ceiling = %d, cost = %d, base = %d, effective = %d", ceiling, cost, slot.BasePriceAt(now), slot.PriceAt(now))
	}
	batch, ok = slot.NextBatchAt(promotionEnd)
	if !ok || batch.ID != "later" || slot.SellableQtyAt(promotionEnd) != 2 || slot.PriceAt(promotionEnd) != 3200 {
		t.Fatalf("after expiry: first batch = %q (%t), sellable units = %d, price = %d", batch.ID, ok,
			slot.SellableQtyAt(promotionEnd), slot.PriceAt(promotionEnd))
	}
}
