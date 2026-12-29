package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"vending/internal/domain"
)

type DispenseRequest struct {
	RetryAttemptID string `json:"retry_attempt_id,omitempty"`
}

type DispenseAttemptView struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	FailureReason string    `json:"failure_reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	CompletedAt   time.Time `json:"completed_at"`
}

type DispenseView struct {
	Purchase             PurchaseView         `json:"purchase"`
	Attempt              *DispenseAttemptView `json:"attempt,omitempty"`
	MaintenanceRequested bool                 `json:"maintenance_requested,omitempty"`
}

func (s *Service) Dispense(ctx context.Context, id, key string, request DispenseRequest) (DispenseView, error) {
	var result DispenseView
	if err := validateKey(key); err != nil {
		return result, err
	}
	hash, err := hashRequest(struct {
		PurchaseID string
		Request    DispenseRequest
	}{id, request})
	if err != nil {
		return result, err
	}
	started := time.Now()
	queued := false
	err = s.store.Write(ctx, func(tx Repository) error {
		saved, err := tx.DispenseAttemptByKey(ctx, key)
		switch {
		case err == nil:
			result, err = replay[DispenseView](saved.RequestHash, hash, saved.ResponseJSON)
			return err
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read dispense attempt by key: %w", err)
		}
		result, err = s.dispenseReservation(ctx, tx, id, key, hash, request)
		queued = err == nil && result.Purchase.RunID != ""
		return err
	})
	if err == nil && queued {
		s.evaluationPublished(ctx, "purchase", result.Purchase.ID, result.Purchase.RunID, started)
	}
	return result, err
}

func (s *Service) dispenseReservation(ctx context.Context, tx Repository, id, key, hash string, request DispenseRequest) (DispenseView, error) {
	purchase, err := tx.Purchase(ctx, id)
	if err != nil {
		return DispenseView{}, fmt.Errorf("read purchase reservation: %w", err)
	}
	if purchase.DispenseStatus == domain.DispenseCanceled {
		return DispenseView{Purchase: purchaseView(purchase)}, nil
	}
	if err := checkDispenseRequest(purchase, request); err != nil {
		return DispenseView{}, err
	}
	slot, err := tx.Slot(ctx, purchase.SlotID)
	if err != nil {
		return DispenseView{}, fmt.Errorf("read reserved slot: %w", err)
	}
	if reason := slotSafetyReason(slot); reason != "" {
		return DispenseView{}, domain.NewError(reason, "The reserved slot is unavailable for dispensing")
	}
	batch, found := reservedBatch(slot, purchase.BatchID)
	if !found || batch.ReservedQty <= 0 {
		return DispenseView{}, domain.NewError("reservation_unavailable", "This purchase has no inventory reservation to dispense")
	}
	now := s.now().UTC()
	if !batch.ExpiresAt.After(now) {
		return s.releaseExpiredPurchase(ctx, tx, purchase, slot, batch, now)
	}
	attempt := domain.DispenseAttempt{
		ID: s.newID(), PurchaseID: id, SlotID: slot.ID, IdempotencyKey: key, RequestHash: hash, CreatedAt: now,
	}
	return s.completeDispenseAttempt(ctx, tx, purchase, slot, batch, attempt)
}

func checkDispenseRequest(purchase domain.Purchase, request DispenseRequest) error {
	switch purchase.DispenseStatus {
	case domain.DispenseCompleted:
		return domain.NewError("already_dispensed", "This purchase has already been dispensed")
	case domain.DispenseFailed:
		if request.RetryAttemptID == "" || request.RetryAttemptID != purchase.LastAttemptID {
			return domain.NewError("retry_required", "Retry using this purchase's latest failed attempt ID")
		}
	case domain.DispensePending:
		if request.RetryAttemptID != "" {
			return domain.NewError("retry_required", "This purchase has no failed attempt to retry")
		}
	default:
		return domain.NewError("reservation_unavailable", "This purchase has no inventory reservation to dispense")
	}
	if purchase.ReservationStatus != "held" {
		return domain.NewError("reservation_unavailable", "This purchase has no inventory reservation to dispense")
	}
	if purchase.PaymentStatus != "authorized" && purchase.PaymentStatus != "voided" {
		return fmt.Errorf("held purchase %s has unexpected payment status", purchase.ID)
	}
	return nil
}

func reservedBatch(slot domain.Slot, id string) (domain.Batch, bool) {
	for _, batch := range slot.InventoryBatches() {
		if batch.ID == id {
			return batch, true
		}
	}
	return domain.Batch{}, false
}

func (s *Service) completeDispenseAttempt(ctx context.Context, tx Repository, purchase domain.Purchase, slot domain.Slot, batch domain.Batch, attempt domain.DispenseAttempt) (DispenseView, error) {
	if purchase.PaymentStatus == "voided" {
		// Historical jams voided the authorization before the separate retry flow existed.
		if err := s.payment.Authorize(ctx, purchase.ID, purchase.PriceMinor); err != nil {
			return DispenseView{}, fmt.Errorf("reauthorize mock payment: %w", err)
		}
		purchase.PaymentStatus = "authorized"
	}
	outcome, err := s.dispenser.Dispense(ctx, purchase.ID, slot.ID, batch.ID)
	if err != nil {
		return DispenseView{}, fmt.Errorf("run mock dispenser: %w", err)
	}
	now := s.now().UTC()
	attempt.CompletedAt = now
	purchase.LastAttemptID, purchase.UpdatedAt, purchase.SimulatorOutcome = attempt.ID, now, string(outcome)
	switch outcome {
	case DispenseSuccess:
		if err := s.recordSuccessfulDispense(ctx, tx, &purchase, &batch, now); err != nil {
			return DispenseView{}, err
		}
	case DispenseJam:
		purchase.DispenseStatus, attempt.FailureReason = domain.DispenseFailed, "mechanical_jam"
		slot.FaultCount++
	default:
		return DispenseView{}, fmt.Errorf("mock dispenser returned an unsupported outcome")
	}
	attempt.Status = purchase.DispenseStatus
	return s.saveDispenseAttempt(ctx, tx, slot, purchase, attempt, now)
}

func (s *Service) recordSuccessfulDispense(ctx context.Context, tx Repository, purchase *domain.Purchase, batch *domain.Batch, now time.Time) error {
	if err := s.payment.Capture(ctx, purchase.ID); err != nil {
		return fmt.Errorf("capture mock payment: %w", err)
	}
	batch.Qty--
	batch.ReservedQty--
	if err := tx.UpdateBatch(ctx, *batch); err != nil {
		return fmt.Errorf("consume reserved inventory: %w", err)
	}
	purchase.PaymentStatus, purchase.DispenseStatus, purchase.ReservationStatus = "captured", domain.DispenseCompleted, "released"
	purchase.ChargedMinor = purchase.PriceMinor
	runID, err := s.queueRun(ctx, tx, "purchase", purchase.ID, triggerPayload{
		SKUID: purchase.SKUID, SlotID: purchase.SlotID, PurchaseID: purchase.ID,
	}, now)
	purchase.RunID = runID
	return err
}

func (s *Service) saveDispenseAttempt(ctx context.Context, tx Repository, slot domain.Slot, purchase domain.Purchase, attempt domain.DispenseAttempt, now time.Time) (DispenseView, error) {
	result := DispenseView{Purchase: purchaseView(purchase), Attempt: &DispenseAttemptView{
		ID: attempt.ID, Status: attempt.Status, FailureReason: attempt.FailureReason,
		CreatedAt: attempt.CreatedAt, CompletedAt: attempt.CompletedAt,
	}}
	var err error
	attempt.ResponseJSON, err = json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode dispense result: %w", err)
	}
	if err := tx.SaveDispenseAttempt(ctx, attempt); err != nil {
		return result, fmt.Errorf("save dispense attempt: %w", err)
	}
	if err := tx.UpdatePurchase(ctx, purchase); err != nil {
		return result, fmt.Errorf("update dispensed purchase: %w", err)
	}
	result.MaintenanceRequested, err = s.evaluateMaintenance(ctx, tx, &slot, attempt, now)
	if err != nil {
		return result, err
	}
	if result.MaintenanceRequested {
		response, err := json.Marshal(result)
		if err != nil {
			return result, fmt.Errorf("encode dispense result with maintenance: %w", err)
		}
		if err := tx.UpdateDispenseAttemptResponse(ctx, attempt.ID, response); err != nil {
			return result, fmt.Errorf("save dispense result with maintenance: %w", err)
		}
	}
	return result, updateStockSlot(ctx, tx, slot, now)
}

func (s *Service) releaseExpiredPurchase(ctx context.Context, tx Repository, purchase domain.Purchase, slot domain.Slot, batch domain.Batch, now time.Time) (DispenseView, error) {
	if purchase.PaymentStatus == "authorized" {
		if err := s.payment.Void(ctx, purchase.ID); err != nil {
			return DispenseView{}, fmt.Errorf("void expired authorization: %w", err)
		}
	}
	batch.ReservedQty--
	if err := tx.UpdateBatch(ctx, batch); err != nil {
		return DispenseView{}, fmt.Errorf("release expired reservation: %w", err)
	}
	purchase.PaymentStatus, purchase.DispenseStatus, purchase.ReservationStatus = "voided", domain.DispenseCanceled, "released"
	purchase.UpdatedAt = now
	if err := tx.UpdatePurchase(ctx, purchase); err != nil {
		return DispenseView{}, fmt.Errorf("cancel expired purchase: %w", err)
	}
	return DispenseView{Purchase: purchaseView(purchase)}, updateStockSlot(ctx, tx, slot, now)
}
