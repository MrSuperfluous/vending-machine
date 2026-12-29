package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"vending/internal/domain"
)

type RepairOutcome string

const (
	RepairRestored         RepairOutcome = "REPAIRED"
	RepairRemovedInventory RepairOutcome = "REMOVED_STUCK_INVENTORY"
)

// SlotFixer is a local simulator without side effects outside the transaction.
type SlotFixer interface {
	FixSlot(ctx context.Context, slotID string) (RepairOutcome, error)
}

func (s *Service) executeMaintenance(ctx context.Context, tx Repository, request *domain.MaintenanceRequest, now time.Time) error {
	if s.maintenanceFixer == nil {
		return fmt.Errorf("maintenance simulator is unavailable")
	}
	slot, err := tx.Slot(ctx, request.SlotID)
	if err != nil {
		return fmt.Errorf("read slot for repair: %w", err)
	}
	request.Status, request.UpdatedAt = maintenanceInProgress, now
	if err := tx.SaveMaintenanceRequest(ctx, *request); err != nil {
		return fmt.Errorf("start maintenance: %w", err)
	}
	if err := s.saveMaintenanceEvent(ctx, tx, *request, "in_progress", "", now); err != nil {
		return err
	}
	outcome, err := s.maintenanceFixer.FixSlot(ctx, slot.ID)
	if err != nil {
		return fmt.Errorf("run repair simulation: %w", err)
	}
	switch outcome {
	case RepairRestored:
		// Outstanding reservations remain available for dispensing after repair.
	case RepairRemovedInventory:
		if err := s.removeStuckInventory(ctx, tx, slot, request, now); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unexpected repair outcome")
	}
	slot.Health, slot.FaultCount, slot.UpdatedAt = domain.HealthHealthy, 0, now
	slot.Version++
	if err := tx.UpdateSlot(ctx, slot); err != nil {
		return fmt.Errorf("save repaired slot: %w", err)
	}
	request.Status, request.RepairOutcome, request.CompletedAt = maintenanceCompleted, string(outcome), &now
	return nil
}

func (s *Service) removeStuckInventory(ctx context.Context, tx Repository, slot domain.Slot,
	request *domain.MaintenanceRequest, now time.Time) error {
	purchases, err := tx.PurchasesByReservation(ctx, slot.ID)
	if err != nil {
		return fmt.Errorf("read reserved purchases during repair: %w", err)
	}
	batches := make(map[string]*domain.Batch, len(slot.Batches))
	for i := range slot.Batches {
		batch := &slot.Batches[i]
		batches[batch.ID] = batch
	}
	affected := make(map[string]bool)
	for _, purchase := range purchases {
		if purchase.DispenseStatus != domain.DispenseFailed {
			continue
		}
		batch := batches[purchase.BatchID]
		if batch == nil || batch.Qty <= 0 || batch.ReservedQty <= 0 {
			return fmt.Errorf("stuck purchase %s has no physical reservation", purchase.ID)
		}
		if batch.CostPriceMinor > math.MaxInt64-request.InventoryLossMinor {
			return fmt.Errorf("repair inventory loss exceeds supported money range")
		}
		if err := s.cancelStuckPurchase(ctx, tx, purchase, now); err != nil {
			return err
		}
		batch.Qty--
		batch.ReservedQty--
		affected[batch.ID] = true
		request.InventoryLossQty++
		request.InventoryLossMinor += batch.CostPriceMinor
	}
	for _, batch := range slot.Batches {
		if affected[batch.ID] {
			if err := tx.UpdateBatch(ctx, batch); err != nil {
				return fmt.Errorf("remove stuck stock from batch: %w", err)
			}
		}
	}
	return nil
}

func (s *Service) cancelStuckPurchase(ctx context.Context, tx Repository, purchase domain.Purchase, now time.Time) error {
	// A failed dispense is uncaptured. Void releases an authorization; there is no cash charge to refund.
	if purchase.ChargedMinor != 0 || (purchase.PaymentStatus != "authorized" && purchase.PaymentStatus != "voided") {
		return fmt.Errorf("stuck purchase %s has invalid payment state", purchase.ID)
	}
	if purchase.PaymentStatus == "authorized" {
		if err := s.payment.Void(ctx, purchase.ID); err != nil {
			return fmt.Errorf("void authorization for removed item: %w", err)
		}
	}
	purchase.DispenseStatus, purchase.PaymentStatus, purchase.ReservationStatus = domain.DispenseCanceled, "voided", "released"
	purchase.UpdatedAt = now
	if err := tx.UpdatePurchase(ctx, purchase); err != nil {
		return fmt.Errorf("cancel purchase after stock removal: %w", err)
	}
	return nil
}
