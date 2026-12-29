package integration_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
	"vending/migrations"
)

func TestCommercialMigrationKeepsExistingInventoryAndPurchases(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v1.sqlite")
	now := time.Date(2026, time.December, 8, 10, 0, 0, 0, time.UTC)
	old, err := sql.Open("sqlite3", path)
	requireOK(t, err)
	t.Cleanup(func() { _ = old.Close() })
	_, err = old.ExecContext(ctx, migrations.Initial+"PRAGMA user_version = 1;")
	requireOK(t, err)

	db, err := sqlite.Open(ctx, path)
	requireOK(t, err)
	t.Cleanup(db.Close)
	const timestampLayout = "2006-01-02T15:04:05.000000000Z"
	stamp, expiry := now.Format(timestampLayout), now.AddDate(0, 1, 0).Format(timestampLayout)
	_, err = old.ExecContext(ctx, `INSERT INTO skus(id, name, created_at, updated_at)
		VALUES ('sku-water', 'Water', ?, ?);
		INSERT INTO slots(id, code, sku_id, health, enabled, capacity, qty, reserved_qty,
		mrp_minor, selling_price_minor, cost_price_minor, expires_at, discount_bps, fault_count,
		version, created_at, updated_at)
		VALUES ('slot-1', 'A1', 'sku-water', 'locked', 1, 12, 7, 1, 3500, 3000, 1200, ?, 0, 1, 1, ?, ?)`,
		stamp, stamp, expiry, stamp, stamp)
	requireOK(t, err)
	_, err = old.ExecContext(ctx, `INSERT INTO purchases(
		id, slot_id, sku_id, price_minor, cost_price_minor, expires_at, charged_minor,
		payment_status, dispense_status, reservation_status, simulator_outcome,
		idempotency_key, request_hash, response_json, created_at, updated_at
	)
	SELECT 'legacy-sale', s.id, s.sku_id, s.selling_price_minor, s.cost_price_minor, s.expires_at,
		s.selling_price_minor, 'captured', 'dispensed', 'released', 'success', 'legacy-key',
		'legacy-hash', '{}', s.created_at, s.updated_at
	FROM slots s WHERE s.id = 'slot-1';
	INSERT INTO purchases(
		id, slot_id, sku_id, price_minor, cost_price_minor, expires_at, charged_minor,
		payment_status, dispense_status, reservation_status, simulator_outcome,
		idempotency_key, request_hash, response_json, created_at, updated_at
	)
	SELECT 'legacy-jam', s.id, s.sku_id, s.selling_price_minor, s.cost_price_minor, s.expires_at,
		0, 'voided', 'jammed', 'held', 'jam', 'legacy-jam-key',
		'legacy-jam-hash', '{"dispense_status":"jammed"}', s.created_at, s.updated_at
	FROM slots s WHERE s.id = 'slot-1'`)
	requireOK(t, err)

	requireOK(t, db.Migrate(ctx))
	requireOK(t, db.Migrate(ctx))
	requireOK(t, db.Read(ctx, func(tx service.Repository) error {
		slot, err := tx.Slot(ctx, "slot-1")
		if err != nil {
			return err
		}
		purchase, err := tx.Purchase(ctx, "legacy-sale")
		if err != nil {
			return err
		}
		profit, err := tx.Profit(ctx)
		if err != nil {
			return err
		}
		if slot.Qty != 7 || slot.PricingRunID != "" {
			t.Fatalf("migration reset inventory: %+v", slot)
		}
		if len(slot.Batches) != 1 || slot.Batches[0].Qty != 7 || slot.Batches[0].CostPriceMinor != 1200 ||
			slot.Batches[0].MRPMinor != 3500 || !slot.Batches[0].ExpiresAt.Equal(now.AddDate(0, 1, 0)) || purchase.BatchID != "" {
			t.Fatalf("legacy batch or purchase attribution was migrated incorrectly: %+v / %+v", slot.Batches, purchase)
		}
		if purchase.DiscountBPS != 0 || purchase.PricingRunID != "" ||
			profit != (domain.Profit{RevenueMinor: 3000, MerchandiseCOGSMinor: 1200, NetProfitMinor: 1800}) {
			t.Fatalf("migration changed legacy purchase or profit: %+v / %+v", purchase, profit)
		}
		jam, err := tx.Purchase(ctx, "legacy-jam")
		if err != nil {
			return err
		}
		if purchase.DispenseStatus != domain.DispenseCompleted || jam.DispenseStatus != domain.DispenseFailed ||
			jam.BatchID != slot.Batches[0].ID || slot.Batches[0].ReservedQty != 1 ||
			string(jam.ResponseJSON) != `{"dispense_status":"jammed"}` {
			t.Fatalf("migration changed legacy status history or reservation: %+v / %+v / %+v", purchase, jam, slot.Batches[0])
		}
		attempts, err := tx.RecentDispenseAttempts(ctx, slot.ID, 20)
		if err != nil {
			return err
		}
		if len(attempts) != 2 || attempts[0].ID != jam.LastAttemptID || attempts[1].ID != purchase.LastAttemptID {
			t.Fatalf("legacy attempt history: %+v", attempts)
		}
		maintenance, err := tx.ActiveMaintenanceRequest(ctx, slot.ID)
		if err != nil {
			return err
		}
		if maintenance.Status != "AWAITING_APPROVAL" || maintenance.TriggerReason != "legacy_safety_block" ||
			maintenance.Metrics != (domain.MaintenanceMetrics{
				AttemptCount: 2, FailedCount: 1, ConsecutiveFailures: 1, FailureRateBPS: 5000,
			}) {
			t.Fatalf("legacy safety block missing owner recovery: %+v", maintenance)
		}
		return nil
	}))
}
