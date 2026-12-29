package sqlite

import (
	"context"
	"fmt"

	"vending/internal/domain"
)

const slotColumns = `s.id, s.code, s.sku_id, k.name, s.health, s.enabled, s.capacity, s.qty,
	s.reserved_qty, s.mrp_minor, s.sku_price_minor, s.cost_price_minor, s.expires_at,
	s.discount_bps, s.promotion_ends_at, s.fault_count, s.version, s.created_at, s.updated_at, COALESCE(s.pricing_run_id, '')
	FROM slots s JOIN skus k ON k.id = s.sku_id`

func scanSlot(row scanner) (domain.Slot, error) {
	var slot domain.Slot
	var expires, promotionEnds, created, updated scanTime
	err := row.Scan(&slot.ID, &slot.Code, &slot.SKUID, &slot.SKUName, &slot.Health, &slot.Enabled,
		&slot.Capacity, &slot.Qty, &slot.ReservedQty, &slot.MRPMinor, &slot.SellingPriceMinor,
		&slot.CostPriceMinor, &expires, &slot.DiscountBPS, &promotionEnds, &slot.FaultCount, &slot.Version,
		&created, &updated, &slot.PricingRunID)
	slot.ExpiresAt, slot.PromotionEndsAt = expires.pointer(), promotionEnds.pointer()
	slot.CreatedAt, slot.UpdatedAt = created.value, updated.value
	return slot, err
}

func (repo repository) Slot(ctx context.Context, id string) (domain.Slot, error) {
	slot, err := scanSlot(repo.tx.QueryRowContext(ctx, "SELECT "+slotColumns+" WHERE s.id = ?", id))
	if err != nil {
		return domain.Slot{}, lookupError("read slot", err)
	}
	slot.Batches, err = repo.batches(ctx, id)
	if err != nil {
		return domain.Slot{}, err
	}
	return slot, nil
}

func (repo repository) Slots(ctx context.Context) ([]domain.Slot, error) {
	rows, err := repo.tx.QueryContext(ctx, "SELECT "+slotColumns+" ORDER BY s.code")
	if err != nil {
		return nil, fmt.Errorf("list slots: %w", err)
	}
	defer rows.Close()
	slots := make([]domain.Slot, 0, 5)
	for rows.Next() {
		slot, err := scanSlot(rows)
		if err != nil {
			return nil, fmt.Errorf("scan slot: %w", err)
		}
		slots = append(slots, slot)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read slots: %w", err)
	}
	batches, err := repo.batches(ctx, "")
	if err != nil {
		return nil, err
	}
	bySlot := make(map[string][]domain.Batch, len(slots))
	for _, batch := range batches {
		bySlot[batch.SlotID] = append(bySlot[batch.SlotID], batch)
	}
	for i := range slots {
		slots[i].Batches = bySlot[slots[i].ID]
		if slots[i].Batches == nil {
			slots[i].Batches = []domain.Batch{}
		}
	}
	return slots, nil
}

func (repo repository) UpdateSlot(ctx context.Context, slot domain.Slot) error {
	_, err := repo.tx.ExecContext(ctx, `UPDATE slots SET health = ?, enabled = ?, capacity = ?,
		sku_price_minor = ?, cost_price_minor = ?, discount_bps = ?, promotion_ends_at = ?,
		fault_count = ?, version = ?, updated_at = ?, pricing_run_id = NULLIF(?, '')
		WHERE id = ?`,
		slot.Health, slot.Enabled, slot.Capacity, slot.SellingPriceMinor, slot.CostPriceMinor, slot.DiscountBPS, timestampOrNull(slot.PromotionEndsAt),
		slot.FaultCount, slot.Version, timestamp(slot.UpdatedAt), slot.PricingRunID, slot.ID)
	if err != nil {
		return fmt.Errorf("update slot: %w", err)
	}
	return nil
}
