package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/httpapi"
	"vending/internal/service"
)

const maintenancePath = "/api/maintenance-requests"

type selectableDispenser struct {
	outcome service.DispenseOutcome
}

func (d *selectableDispenser) Dispense(ctx context.Context, _, _, _ string) (service.DispenseOutcome, error) {
	return d.outcome, ctx.Err()
}

func newMaintenanceHandler(t *testing.T, outcome service.RepairOutcome) (http.Handler, *selectableDispenser) {
	t.Helper()
	fixture := newBusinessFixture(t)
	dispenser := &selectableDispenser{outcome: service.DispenseJam}
	svc := service.New(fixture.db, adapters.MockPayment{}, dispenser, adapters.MockSupplier{}, service.Options{
		MaintenanceFixer: adapters.MockMaintenance{Outcome: outcome}, Now: func() time.Time { return fixture.now },
	})
	return httpapi.New(svc, workerTestLogger()), dispenser
}

func TestMaintenanceRejectKeepsSlotBlockedAndApprovedRepairRestoresRetries(t *testing.T) {
	handler, dispenser := newMaintenanceHandler(t, service.RepairRestored)
	stuck := reserveWaterForMaintenance(t, handler, "buy-stuck-item")
	failed := dispenseForMaintenance(t, handler, stuck, "failed-first", "")
	// A single jam still leaves the slot open for other reservations.
	unrelated := reserveWaterForMaintenance(t, handler, "reserve-unrelated")
	failed = dispenseForMaintenance(t, handler, stuck, "failed-second", failed.Attempt.ID)
	failed = dispenseForMaintenance(t, handler, stuck, "failed-third", failed.Attempt.ID)
	if !failed.MaintenanceRequested {
		t.Fatal("third consecutive failure did not request maintenance")
	}
	request := readMaintenanceOverview(t, handler).Requests[0]
	if request.Status != "AWAITING_APPROVAL" || request.TriggerReason != "consecutive_failures" ||
		request.Metrics != (domain.MaintenanceMetrics{AttemptCount: 3, FailedCount: 3, ConsecutiveFailures: 3, FailureRateBPS: 10_000}) {
		t.Fatalf("maintenance request = %+v", request)
	}
	path := maintenancePath + "/" + request.ID
	blocked := callAPI(t, handler, http.MethodPost, "/api/purchases", "buy-while-blocked", waterPurchase, http.StatusConflict)
	expectAPIError(t, blocked, "slot_blocked")
	unapproved := callAPI(t, handler, http.MethodPost, path+"/execute", "execute-without-approval", "", http.StatusConflict)
	expectAPIError(t, unapproved, "maintenance_not_approved")

	rejected := callAPI(t, handler, http.MethodPost, path+"/reject", "reject-slot", "", http.StatusOK)
	var decision domain.MaintenanceRequest
	requireOK(t, json.Unmarshal(rejected.Body.Bytes(), &decision))
	if decision.Status != "REJECTED" || readMaintenanceOverview(t, handler).Slots[0].Health != domain.HealthBlocked {
		t.Fatalf("rejection cleared the maintenance block: %+v", decision)
	}
	blocked = callAPI(t, handler, http.MethodPost, purchaseDispensePath(unrelated), "dispense-while-blocked", "", http.StatusConflict)
	expectAPIError(t, blocked, "slot_blocked")
	conflict := callAPI(t, handler, http.MethodPost, path+"/approve", "reject-slot", "", http.StatusConflict)
	expectAPIError(t, conflict, "idempotency_conflict")
	callAPI(t, handler, http.MethodPost, path+"/approve", "reconsider-slot", "", http.StatusOK)
	replayedRejection := callAPI(t, handler, http.MethodPost, path+"/reject", "reject-slot", "", http.StatusOK)
	if !bytes.Equal(rejected.Body.Bytes(), replayedRejection.Body.Bytes()) {
		t.Fatalf("maintenance replay changed its original decision: %s", replayedRejection.Body)
	}

	completed := executeMaintenanceWithReplay(t, handler, path)
	if completed.InventoryLossQty != 0 || completed.RepairOutcome != string(service.RepairRestored) {
		t.Fatalf("repair altered stock: %+v", completed)
	}
	slot := readMaintenanceOverview(t, handler).Slots[0]
	state := readMaintenanceMachine(t, handler)
	if slot.Health != domain.HealthHealthy || slot.AttemptCount != 0 || state.Slots[0].Qty != 8 || state.Slots[0].ReservedQty != 2 {
		t.Fatalf("repair did not reset metrics while retaining reservations: %+v / %+v", slot, state.Slots[0])
	}

	dispenser.outcome = service.DispenseSuccess
	retry := dispenseForMaintenance(t, handler, stuck, "retry-after-repair", failed.Attempt.ID)
	if retry.Purchase.DispenseStatus != domain.DispenseCompleted ||
		readMaintenanceOverview(t, handler).Slots[0].AttemptCount != 1 {
		t.Fatalf("repair retry did not start a new attempt window: %+v", retry)
	}
	replay := dispenseForMaintenance(t, handler, stuck, "failed-first", "")
	if replay.Purchase.DispenseStatus != domain.DispenseFailed || readMaintenanceOverview(t, handler).Slots[0].AttemptCount != 1 {
		t.Fatalf("old attempts were not replayable without altering reset counts: %+v", replay)
	}
}

func TestMaintenanceRemovalCancelsOnlyStuckInventoryAndAccountsForLoss(t *testing.T) {
	handler, dispenser := newMaintenanceHandler(t, service.RepairRemovedInventory)
	first := reserveWaterForMaintenance(t, handler, "buy-stuck-first")
	second := reserveWaterForMaintenance(t, handler, "buy-stuck-second")
	pending := reserveWaterForMaintenance(t, handler, "buy-pending")
	failed := dispenseForMaintenance(t, handler, first, "failed-first", "")
	dispenseForMaintenance(t, handler, second, "failed-second", "")
	dispenseForMaintenance(t, handler, first, "failed-third", failed.Attempt.ID)

	path := maintenancePath + "/" + readMaintenanceOverview(t, handler).Requests[0].ID
	callAPI(t, handler, http.MethodPost, path+"/approve", "approve-removal", "", http.StatusOK)
	completed := executeMaintenanceWithReplay(t, handler, path)
	if completed.InventoryLossQty != 2 || completed.InventoryLossMinor != 2400 || completed.RefundedMinor != 0 ||
		completed.RepairOutcome != string(service.RepairRemovedInventory) {
		t.Fatalf("stock removal result = %+v", completed)
	}
	for _, id := range []string{first, second} {
		purchase := readPurchaseAfterMaintenance(t, handler, id)
		if purchase.DispenseStatus != domain.DispenseCanceled || purchase.PaymentStatus != "voided" || purchase.ReservationStatus != "released" {
			t.Fatalf("stuck reservation was not canceled: %+v", purchase)
		}
	}
	if purchase := readPurchaseAfterMaintenance(t, handler, pending); purchase.DispenseStatus != domain.DispensePending {
		t.Fatalf("repair altered an unrelated pending reservation: %+v", purchase)
	}
	state := readMaintenanceMachine(t, handler)
	wantProfit := service.ProfitView{RevenueMinor: 3000, MerchandiseCOGSMinor: 1200, InventoryLossMinor: 2400, NetProfitMinor: -600}
	if state.Slots[0].Health != domain.HealthHealthy || state.Slots[0].Qty != 6 || state.Slots[0].ReservedQty != 1 || state.Profit != wantProfit {
		t.Fatalf("stock removal did not update inventory and profit once: %+v / %+v", state.Slots[0], state.Profit)
	}
	dispenser.outcome = service.DispenseSuccess
	dispenseForMaintenance(t, handler, pending, "dispense-unrelated-pending", "")
	state = readMaintenanceMachine(t, handler)
	if state.Profit != wantProfit {
		t.Fatalf("dispensing the remaining purchase changed profit: %+v", state.Profit)
	}
}

func TestMaintenanceRateCanTriggerOnASuccessfulFifthAttempt(t *testing.T) {
	handler, dispenser := newMaintenanceHandler(t, service.RepairRestored)
	result := service.DispenseView{}
	outcomes := []service.DispenseOutcome{
		service.DispenseSuccess, service.DispenseJam, service.DispenseSuccess, service.DispenseJam, service.DispenseSuccess,
	}
	for i, outcome := range outcomes {
		dispenser.outcome = outcome
		purchase := reserveWaterForMaintenance(t, handler, fmt.Sprintf("rate-order-%d", i))
		result = dispenseForMaintenance(t, handler, purchase, fmt.Sprintf("rate-attempt-%d", i), "")
		if i < 4 && result.MaintenanceRequested {
			t.Fatalf("rate opened maintenance with only %d attempts", i+1)
		}
	}
	overview := readMaintenanceOverview(t, handler)
	if !result.MaintenanceRequested || result.Purchase.DispenseStatus != domain.DispenseCompleted || len(overview.Requests) != 1 {
		t.Fatalf("fifth completed attempt did not open one maintenance request: %+v / %+v", result, overview)
	}
	request := overview.Requests[0]
	if request.TriggerReason != "failure_rate" ||
		request.Metrics != (domain.MaintenanceMetrics{AttemptCount: 5, FailedCount: 2, FailureRateBPS: 4000}) {
		t.Fatalf("unexpected mixed failure-rate request: %+v", request)
	}
}

func reserveWaterForMaintenance(t *testing.T, handler http.Handler, key string) string {
	t.Helper()
	response := callAPI(t, handler, http.MethodPost, "/api/purchases", key, waterPurchase, http.StatusCreated)
	var purchase service.PurchaseView
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &purchase))
	return purchase.ID
}

func purchaseDispensePath(id string) string { return "/api/purchases/" + id + "/dispense" }

func dispenseForMaintenance(t *testing.T, handler http.Handler, id, key, retryAttemptID string) service.DispenseView {
	t.Helper()
	var body string
	if retryAttemptID != "" {
		body = fmt.Sprintf(`{"retry_attempt_id":%q}`, retryAttemptID)
	}
	response := callAPI(t, handler, http.MethodPost, purchaseDispensePath(id), key, body, http.StatusOK)
	var result service.DispenseView
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &result))
	if result.Attempt == nil || result.Purchase.ID != id {
		t.Fatalf("dispense attempt = %s", response.Body)
	}
	return result
}

func readMaintenanceOverview(t *testing.T, handler http.Handler) service.MaintenanceOverview {
	t.Helper()
	response := callAPI(t, handler, http.MethodGet, maintenancePath, "", "", http.StatusOK)
	var result service.MaintenanceOverview
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

func readMaintenanceMachine(t *testing.T, handler http.Handler) service.StateView {
	t.Helper()
	response := callAPI(t, handler, http.MethodGet, "/api/state", "", "", http.StatusOK)
	var result service.StateView
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

func readPurchaseAfterMaintenance(t *testing.T, handler http.Handler, id string) service.PurchaseView {
	t.Helper()
	response := callAPI(t, handler, http.MethodGet, "/api/purchases/"+id, "", "", http.StatusOK)
	var result service.PurchaseView
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

func executeMaintenanceWithReplay(t *testing.T, handler http.Handler, path string) domain.MaintenanceRequest {
	t.Helper()
	completed := callAPI(t, handler, http.MethodPost, path+"/execute", "execute-slot", "", http.StatusOK)
	replayed := callAPI(t, handler, http.MethodPost, path+"/execute", "execute-slot", "", http.StatusOK)
	var request domain.MaintenanceRequest
	requireOK(t, json.Unmarshal(completed.Body.Bytes(), &request))
	if request.Status != "COMPLETED" || request.CompletedAt == nil || !bytes.Equal(completed.Body.Bytes(), replayed.Body.Bytes()) {
		t.Fatalf("maintenance execution was not final and replayable: %s / %s", completed.Body, replayed.Body)
	}
	return request
}
