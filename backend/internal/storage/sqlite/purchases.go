package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"vending/internal/domain"
)

const purchaseColumns = `id, slot_id, sku_id, price_minor, cost_price_minor, expires_at, charged_minor,
	payment_status, dispense_status, reservation_status, simulator_outcome, idempotency_key,
	request_hash, response_json, created_at, updated_at, pricing_run_id, discount_bps, batch_id, run_id, last_attempt_id`

func readPurchase(row scanner) (domain.Purchase, error) {
	var purchase domain.Purchase
	var expires, created, updated scanTime
	var response string
	var pricingRun, batchID, runID, lastAttemptID sql.NullString
	err := row.Scan(&purchase.ID, &purchase.SlotID, &purchase.SKUID, &purchase.PriceMinor, &purchase.CostPriceMinor,
		&expires, &purchase.ChargedMinor, &purchase.PaymentStatus, &purchase.DispenseStatus, &purchase.ReservationStatus,
		&purchase.SimulatorOutcome, &purchase.IdempotencyKey, &purchase.RequestHash, &response, &created, &updated,
		&pricingRun, &purchase.DiscountBPS, &batchID, &runID, &lastAttemptID)
	if err != nil {
		return domain.Purchase{}, lookupError("read purchase", err)
	}
	purchase.ResponseJSON = []byte(response)
	purchase.PricingRunID, purchase.BatchID = pricingRun.String, batchID.String
	purchase.RunID, purchase.LastAttemptID = runID.String, lastAttemptID.String
	purchase.ExpiresAt, purchase.CreatedAt, purchase.UpdatedAt = expires.value, created.value, updated.value
	return purchase, nil
}

func (repo repository) Purchase(ctx context.Context, id string) (domain.Purchase, error) {
	return readPurchase(repo.tx.QueryRowContext(ctx, "SELECT "+purchaseColumns+" FROM purchases WHERE id = ?", id))
}

func (repo repository) PurchaseByKey(ctx context.Context, key string) (domain.Purchase, error) {
	return readPurchase(repo.tx.QueryRowContext(ctx, "SELECT "+purchaseColumns+" FROM purchases WHERE idempotency_key = ?", key))
}

func (repo repository) PurchasesByReservation(ctx context.Context, slotID string) ([]domain.Purchase, error) {
	query := "SELECT " + purchaseColumns + " FROM purchases WHERE reservation_status = 'held'"
	var args []any
	if slotID != "" {
		query += " AND slot_id = ?"
		args = append(args, slotID)
	}
	rows, err := repo.tx.QueryContext(ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, fmt.Errorf("list purchases with held reservations: %w", err)
	}
	defer rows.Close()
	purchases := make([]domain.Purchase, 0)
	for rows.Next() {
		purchase, err := readPurchase(rows)
		if err != nil {
			return nil, err
		}
		purchases = append(purchases, purchase)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read held reservation purchases: %w", err)
	}
	return purchases, nil
}

func (repo repository) SavePurchase(ctx context.Context, purchase domain.Purchase) error {
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO purchases(`+purchaseColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))`,
		purchase.ID, purchase.SlotID, purchase.SKUID, purchase.PriceMinor, purchase.CostPriceMinor,
		timestamp(purchase.ExpiresAt), purchase.ChargedMinor, purchase.PaymentStatus, purchase.DispenseStatus,
		purchase.ReservationStatus, purchase.SimulatorOutcome, purchase.IdempotencyKey, purchase.RequestHash,
		string(purchase.ResponseJSON), timestamp(purchase.CreatedAt), timestamp(purchase.UpdatedAt),
		purchase.PricingRunID, purchase.DiscountBPS, purchase.BatchID, purchase.RunID, purchase.LastAttemptID)
	if err != nil {
		return fmt.Errorf("save purchase: %w", err)
	}
	return nil
}

func (repo repository) UpdatePurchase(ctx context.Context, purchase domain.Purchase) error {
	result, err := repo.tx.ExecContext(ctx, `UPDATE purchases SET payment_status = ?, dispense_status = ?,
		reservation_status = ?, simulator_outcome = ?, charged_minor = ?, updated_at = ?,
		run_id = NULLIF(?, ''), last_attempt_id = NULLIF(?, '') WHERE id = ?`,
		purchase.PaymentStatus, purchase.DispenseStatus, purchase.ReservationStatus, purchase.SimulatorOutcome,
		purchase.ChargedMinor, timestamp(purchase.UpdatedAt), purchase.RunID, purchase.LastAttemptID, purchase.ID)
	return mutationResult("update purchase", result, err)
}

func (repo repository) Profit(ctx context.Context) (domain.Profit, error) {
	var profit domain.Profit
	err := repo.tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN payment_status = 'authorized' THEN price_minor ELSE charged_minor END), 0),
		COALESCE(SUM(cost_price_minor), 0),
		(SELECT COALESCE(SUM(delivery_fee_minor), 0) FROM purchase_orders WHERE status = 'delivered'),
		(SELECT COALESCE(SUM(inventory_loss_minor), 0) FROM maintenance_requests WHERE status = 'COMPLETED')
		FROM purchases WHERE payment_status IN ('authorized', 'captured')`).Scan(
		&profit.RevenueMinor, &profit.MerchandiseCOGSMinor, &profit.FreightMinor, &profit.InventoryLossMinor)
	if err != nil {
		return domain.Profit{}, fmt.Errorf("read profit: %w", err)
	}
	profit.NetProfitMinor = profit.RevenueMinor - profit.MerchandiseCOGSMinor - profit.FreightMinor - profit.InventoryLossMinor
	return profit, nil
}

func (repo repository) AttributedProfit(ctx context.Context, runID string) (domain.RealizedProfit, error) {
	profit := domain.RealizedProfit{SKUs: []domain.SKURealizedProfit{}}
	rows, err := repo.tx.QueryContext(ctx, `SELECT sku_id, COUNT(*), SUM(charged_minor), SUM(cost_price_minor)
		FROM purchases WHERE pricing_run_id = ? AND dispense_status = 'COMPLETED'
		GROUP BY sku_id ORDER BY sku_id`, runID)
	if err != nil {
		return profit, fmt.Errorf("query run gross profit: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sku domain.SKURealizedProfit
		if err := rows.Scan(&sku.SKUID, &sku.Units, &sku.RevenueMinor, &sku.MerchandiseCOGSMinor); err != nil {
			return profit, fmt.Errorf("scan SKU gross profit: %w", err)
		}
		sku.GrossProfitMinor = sku.RevenueMinor - sku.MerchandiseCOGSMinor
		profit.SKUs = append(profit.SKUs, sku)
		profit.Units += sku.Units
		profit.RevenueMinor += sku.RevenueMinor
		profit.MerchandiseCOGSMinor += sku.MerchandiseCOGSMinor
		profit.GrossProfitMinor += sku.GrossProfitMinor
	}
	if err := rows.Err(); err != nil {
		return profit, fmt.Errorf("read run gross profit: %w", err)
	}
	return profit, nil
}
