package integration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

type businessFixture struct {
	ctx  context.Context
	db   *sqlite.DB
	path string
	now  time.Time
}

func newBusinessFixture(t *testing.T) *businessFixture {
	t.Helper()
	f := &businessFixture{
		ctx: context.Background(), path: filepath.Join(t.TempDir(), "machine.sqlite"),
		now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
	}
	var err error
	f.db, err = sqlite.Open(f.ctx, f.path)
	requireOK(t, err)
	t.Cleanup(f.db.Close)
	requireOK(t, f.db.Migrate(f.ctx))
	requireOK(t, f.db.Seed(f.ctx, f.now))
	return f
}

func (f *businessFixture) manager(outcome service.DispenseOutcome) *service.Service {
	return service.New(f.db, adapters.MockPayment{}, adapters.MockDispenser{Outcome: outcome},
		adapters.MockSupplier{DeliveryFeeMinor: 1000, LeadTime: 24 * time.Hour},
		service.Options{Password: "2468", Now: func() time.Time { return f.now }})
}

func (f *businessFixture) changeSlot(t *testing.T, id string, change func(*domain.Slot)) {
	t.Helper()
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, id)
		if err != nil {
			return err
		}
		change(&slot)
		return repo.UpdateSlot(f.ctx, slot)
	}))
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var public *domain.Error
	if !errors.As(err, &public) || public.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func buyWater() service.PurchaseRequest {
	return service.PurchaseRequest{SlotID: "slot-1", Password: "2468", ExpectedPriceMinor: 3000}
}

func buyAndDispense(manager *service.Service, ctx context.Context, key string, request service.PurchaseRequest) (service.PurchaseView, error) {
	reserved, err := manager.Buy(ctx, key, request)
	if err != nil {
		return service.PurchaseView{}, err
	}
	dispensed, err := manager.Dispense(ctx, reserved.ID, key+"-dispense", service.DispenseRequest{})
	return dispensed.Purchase, err
}

func TestConcurrentLastUnit(t *testing.T) {
	f := newBusinessFixture(t)
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, "slot-1")
		if err != nil {
			return err
		}
		batch := slot.Batches[0]
		batch.Qty = 1
		return repo.UpdateBatch(f.ctx, batch)
	}))
	other, err := sqlite.Open(f.ctx, f.path)
	requireOK(t, err)
	t.Cleanup(other.Close)
	first := f.manager(service.DispenseSuccess)
	second := service.New(other, adapters.MockPayment{}, adapters.MockDispenser{}, adapters.MockSupplier{},
		service.Options{Password: "2468", Now: func() time.Time { return f.now }})

	start := make(chan struct{})
	outcomes := make(chan error, 2)
	var purchases sync.WaitGroup
	for key, manager := range map[string]*service.Service{"last-unit-1": first, "last-unit-2": second} {
		purchases.Add(1)
		go func() {
			defer purchases.Done()
			<-start
			_, err := buyAndDispense(manager, f.ctx, key, buyWater())
			outcomes <- err
		}()
	}
	close(start)
	purchases.Wait()
	close(outcomes)
	successes := 0
	for err := range outcomes {
		if err == nil {
			successes++
		} else {
			requireCode(t, err, "slot_empty")
		}
	}
	state, err := first.State(f.ctx)
	requireOK(t, err)
	runs, err := first.EvaluationRuns(f.ctx, "", 10)
	requireOK(t, err)
	if slot := state.Slots[0]; successes != 1 || slot.Qty != 0 || slot.ReservedQty != 0 || len(runs.Runs) != 1 {
		t.Fatalf("successes=%d, slot=%+v, runs=%+v", successes, slot, runs.Runs)
	}
	if state.Profit.NetProfitMinor != 1800 || state.Profit.RevenueMinor != 3000 {
		t.Fatalf("profit = %+v", state.Profit)
	}
}

func TestPurchaseReplayAuthenticatesAndUsesCanonicalPayload(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	replayKey := "one-sale"
	original, err := manager.Buy(f.ctx, replayKey, buyWater())
	requireOK(t, err)

	wrongPassword := buyWater()
	wrongPassword.Password = "wrong"
	_, err = manager.Buy(f.ctx, replayKey, wrongPassword)
	requireCode(t, err, "invalid_password")
	changed := buyWater()
	changed.ExpectedPriceMinor--
	_, err = manager.Buy(f.ctx, replayKey, changed)
	requireCode(t, err, "idempotency_conflict")

	replayed, err := manager.Buy(f.ctx, replayKey, buyWater())
	requireOK(t, err)
	if original != replayed || original.ID == "" || original.RunID != "" || original.DispenseStatus != domain.DispensePending {
		t.Fatalf("replay differs from committed purchase: %+v / %+v", original, replayed)
	}
	requireOK(t, f.db.Read(f.ctx, func(repo service.Repository) error {
		saved, err := repo.PurchaseByKey(f.ctx, replayKey)
		if err == nil {
			var fields map[string]any
			requireOK(t, json.Unmarshal(saved.ResponseJSON, &fields))
			if _, found := fields["password"]; found || saved.RequestHash == "" {
				t.Fatalf("unexpected replay evidence: %s", saved.ResponseJSON)
			}
		}
		return err
	}))
}

func TestPurchaseRollsBackStockAndQueueWhenFinalWriteFails(t *testing.T) {
	f := newBusinessFixture(t)
	direct, err := sql.Open("sqlite3", f.path)
	requireOK(t, err)
	defer direct.Close()
	_, err = direct.ExecContext(f.ctx, `CREATE TRIGGER fail_purchase BEFORE INSERT ON purchases
		BEGIN SELECT RAISE(ABORT, 'injected purchase insertion error'); END`)
	requireOK(t, err)

	manager := f.manager(service.DispenseSuccess)
	const key = "retry-after-rollback"
	if _, err := manager.Buy(f.ctx, key, buyWater()); err == nil {
		t.Fatal("expected final insert to fail")
	}
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	runs, err := manager.EvaluationRuns(f.ctx, "", 10)
	requireOK(t, err)
	if state.Slots[0].Qty != 8 || state.Slots[0].ReservedQty != 0 || len(runs.Runs) != 0 {
		t.Fatalf("rollback left fragments: %+v / %+v", state.Slots[0], runs.Runs)
	}
	_, err = direct.ExecContext(f.ctx, "DROP TRIGGER fail_purchase")
	requireOK(t, err)
	_, err = manager.Buy(f.ctx, key, buyWater())
	requireOK(t, err)
}

func TestPurchaseRechecksPromotionAndExpiry(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	expiry := f.now.AddDate(0, 1, 0)
	f.now = expiry.Add(-2 * time.Minute)
	promoEnd := f.now.Add(time.Minute)
	f.changeSlot(t, "slot-1", func(slot *domain.Slot) {
		slot.DiscountBPS, slot.PromotionEndsAt = 1000, &promoEnd
	})
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if state.Slots[0].EffectivePriceMinor != 2700 {
		t.Fatalf("promotion price = %d", state.Slots[0].EffectivePriceMinor)
	}
	f.now = promoEnd
	stale := buyWater()
	stale.ExpectedPriceMinor = 2700
	_, err = manager.Buy(f.ctx, "stale-price", stale)
	requireCode(t, err, "price_changed")
	f.now = expiry
	_, err = manager.Buy(f.ctx, "expired-batch", buyWater())
	requireCode(t, err, "slot_expired")
}

func TestFailedDispenseRetainsItsReservationAndLeavesOtherStockAvailable(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseJam)
	reserved, err := manager.Buy(f.ctx, "jam", buyWater())
	requireOK(t, err)
	failed, err := manager.Dispense(f.ctx, reserved.ID, "jam-attempt", service.DispenseRequest{})
	requireOK(t, err)
	replay, err := manager.Dispense(f.ctx, reserved.ID, "jam-attempt", service.DispenseRequest{})
	requireOK(t, err)
	if failed.Attempt == nil || replay.Attempt == nil || *failed.Attempt != *replay.Attempt || failed.Purchase != replay.Purchase {
		t.Fatalf("modeled failure changed on replay: %+v / %+v", failed, replay)
	}
	_, err = manager.Dispense(f.ctx, reserved.ID, "not-a-retry", service.DispenseRequest{})
	requireCode(t, err, "retry_required")
	_, err = manager.Buy(f.ctx, "next-customer", buyWater())
	requireOK(t, err)
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	jammed := failed.Purchase
	if jammed.DispenseStatus != domain.DispenseFailed || jammed.ReservationStatus != "held" || jammed.PaymentStatus != "authorized" || jammed.ChargedMinor != 0 {
		t.Fatalf("jammed purchase = %+v", jammed)
	}
	slot := state.Slots[0]
	wantProfit := service.ProfitView{RevenueMinor: 6000, MerchandiseCOGSMinor: 2400, NetProfitMinor: 3600}
	if slot.Qty != 8 || slot.ReservedQty != 2 || slot.Health != domain.HealthHealthy || slot.FaultCount != 1 || state.Profit != wantProfit {
		t.Fatalf("slot after jam = %+v, profit = %+v", slot, state.Profit)
	}
	inventory, err := manager.Inventory(f.ctx)
	requireOK(t, err)
	if batch := inventory.Slots[0].Batches[0]; jammed.BatchID != batch.ID || batch.ReservedQty != 2 || batch.Qty != 8 {
		t.Fatalf("jam lost its batch reservation: %+v / %+v", jammed, batch)
	}
	runs, err := manager.EvaluationRuns(f.ctx, "", 10)
	requireOK(t, err)
	if len(runs.Runs) != 0 {
		t.Fatalf("a failure queued a commercial evaluation: %+v", runs)
	}
}
