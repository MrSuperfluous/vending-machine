package integration_test

import (
	"sync"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

func TestConcurrentDispensingConsumesOneOfTwoReservations(t *testing.T) {
	f := newBusinessFixture(t)
	one := f.manager(service.DispenseSuccess)
	other, err := sqlite.Open(f.ctx, f.path)
	requireOK(t, err)
	t.Cleanup(other.Close)
	two := service.New(other, adapters.MockPayment{}, adapters.MockDispenser{}, adapters.MockSupplier{},
		service.Options{Now: func() time.Time { return f.now }})
	first, err := one.Buy(f.ctx, "hold-first", buyWater())
	requireOK(t, err)
	second, err := two.Buy(f.ctx, "hold-second", buyWater())
	requireOK(t, err)
	state, err := one.State(f.ctx)
	requireOK(t, err)
	wantProfit := service.ProfitView{RevenueMinor: 6000, MerchandiseCOGSMinor: 2400, NetProfitMinor: 3600}
	if slot := state.Slots[0]; slot.Qty != 8 || slot.ReservedQty != 2 || slot.SellableQty != 6 || state.Profit != wantProfit {
		t.Fatalf("Buy did not reserve inventory and recognize both purchases: %+v", state)
	}

	type response struct {
		result service.DispenseView
		err    error
	}
	goNow, responses := make(chan struct{}), make(chan response, 3)
	var workers sync.WaitGroup
	for index, manager := range []*service.Service{one, two, two} {
		key := "one-dispense"
		if index == 2 {
			key = "another-dispense"
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-goNow
			result, err := manager.Dispense(f.ctx, first.ID, key, service.DispenseRequest{})
			responses <- response{result, err}
		}()
	}
	close(goNow)
	workers.Wait()
	close(responses)
	unique := make(map[string]bool)
	for response := range responses {
		if response.err != nil {
			requireCode(t, response.err, "already_dispensed")
			continue
		}
		if response.result.Attempt == nil || response.result.Purchase.DispenseStatus != domain.DispenseCompleted {
			t.Fatalf("concurrent dispense returned %+v", response.result)
		}
		unique[response.result.Attempt.ID] = true
	}
	pending, err := one.PendingPurchases(f.ctx)
	requireOK(t, err)
	state, err = one.State(f.ctx)
	requireOK(t, err)
	if len(unique) != 1 || len(pending.Purchases) != 1 || pending.Purchases[0].ID != second.ID ||
		state.Slots[0].Qty != 7 || state.Slots[0].ReservedQty != 1 || state.Profit != wantProfit {
		t.Fatalf("duplicate dispense affected stock or profit: %v / %+v / %+v", unique, pending, state)
	}
}

func TestConcurrentRetriesRequireTheLatestFailedAttempt(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseJam)
	reserved, err := manager.Buy(f.ctx, "retry-reservation", buyWater())
	requireOK(t, err)
	first, err := manager.Dispense(f.ctx, reserved.ID, "initial-attempt", service.DispenseRequest{})
	requireOK(t, err)
	if first.Attempt == nil {
		t.Fatal("expected a recorded jam")
	}
	request := service.DispenseRequest{RetryAttemptID: first.Attempt.ID}
	errors := make(chan error, 2)
	var retries sync.WaitGroup
	for _, key := range []string{"retry-1", "retry-2"} {
		retries.Add(1)
		go func() {
			defer retries.Done()
			_, err := manager.Dispense(f.ctx, reserved.ID, key, request)
			errors <- err
		}()
	}
	retries.Wait()
	close(errors)
	accepted := 0
	for err := range errors {
		if err == nil {
			accepted++
		} else {
			requireCode(t, err, "retry_required")
		}
	}
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if accepted != 1 || state.Slots[0].FaultCount != 2 || state.Slots[0].Health != domain.HealthHealthy || state.Slots[0].ReservedQty != 1 {
		t.Fatalf("stale retry produced an extra dispense: %d accepted, slot %+v", accepted, state.Slots[0])
	}
}

func TestExpiredReservationReleasesAuthorizationWithoutDispensing(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	expires := f.now.AddDate(0, 1, 0)
	f.now = expires.Add(-time.Second)
	reserved, err := manager.Buy(f.ctx, "reserve-before-expiry", buyWater())
	requireOK(t, err)
	f.now = expires
	result, err := manager.Dispense(f.ctx, reserved.ID, "dispense-at-expiry", service.DispenseRequest{})
	requireOK(t, err)
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if result.Attempt != nil || result.Purchase.DispenseStatus != domain.DispenseCanceled || result.Purchase.PaymentStatus != "voided" ||
		state.Slots[0].ReservedQty != 0 || state.Slots[0].Qty != 8 || state.Profit != (service.ProfitView{}) {
		t.Fatalf("expired checkout did not release inventory and reverse the purchase totals: %+v / %+v", result, state)
	}
}
