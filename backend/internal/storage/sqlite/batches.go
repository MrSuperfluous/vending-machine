package sqlite

import (
	"context"
	"fmt"

	"vending/internal/domain"
)

func (repo repository) batches(ctx context.Context, slotID string) ([]domain.Batch, error) {
	query := `SELECT id, slot_id, qty, reserved_qty, mrp_minor, cost_price_minor, expires_at,
		COALESCE(received_order_item_id, '') FROM slot_batches WHERE qty > 0`
	var args []any
	if slotID != "" {
		query += " AND slot_id = ?"
		args = append(args, slotID)
	}
	query += " ORDER BY slot_id, expires_at, id"
	rows, err := repo.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list inventory batches: %w", err)
	}
	defer rows.Close()
	batches := []domain.Batch{}
	for rows.Next() {
		var batch domain.Batch
		var expires scanTime
		if err := rows.Scan(&batch.ID, &batch.SlotID, &batch.Qty, &batch.ReservedQty,
			&batch.MRPMinor, &batch.CostPriceMinor, &expires, &batch.ReceivedOrderItemID); err != nil {
			return nil, fmt.Errorf("scan inventory batch: %w", err)
		}
		batch.ExpiresAt = expires.value
		batches = append(batches, batch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read inventory batches: %w", err)
	}
	return batches, nil
}

func (repo repository) InsertBatch(ctx context.Context, batch domain.Batch) error {
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO slot_batches
		(id, slot_id, qty, reserved_qty, mrp_minor, cost_price_minor, expires_at, received_order_item_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`, batch.ID, batch.SlotID, batch.Qty, batch.ReservedQty,
		batch.MRPMinor, batch.CostPriceMinor, timestamp(batch.ExpiresAt), batch.ReceivedOrderItemID)
	if err != nil {
		return fmt.Errorf("insert inventory batch: %w", err)
	}
	return repo.syncSlotStock(ctx, batch.SlotID)
}

func (repo repository) UpdateBatch(ctx context.Context, batch domain.Batch) error {
	result, err := repo.tx.ExecContext(ctx, `UPDATE slot_batches SET qty = ?, reserved_qty = ?
		WHERE id = ? AND slot_id = ?`, batch.Qty, batch.ReservedQty, batch.ID, batch.SlotID)
	if err != nil {
		return fmt.Errorf("update inventory batch: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated inventory batches: %w", err)
	}
	if updated == 0 {
		return fmt.Errorf("update inventory batch %s: %w", batch.ID, domain.ErrNotFound)
	}
	return repo.syncSlotStock(ctx, batch.SlotID)
}

func (repo repository) syncSlotStock(ctx context.Context, slotID string) error {
	// Retain the legacy slot-level physical counts and capacity checks for order admission.
	_, err := repo.tx.ExecContext(ctx, `UPDATE slots SET (qty, reserved_qty, expires_at) = (
		SELECT COALESCE(SUM(qty), 0), COALESCE(SUM(reserved_qty), 0), MIN(expires_at)
		FROM slot_batches WHERE slot_id = ? AND qty > 0
	) WHERE id = ?`, slotID, slotID)
	if err != nil {
		return fmt.Errorf("refresh slot stock totals: %w", err)
	}
	return nil
}
