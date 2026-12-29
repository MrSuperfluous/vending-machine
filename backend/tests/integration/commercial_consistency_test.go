package integration_test

import (
	"errors"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/service"
)

func TestPricingCompletionRejectsAnExpiredPriorPromotion(t *testing.T) {
	f := newBusinessFixture(t)
	promoEnd := f.now.Add(time.Second)
	f.changeSlot(t, "slot-1", func(slot *domain.Slot) {
		slot.DiscountBPS, slot.PromotionEndsAt = 2000, &promoEnd
	})

	run := claimCommercialRun(t, f, "promotion-expiry-race")
	var prior domain.Slot
	requireOK(t, f.db.Read(f.ctx, func(repo service.Repository) error {
		var err error
		prior, err = repo.Slot(f.ctx, "slot-1")
		return err
	}))
	oldDiscount := prior.DiscountAt(f.now)
	if oldDiscount != 2000 {
		t.Fatalf("discount at validation = %d bps, want 2000", oldDiscount)
	}
	newEnd := f.now.Add(time.Hour)
	change := domain.PricingChange{
		SKUID: prior.SKUID, SlotVersion: prior.Version, ExpectedDiscountBPS: &oldDiscount,
		SellingPriceMinor: 2900, DiscountBPS: 1000, PromotionEndsAt: &newEnd,
	}
	result := evaluation.Completion{Pricing: []domain.PricingChange{change}}
	err := f.db.Finish(f.ctx, run.ID, run.AttemptCount, promoEnd, result)
	if !errors.Is(err, domain.ErrCommercialStateChanged) {
		t.Fatalf("completion after promotion expiry = %v, want stale commercial state", err)
	}
	requireOK(t, f.db.Read(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, prior.ID)
		if err == nil && (slot.Version != prior.Version || slot.SellingPriceMinor != prior.SellingPriceMinor || slot.PricingRunID != "") {
			t.Fatalf("stale completion changed the slot: %+v", slot)
		}
		return err
	}))
	current, _ := readWorkerRun(t, f.ctx, f.db, run.ID)
	if current.Status != domain.RunRunning {
		t.Fatalf("stale completion changed the run to %q", current.Status)
	}
}

func TestPricingCompletionRechecksBasePriceWhenTheLowestMRPBatchExpires(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	order, err := manager.PlaceOrder(f.ctx, "low-mrp-order", service.OrderRequest{
		Items: []service.OrderRequestItem{{SKUID: "sku-water", Qty: 1}},
	})
	requireOK(t, err)
	expiry := f.now.Add(time.Second)
	mrp := int64(2500)
	_, err = manager.ReceiveDelivery(f.ctx, order.ID, "low-mrp-delivery", service.DeliveryRequest{
		Items: []service.DeliveryRequestItem{{OrderItemID: order.Items[0].ID, Qty: 1, ExpiresAt: expiry, MRPMinor: &mrp}},
	})
	requireOK(t, err)
	fresh, err := f.db.ReadExecution(f.ctx)
	requireOK(t, err)
	water := fresh.Slots[0]
	base := water.BasePriceAt(f.now)
	if base != 2500 || water.BasePriceAt(expiry) != 3000 {
		t.Fatalf("expected the price ceiling to rise automatically after expiry: %+v", water)
	}

	run := claimCommercialRun(t, f, "batch-expiry-price-race")
	err = f.db.Finish(f.ctx, run.ID, run.AttemptCount, expiry, evaluation.Completion{
		Pricing: []domain.PricingChange{{
			SKUID: water.SKUID, SlotVersion: water.Version, ExpectedBaseMinor: &base, SellingPriceMinor: 2450,
		}},
	})
	if !errors.Is(err, domain.ErrCommercialStateChanged) {
		t.Fatalf("completion after the batch expires returned %v, want stale commercial state", err)
	}
	f.now = expiry
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	if state.Slots[0].EffectivePriceMinor != 3000 {
		t.Fatalf("stale evaluation changed the customer price: %+v", state.Slots[0])
	}
}
