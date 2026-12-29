package sqlite

import (
	"context"
	"fmt"
	"time"

	"vending/internal/domain"
)

func (db *DB) Seed(ctx context.Context, now time.Time) error {
	products := []struct {
		sku, name             string
		mrp, price, cost, qty int64
	}{
		{"sku-water", "Water", 3500, 3000, 1200, 8},
		{"sku-juice", "Mango Juice", 6500, 6000, 3200, 7},
		{"sku-chips", "Potato Chips", 4500, 4000, 2200, 6},
		{"sku-cookies", "Oat Cookies", 6000, 5500, 2900, 5},
		{"sku-bar", "Choco Bar", 5500, 5000, 2500, 4},
	}
	return db.writeTx(ctx, func(repo repository) error {
		expires := now.AddDate(0, 1, 0)
		for index, product := range products {
			_, err := repo.tx.ExecContext(ctx, `INSERT INTO skus(id, name, created_at, updated_at)
				VALUES(?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`, product.sku, product.name, timestamp(now), timestamp(now))
			if err != nil {
				return fmt.Errorf("seed SKU %s: %w", product.sku, err)
			}
			slotID := fmt.Sprintf("slot-%d", index+1)
			result, err := repo.tx.ExecContext(ctx, `INSERT INTO slots(
				id, code, sku_id, health, enabled, capacity, qty, reserved_qty,
				mrp_minor, selling_price_minor, cost_price_minor, expires_at, discount_bps,
				fault_count, version, created_at, updated_at, sku_price_minor)
				VALUES(?, ?, ?, 'healthy', 1, 12, 0, 0, ?, ?, ?, NULL, 0, 0, 1, ?, ?, ?)
				ON CONFLICT(id) DO NOTHING`,
				slotID, fmt.Sprintf("A%d", index+1), product.sku, product.mrp, product.price, product.cost,
				timestamp(now), timestamp(now), product.price)
			if err != nil {
				return fmt.Errorf("seed slot for %s: %w", product.sku, err)
			}
			inserted, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("count seed slots: %w", err)
			}
			if inserted > 0 {
				batch := domain.Batch{ID: "initial:" + slotID, SlotID: slotID, Qty: product.qty, MRPMinor: product.mrp,
					CostPriceMinor: product.cost, ExpiresAt: expires}
				if err := repo.InsertBatch(ctx, batch); err != nil {
					return fmt.Errorf("seed inventory for %s: %w", product.sku, err)
				}
			}
		}
		return nil
	})
}
