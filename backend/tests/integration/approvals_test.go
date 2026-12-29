package integration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/httpapi"
	"vending/internal/service"
)

func claimCommercialRun(t *testing.T, f *businessFixture, id string) domain.EvaluationRun {
	t.Helper()
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		earlier := f.now.Add(-time.Second)
		return repo.Queue(f.ctx, domain.EvaluationRun{
			ID: id, TriggerKey: id, TriggerType: "periodic", TriggerPayload: json.RawMessage(`{}`),
			ProviderMode: "fixture", Status: domain.RunQueued, NextAttemptAt: earlier, CreatedAt: earlier, UpdatedAt: earlier,
		})
	}))
	run, found, err := f.db.Claim(f.ctx, f.now, time.Minute, 3)
	requireOK(t, err)
	if !found || run.ID != id {
		t.Fatalf("claim %s, got %s", id, run.ID)
	}
	return run
}

func waterProposal(t *testing.T, now time.Time, qty int64) json.RawMessage {
	t.Helper()
	amount := qty * 1200
	proposal, err := json.Marshal(domain.ProcurementProposal{
		Items: []domain.ProcurementItem{{SKUID: "sku-water", Qty: qty}},
		Quote: domain.SupplierQuote{
			Items:                 []domain.QuoteItem{{SKUID: "sku-water", Qty: qty, UnitCostMinor: 1200}},
			MerchandiseTotalMinor: amount, DeliveryFeeMinor: 1000, TotalMinor: amount + 1000,
			ExpectedDeliveryAt: now.Add(24 * time.Hour),
		},
		QuotedAt: now,
	})
	requireOK(t, err)
	return proposal
}

func fixturePendingProposal(t *testing.T, f *businessFixture, runID, actionID string, qty int64) {
	t.Helper()
	run := claimCommercialRun(t, f, runID)
	requireOK(t, f.db.Finish(f.ctx, run.ID, run.AttemptCount, f.now, evaluation.Completion{
		Actions: []domain.EvaluationAction{{
			ID: actionID, Kind: domain.ActionProcurement, Status: domain.ActionAwaitingApproval,
			Proposed: waterProposal(t, f.now, qty),
		}},
	}))
}

func TestProcurementApprovalAndMockDeliveryReplay(t *testing.T) {
	f := newBusinessFixture(t)
	const actionID = "procure-water"
	fixturePendingProposal(t, f, "run-procurement", actionID, 2)
	var publishLog bytes.Buffer
	manager := service.New(f.db, adapters.MockPayment{}, adapters.MockDispenser{},
		adapters.MockSupplier{DeliveryFeeMinor: 1000, LeadTime: 24 * time.Hour}, service.Options{
			Now: func() time.Time { return f.now }, Logger: slog.New(slog.NewJSONHandler(&publishLog, nil)),
		})
	handler := httpapi.New(manager, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	const actionsPath = "/api/evaluation-actions"
	pending := callAPI(t, handler, http.MethodGet, actionsPath+"/pending", "", "", http.StatusOK)
	var approvals service.PendingApprovals
	requireOK(t, json.Unmarshal(pending.Body.Bytes(), &approvals))
	if len(approvals.Actions) != 1 || approvals.Actions[0].ID != actionID {
		t.Fatalf("pending approvals = %s", pending.Body.String())
	}

	// The owner can approve later. The refreshed quote has a new ETA and the same lead time.
	f.now = f.now.Add(time.Hour)
	approved := callAPI(t, handler, http.MethodPost, actionsPath+"/"+actionID+"/approve", "approve", "", http.StatusOK)
	replayed := callAPI(t, handler, http.MethodPost, actionsPath+"/"+actionID+"/approve", "approve", "", http.StatusOK)
	var action domain.EvaluationAction
	requireOK(t, json.Unmarshal(approved.Body.Bytes(), &action))
	if action.Status != domain.ActionApproved || action.OrderID == "" || !bytes.Equal(approved.Body.Bytes(), replayed.Body.Bytes()) {
		t.Fatalf("approve result = %s; replay = %s", approved.Body.String(), replayed.Body.String())
	}
	conflict := callAPI(t, handler, http.MethodPost, actionsPath+"/"+actionID+"/reject", "approve", "", http.StatusConflict)
	expectAPIError(t, conflict, "idempotency_conflict")
	second := callAPI(t, handler, http.MethodPost, actionsPath+"/"+actionID+"/approve", "approve-again", "", http.StatusConflict)
	expectAPIError(t, second, "approval_decided")

	const ordersPath = "/api/purchase-orders"
	accepted := callAPI(t, handler, http.MethodGet, ordersPath, "", "", http.StatusOK)
	var orders service.PendingOrders
	requireOK(t, json.Unmarshal(accepted.Body.Bytes(), &orders))
	if len(orders.Orders) != 1 || orders.Orders[0].ID != action.OrderID {
		t.Fatalf("pending orders = %s", accepted.Body.String())
	}

	deliveryPath := ordersPath + "/" + action.OrderID + "/mock-delivery"
	received := callAPI(t, handler, http.MethodPost, deliveryPath, "mock-receive", "", http.StatusOK)
	deliveryReplay := callAPI(t, handler, http.MethodPost, deliveryPath, "mock-receive", "", http.StatusOK)
	if !bytes.Equal(received.Body.Bytes(), deliveryReplay.Body.Bytes()) {
		t.Fatalf("delivery replay changed: %s / %s", received.Body.String(), deliveryReplay.Body.String())
	}
	var delivered service.OrderView
	requireOK(t, json.Unmarshal(received.Body.Bytes(), &delivered))
	entries := json.NewDecoder(&publishLog)
	for _, want := range []struct{ key, runID string }{
		{"order_placed:" + action.OrderID, orders.Orders[0].RunID},
		{"delivery:" + action.OrderID, delivered.DeliveryRunID},
	} {
		var entry struct {
			Message    string `json:"msg"`
			TriggerKey string `json:"trigger_key"`
			RunID      string `json:"run_id"`
		}
		requireOK(t, entries.Decode(&entry))
		if entry.Message != "evaluation_published" || entry.TriggerKey != want.key || entry.RunID != want.runID || entry.RunID == "" {
			t.Fatalf("unexpected publish log: %+v", entry)
		}
	}
	if err := entries.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("expected no additional events from replays or rejected requests, got %v", err)
	}
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if state.Slots[0].Qty != 10 || state.Profit.FreightMinor != 1000 {
		t.Fatalf("delivery replay altered quantities or charged freight twice: %+v", state)
	}
}

func TestProcurementApprovalRevalidatesFreshState(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*testing.T, *businessFixture)
		code   string
	}{
		{"capacity", func(t *testing.T, f *businessFixture) {
			_, err := f.manager(service.DispenseSuccess).PlaceOrder(f.ctx, "manual", service.OrderRequest{
				Items: []service.OrderRequestItem{{SKUID: "sku-water", Qty: 2}},
			})
			requireOK(t, err)
		}, "capacity_exceeded"},
		{"supplier price", func(t *testing.T, f *businessFixture) {
			f.changeSlot(t, "slot-1", func(slot *domain.Slot) { slot.CostPriceMinor++ })
		}, "supplier_terms_changed"},
		{"blocked slot", func(t *testing.T, f *businessFixture) {
			f.changeSlot(t, "slot-1", func(slot *domain.Slot) {
				slot.Health = domain.HealthBlocked
			})
		}, "unsafe_slot"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBusinessFixture(t)
			fixturePendingProposal(t, f, "validation", "action", 4)
			test.change(t, f)
			manager := f.manager(service.DispenseSuccess)
			declined, err := manager.DecideProcurement(f.ctx, "action", "approve", true)
			requireOK(t, err)
			if declined.Status != domain.ActionRejected || declined.OrderID != "" ||
				!bytes.Contains(declined.Validation, []byte(test.code)) {
				t.Fatalf("approval did not record fresh validation rejection: %+v", declined)
			}
			pending, err := manager.PendingApprovals(f.ctx)
			requireOK(t, err)
			if len(pending.Actions) != 0 {
				t.Fatalf("rejected action is still pending: %+v", pending.Actions)
			}
		})
	}
}

func TestFencedPricingPreservesAttributionAcrossChangesAndRetries(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	proposal := domain.PricingChange{SKUID: "sku-water", SellingPriceMinor: 3200, DiscountBPS: 500}
	end := f.now.Add(24 * time.Hour)
	proposal.PromotionEndsAt = &end
	finishPricingForTest(t, f, "pricing-first", proposal)

	request := buyWater()
	request.ExpectedPriceMinor = 3040
	purchase, err := buyAndDispense(manager, f.ctx, "first-sale", request)
	requireOK(t, err)
	replayed, err := buyAndDispense(manager, f.ctx, "first-sale", request)
	requireOK(t, err)
	if purchase.ID != replayed.ID || purchase.PricingRunID != "pricing-first" || purchase.DiscountBPS != 500 {
		t.Fatalf("purchase attribution disagreed after replay: %+v / %+v", purchase, replayed)
	}

	proposal.SellingPriceMinor, proposal.DiscountBPS, proposal.PromotionEndsAt = 3300, 0, nil
	finishPricingForTest(t, f, "pricing-second", proposal)
	finishPricingForTest(t, f, "pricing-no-change", proposal)
	request.ExpectedPriceMinor = 3300
	purchase, err = buyAndDispense(manager, f.ctx, "next-sale", request)
	requireOK(t, err)
	if purchase.PricingRunID != "pricing-second" || purchase.DiscountBPS != 0 {
		t.Fatalf("no-op evaluation took over active attribution: %+v", purchase)
	}

	for runID, expected := range map[string]int64{"pricing-first": 1840, "pricing-second": 2100, "pricing-no-change": 0} {
		detail, err := manager.EvaluationRun(f.ctx, runID)
		requireOK(t, err)
		got := detail.RealizedGrossProfit
		if got.GrossProfitMinor != expected || (expected > 0 &&
			(got.Units != 1 || len(got.SKUs) != 1 || got.SKUs[0].GrossProfitMinor != expected)) {
			t.Fatalf("run %s profit = %+v, want %d", runID, got, expected)
		}
	}
}

func finishPricingForTest(t *testing.T, f *businessFixture, runID string, pricing domain.PricingChange) {
	t.Helper()
	run := claimCommercialRun(t, f, runID)
	requireOK(t, f.db.Read(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, "slot-1")
		pricing.SlotVersion = slot.Version
		return err
	}))
	requireOK(t, f.db.Finish(f.ctx, run.ID, run.AttemptCount, f.now, evaluation.Completion{
		Pricing: []domain.PricingChange{pricing},
	}))
}

func TestPricingTransactionRollsBackWhenSlotVersionChanges(t *testing.T) {
	f := newBusinessFixture(t)
	run := claimCommercialRun(t, f, "price-race")
	f.changeSlot(t, "slot-1", func(slot *domain.Slot) { slot.Version++ })
	err := f.db.Finish(f.ctx, run.ID, run.AttemptCount, f.now, evaluation.Completion{
		Pricing: []domain.PricingChange{{SKUID: "sku-water", SlotVersion: 1, SellingPriceMinor: 3200}},
		Actions: []domain.EvaluationAction{{
			Kind: domain.ActionPricing, SKUID: "sku-water", Status: domain.ActionCompleted, Proposed: json.RawMessage(`{}`),
		}},
	})
	if !errors.Is(err, domain.ErrCommercialStateChanged) {
		t.Fatalf("stale pricing should fail with a commercial fence, got %v", err)
	}
	detail, err := f.manager(service.DispenseSuccess).EvaluationRun(f.ctx, run.ID)
	requireOK(t, err)
	if detail.Run.Status != domain.RunRunning || len(detail.Actions) != 0 {
		t.Fatalf("stale evaluation committed effects: %+v", detail)
	}
}

func TestIdenticalProcurementBasketsCannotBothAwaitApproval(t *testing.T) {
	f := newBusinessFixture(t)
	fixturePendingProposal(t, f, "procurement-first", "first-action", 2)
	run := claimCommercialRun(t, f, "procurement-duplicate")
	err := f.db.Finish(f.ctx, run.ID, run.AttemptCount, f.now, evaluation.Completion{
		Actions: []domain.EvaluationAction{{
			Kind: domain.ActionProcurement, Status: domain.ActionAwaitingApproval,
			Proposed: waterProposal(t, f.now, 2),
		}},
	})
	if !errors.Is(err, domain.ErrCommercialStateChanged) {
		t.Fatalf("duplicate procurement should fail with a commercial fence, got %v", err)
	}
	pending, err := f.manager(service.DispenseSuccess).PendingApprovals(f.ctx)
	requireOK(t, err)
	if len(pending.Actions) != 1 || pending.Actions[0].ID != "first-action" {
		t.Fatalf("duplicate proposal changed pending actions: %+v", pending)
	}
}
