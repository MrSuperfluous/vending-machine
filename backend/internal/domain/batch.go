package domain

import "time"

type Batch struct {
	ID, SlotID, ReceivedOrderItemID string
	Qty, ReservedQty                int64
	MRPMinor, CostPriceMinor        int64
	ExpiresAt                       time.Time
}

func (b Batch) SellableQtyAt(now time.Time) int64 {
	if !b.ExpiresAt.After(now) {
		return 0
	}
	return b.Qty - b.ReservedQty
}

func (s Slot) InventoryBatches() []Batch {
	// A nil slice denotes a slot supplied in the legacy single-batch shape.
	if s.Batches != nil || s.Qty <= 0 || s.ExpiresAt == nil {
		return s.Batches
	}
	return []Batch{{SlotID: s.ID, Qty: s.Qty, ReservedQty: s.ReservedQty,
		MRPMinor: s.MRPMinor, CostPriceMinor: s.CostPriceMinor, ExpiresAt: *s.ExpiresAt}}
}

func (s Slot) SellableBatchesAt(now time.Time) []Batch {
	var sellable []Batch
	for _, batch := range s.InventoryBatches() {
		if batch.SellableQtyAt(now) > 0 {
			sellable = append(sellable, batch)
		}
	}
	return sellable
}

func (s Slot) SellableQtyAt(now time.Time) int64 {
	var qty int64
	for _, batch := range s.InventoryBatches() {
		qty += batch.SellableQtyAt(now)
	}
	return qty
}

func (s Slot) NextBatchAt(now time.Time) (Batch, bool) {
	var next Batch
	found := false
	for _, batch := range s.InventoryBatches() {
		if batch.SellableQtyAt(now) <= 0 {
			continue
		}
		if !found || batch.ExpiresAt.Before(next.ExpiresAt) ||
			(batch.ExpiresAt.Equal(next.ExpiresAt) && batch.ID < next.ID) {
			next, found = batch, true
		}
	}
	return next, found
}

// PricingLimitsAt bounds a single price and margin across all sellable units.
func (s Slot) PricingLimitsAt(now time.Time) (lowestMRP, highestCost int64, found bool) {
	for _, batch := range s.InventoryBatches() {
		if batch.SellableQtyAt(now) <= 0 {
			continue
		}
		if !found || batch.MRPMinor < lowestMRP {
			lowestMRP = batch.MRPMinor
		}
		highestCost = max(highestCost, batch.CostPriceMinor)
		found = true
	}
	return lowestMRP, highestCost, found
}
