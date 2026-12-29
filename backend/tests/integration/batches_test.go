package integration_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/httpapi"
	"vending/internal/service"
)

func TestMixedBatchesSellFEFOAtOneSKUPrice(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	earlyExpiry := f.now.Add(time.Hour)
	seedExpiry := f.now.AddDate(0, 1, 0)
	lateExpiry := f.now.AddDate(0, 2, 0)
	receiveWaterBatch(t, f, "early", earlyExpiry, 2800, 1400)
	receiveWaterBatch(t, f, "late", lateExpiry, 3600, 1500)
	inventory, err := manager.Inventory(f.ctx)
	requireOK(t, err)
	batches := inventory.Slots[0].Batches
	if len(batches) != 3 || batches[0].MRPMinor != 2800 || batches[1].MRPMinor != 3500 || batches[2].MRPMinor != 3600 {
		t.Fatalf("mixed batches appeared as %+v", batches)
	}
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if slot := state.Slots[0]; slot.SellableQty != 10 || slot.SellingPriceMinor != 2800 || slot.EffectivePriceMinor != 2800 ||
		slot.MRPMinor == nil || *slot.MRPMinor != 2800 {
		t.Fatalf("single price didn't respect the lowest printed MRP: %+v", slot)
	}
	buy := buyWater()
	buy.ExpectedPriceMinor = 2800
	first, err := buyAndDispense(manager, f.ctx, "first-batch", buy)
	requireOK(t, err)
	if first.BatchID != batches[0].ID || first.CostMinor != 1400 || !first.ExpiresAt.Equal(earlyExpiry) || first.ChargedMinor != 2800 {
		t.Fatalf("first expiring batch was not charged and recorded correctly: %+v", first)
	}
	replayed, err := buyAndDispense(manager, f.ctx, "first-batch", buy)
	requireOK(t, err)
	if first != replayed {
		t.Fatalf("purchase replay changed batch: %+v / %+v", first, replayed)
	}
	_, err = manager.Buy(f.ctx, "stale-quote", buy)
	requireCode(t, err, "price_changed")
	second, err := buyAndDispense(manager, f.ctx, "seed-batch", buyWater())
	requireOK(t, err)
	if second.BatchID != batches[1].ID || second.CostMinor != 1200 {
		t.Fatalf("the next FEFO sale did not use the remaining seed batch: %+v", second)
	}

	f.now = seedExpiry
	state, err = manager.State(f.ctx)
	requireOK(t, err)
	if slot := state.Slots[0]; slot.Qty != 8 || slot.SellableQty != 1 || !slot.Available {
		t.Fatalf("expired batches affected sellable stock: %+v", slot)
	}
	last, err := buyAndDispense(manager, f.ctx, "late-batch", buyWater())
	requireOK(t, err)
	if last.BatchID != batches[2].ID || last.CostMinor != 1500 || !last.ExpiresAt.Equal(lateExpiry) {
		t.Fatalf("purchase did not skip expired stock: %+v", last)
	}
	_, err = manager.Buy(f.ctx, "expired-only", buyWater())
	requireCode(t, err, "slot_expired")
	state, err = manager.State(f.ctx)
	requireOK(t, err)
	if state.Profit != (service.ProfitView{RevenueMinor: 8800, MerchandiseCOGSMinor: 4100, FreightMinor: 2000, NetProfitMinor: 2700}) {
		t.Fatalf("net profit did not reflect actual batch costs: %+v", state.Profit)
	}
}

func receiveWaterBatch(t *testing.T, f *businessFixture, key string, expiry time.Time, mrp, cost int64) {
	t.Helper()
	f.changeSlot(t, "slot-1", func(slot *domain.Slot) { slot.CostPriceMinor = cost })
	manager := f.manager(service.DispenseSuccess)
	order, err := manager.PlaceOrder(f.ctx, key+"-order", service.OrderRequest{Items: []service.OrderRequestItem{
		{SKUID: "sku-water", Qty: 1},
	}})
	requireOK(t, err)
	_, err = manager.ReceiveDelivery(f.ctx, order.ID, key+"-receive", service.DeliveryRequest{Items: []service.DeliveryRequestItem{
		{OrderItemID: order.Items[0].ID, Qty: 1, ExpiresAt: expiry, MRPMinor: &mrp},
	}})
	requireOK(t, err)
}

func TestInventoryAPIRetainsBatchDetailsOutsideMachineState(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	state := callAPI(t, handler, http.MethodGet, "/api/state", "", "", http.StatusOK)
	if bytes.Contains(state.Body.Bytes(), []byte(`"expires_at"`)) || bytes.Contains(state.Body.Bytes(), []byte(`"cost_price_minor"`)) {
		t.Fatalf("machine state exposed a batch expiry or unit cost: %s", state.Body)
	}
	var machine service.StateView
	requireOK(t, json.Unmarshal(state.Body.Bytes(), &machine))
	if len(machine.Slots) != 5 || machine.Slots[0].MRPMinor == nil || *machine.Slots[0].MRPMinor != 3500 {
		t.Fatalf("machine state omitted the customer reference MRP: %s", state.Body)
	}
	response := callAPI(t, handler, http.MethodGet, "/api/inventory", "", "", http.StatusOK)
	var inventory service.InventoryView
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &inventory))
	if len(inventory.Slots) != 5 || len(inventory.Slots[0].Batches) != 1 {
		t.Fatalf("owner inventory = %s", response.Body)
	}
	batch := inventory.Slots[0].Batches[0]
	if batch.ID == "" || batch.Qty != 8 || batch.MRPMinor != 3500 || batch.CostPriceMinor != 1200 ||
		!batch.ExpiresAt.Equal(f.now.AddDate(0, 1, 0)) {
		t.Fatalf("owner batch = %+v", batch)
	}
}
