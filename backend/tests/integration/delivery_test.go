package integration_test

import (
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/service"
)

func TestDeliveryReceivesFullOrderOnceAndChargesFreightOnce(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	f.changeSlot(t, "slot-3", func(s *domain.Slot) { s.Health = domain.HealthBlocked })
	request := service.OrderRequest{Items: []service.OrderRequestItem{
		{SKUID: "sku-water", Qty: 3}, {SKUID: "sku-chips", Qty: 2},
	}}
	order, err := manager.PlaceOrder(f.ctx, "basket", request)
	requireOK(t, err)
	request.Items[0], request.Items[1] = request.Items[1], request.Items[0]
	replay, err := manager.PlaceOrder(f.ctx, "basket", request)
	requireOK(t, err)
	if replay.ID != order.ID || replay.RunID != order.RunID || order.TotalMinor != 9000 || len(order.AcceptedQuote) == 0 {
		t.Fatalf("accepted basket = %+v, replay = %+v", order, replay)
	}

	_, err = manager.PlaceOrder(f.ctx, "second-basket", service.OrderRequest{
		Items: []service.OrderRequestItem{{SKUID: "sku-water", Qty: 2}},
	})
	requireCode(t, err, "capacity_exceeded")
	expiry := f.now.AddDate(0, 1, 0)
	delivery := service.DeliveryRequest{Items: make([]service.DeliveryRequestItem, 0, len(order.Items))}
	for _, item := range order.Items {
		delivery.Items = append(delivery.Items, service.DeliveryRequestItem{
			OrderItemID: item.ID, Qty: item.Qty, ExpiresAt: expiry,
		})
	}
	delivery.Items[1].ExpiresAt = f.now
	_, err = manager.ReceiveDelivery(f.ctx, order.ID, "delivery", delivery)
	requireCode(t, err, "invalid_delivery_expiry")
	before, err := manager.State(f.ctx)
	requireOK(t, err)
	if before.Slots[0].Qty != 8 || before.Slots[2].Qty != 6 || before.Profit.FreightMinor != 0 {
		t.Fatalf("failed delivery changed state: %+v", before)
	}

	delivery.Items[1].ExpiresAt = expiry.Add(time.Hour)
	received, err := manager.ReceiveDelivery(f.ctx, order.ID, "delivery", delivery)
	requireOK(t, err)
	receivedAgain, err := manager.ReceiveDelivery(f.ctx, order.ID, "delivery", delivery)
	requireOK(t, err)
	if received.Status != domain.OrderDelivered || received.DeliveryRunID == "" || receivedAgain.DeliveryRunID != received.DeliveryRunID {
		t.Fatalf("delivery = %+v, replay = %+v", received, receivedAgain)
	}
	_, err = manager.ReceiveDelivery(f.ctx, order.ID, "another-delivery-key", delivery)
	requireCode(t, err, "already_delivered")
	delivery.Items[0].Qty++
	_, err = manager.ReceiveDelivery(f.ctx, order.ID, "delivery", delivery)
	requireCode(t, err, "idempotency_conflict")
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if state.Slots[0].Qty != 11 || state.Slots[2].Qty != 8 || state.Slots[2].Health != domain.HealthBlocked {
		t.Fatalf("delivered slots = %+v / %+v", state.Slots[0], state.Slots[2])
	}
	if state.Profit.FreightMinor != 1000 || state.Profit.NetProfitMinor != -1000 {
		t.Fatalf("profit = %+v", state.Profit)
	}
	runs, err := manager.EvaluationRuns(f.ctx, "", 10)
	requireOK(t, err)
	if len(runs.Runs) != 2 {
		t.Fatalf("expected one run per committed operation, got %+v", runs.Runs)
	}
}
