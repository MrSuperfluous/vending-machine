package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"vending/internal/domain"
)

type PurchaseRequest struct {
	SlotID             string `json:"slot_id"`
	Password           string `json:"password"`
	ExpectedPriceMinor int64  `json:"expected_price_minor"`
}

type PurchaseView struct {
	ID                string    `json:"id"`
	SlotID            string    `json:"slot_id"`
	SKUID             string    `json:"sku_id"`
	BatchID           string    `json:"batch_id,omitempty"`
	LastAttemptID     string    `json:"last_attempt_id,omitempty"`
	PriceMinor        int64     `json:"price_minor"`
	CostMinor         int64     `json:"cost_minor"`
	ExpiresAt         time.Time `json:"expires_at"`
	ChargedMinor      int64     `json:"charged_minor"`
	PaymentStatus     string    `json:"payment_status"`
	DispenseStatus    string    `json:"dispense_status"`
	ReservationStatus string    `json:"reservation_status"`
	SimulatorOutcome  string    `json:"simulator_outcome"`
	RunID             string    `json:"run_id,omitempty"`
	PricingRunID      string    `json:"pricing_run_id,omitempty"`
	DiscountBPS       int64     `json:"discount_bps"`
	CreatedAt         time.Time `json:"created_at"`
}

func (s *Service) Buy(ctx context.Context, key string, request PurchaseRequest) (PurchaseView, error) {
	var result PurchaseView
	if subtle.ConstantTimeCompare([]byte(request.Password), []byte(s.password)) != 1 {
		return result, domain.NewError("invalid_password", "The purchase password is incorrect")
	}
	if err := validateKey(key); err != nil {
		return result, err
	}
	if request.SlotID == "" || request.ExpectedPriceMinor < 0 {
		return result, domain.NewError("invalid_request", "slot_id and a nonnegative expected_price_minor are required")
	}
	hash, err := hashRequest(struct {
		SlotID             string `json:"slot_id"`
		ExpectedPriceMinor int64  `json:"expected_price_minor"`
	}{request.SlotID, request.ExpectedPriceMinor})
	if err != nil {
		return result, err
	}

	err = s.store.Write(ctx, func(tx Repository) error {
		previous, err := tx.PurchaseByKey(ctx, key)
		switch {
		case err == nil:
			result, err = replay[PurchaseView](previous.RequestHash, hash, previous.ResponseJSON)
			return err
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read purchase by key: %w", err)
		}
		result, err = s.commitPurchase(ctx, tx, key, hash, request)
		return err
	})
	return result, err
}

func (s *Service) commitPurchase(ctx context.Context, tx Repository, key, hash string, request PurchaseRequest) (PurchaseView, error) {
	var result PurchaseView
	slot, err := tx.Slot(ctx, request.SlotID)
	if err != nil {
		return result, fmt.Errorf("read purchase slot: %w", err)
	}
	now := s.now().UTC()
	if reason := availabilityReason(slot, now); reason != "" {
		return result, domain.NewError(reason, "The selected slot is unavailable")
	}
	price := slot.PriceAt(now)
	if price != request.ExpectedPriceMinor {
		return result, domain.NewError("price_changed", "The selected slot price changed. Refresh and try again.")
	}
	batch, found := slot.NextBatchAt(now)
	if !found {
		return result, fmt.Errorf("no eligible batch found for available slot %s", slot.ID)
	}

	purchase := domain.Purchase{
		ID: s.newID(), SlotID: slot.ID, SKUID: slot.SKUID, BatchID: batch.ID,
		PriceMinor: price, CostPriceMinor: batch.CostPriceMinor, ExpiresAt: batch.ExpiresAt,
		IdempotencyKey: key, RequestHash: hash, CreatedAt: now, UpdatedAt: now,
		PaymentStatus: "authorized", DispenseStatus: domain.DispensePending, ReservationStatus: "held",
		PricingRunID: slot.PricingRunID, DiscountBPS: slot.DiscountAt(now),
	}
	if err := s.payment.Authorize(ctx, purchase.ID, price); err != nil {
		return result, fmt.Errorf("authorize mock payment: %w", err)
	}
	batch.ReservedQty++
	if err := tx.UpdateBatch(ctx, batch); err != nil {
		return result, fmt.Errorf("reserve purchase batch: %w", err)
	}
	if err := updateStockSlot(ctx, tx, slot, now); err != nil {
		return result, err
	}
	result = purchaseView(purchase)
	purchase.ResponseJSON, err = json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode reservation response: %w", err)
	}
	if err := tx.SavePurchase(ctx, purchase); err != nil {
		return result, fmt.Errorf("save purchase reservation: %w", err)
	}
	return result, nil
}

func purchaseView(purchase domain.Purchase) PurchaseView {
	return PurchaseView{
		ID: purchase.ID, SlotID: purchase.SlotID, SKUID: purchase.SKUID, BatchID: purchase.BatchID, PriceMinor: purchase.PriceMinor,
		LastAttemptID: purchase.LastAttemptID,
		CostMinor:     purchase.CostPriceMinor, ExpiresAt: purchase.ExpiresAt, ChargedMinor: purchase.ChargedMinor,
		PaymentStatus: purchase.PaymentStatus, DispenseStatus: purchase.DispenseStatus,
		ReservationStatus: purchase.ReservationStatus, SimulatorOutcome: purchase.SimulatorOutcome,
		RunID: purchase.RunID, PricingRunID: purchase.PricingRunID, DiscountBPS: purchase.DiscountBPS,
		CreatedAt: purchase.CreatedAt,
	}
}

func (s *Service) Purchase(ctx context.Context, id string) (PurchaseView, error) {
	var result PurchaseView
	err := s.store.Read(ctx, func(tx Repository) error {
		purchase, err := tx.Purchase(ctx, id)
		if err != nil {
			return fmt.Errorf("read purchase: %w", err)
		}
		result = purchaseView(purchase)
		return nil
	})
	return result, err
}

type PendingPurchasesView struct {
	Purchases []PurchaseView `json:"purchases"`
}

func (s *Service) PendingPurchases(ctx context.Context) (PendingPurchasesView, error) {
	result := PendingPurchasesView{Purchases: []PurchaseView{}}
	err := s.store.Read(ctx, func(tx Repository) error {
		purchases, err := tx.PurchasesByReservation(ctx, "")
		if err != nil {
			return fmt.Errorf("read held purchases: %w", err)
		}
		for _, purchase := range purchases {
			result.Purchases = append(result.Purchases, purchaseView(purchase))
		}
		return nil
	})
	return result, err
}

func updateStockSlot(ctx context.Context, tx Repository, slot domain.Slot, now time.Time) error {
	slot.UpdatedAt = now
	slot.Version++
	if err := tx.UpdateSlot(ctx, slot); err != nil {
		return fmt.Errorf("update slot after inventory change: %w", err)
	}
	return nil
}
