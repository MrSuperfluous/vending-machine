package service

import (
	"context"
	"fmt"
	"time"
)

type BatchView struct {
	ID             string    `json:"id"`
	Qty            int64     `json:"qty"`
	ReservedQty    int64     `json:"reserved_qty"`
	MRPMinor       int64     `json:"mrp_minor"`
	CostPriceMinor int64     `json:"cost_price_minor"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type InventorySlot struct {
	SlotID  string      `json:"slot_id"`
	SKUID   string      `json:"sku_id"`
	SKUName string      `json:"sku_name"`
	Batches []BatchView `json:"batches"`
}

type InventoryView struct {
	Slots []InventorySlot `json:"slots"`
}

func (s *Service) Inventory(ctx context.Context) (InventoryView, error) {
	var result InventoryView
	err := s.store.Read(ctx, func(tx Repository) error {
		slots, err := tx.Slots(ctx)
		if err != nil {
			return fmt.Errorf("read owner inventory: %w", err)
		}
		result.Slots = make([]InventorySlot, 0, len(slots))
		for _, slot := range slots {
			batches := make([]BatchView, 0, len(slot.Batches))
			for _, batch := range slot.Batches {
				if batch.Qty == 0 {
					continue
				}
				batches = append(batches, BatchView{
					ID: batch.ID, Qty: batch.Qty, ReservedQty: batch.ReservedQty, MRPMinor: batch.MRPMinor,
					CostPriceMinor: batch.CostPriceMinor, ExpiresAt: batch.ExpiresAt,
				})
			}
			result.Slots = append(result.Slots, InventorySlot{
				SlotID: slot.ID, SKUID: slot.SKUID, SKUName: slot.SKUName, Batches: batches,
			})
		}
		return nil
	})
	return result, err
}
