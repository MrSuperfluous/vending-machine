package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"vending/internal/domain"
)

const (
	maintenanceAwaitingApproval = "AWAITING_APPROVAL"
	maintenanceApproved         = "APPROVED"
	maintenanceInProgress       = "IN_PROGRESS"
	maintenanceCompleted        = "COMPLETED"
	maintenanceRejected         = "REJECTED"
)

type MaintenanceSlot struct {
	SlotID string        `json:"slot_id"`
	Health domain.Health `json:"health"`
	domain.MaintenanceMetrics
}

type MaintenanceOverview struct {
	Requests []domain.MaintenanceRequest `json:"requests"`
	Slots    []MaintenanceSlot           `json:"slots"`
}

func (s *Service) MaintenanceRequests(ctx context.Context) (MaintenanceOverview, error) {
	var result MaintenanceOverview
	err := s.store.Read(ctx, func(tx Repository) error {
		var err error
		result.Requests, err = tx.MaintenanceRequests(ctx)
		if err != nil {
			return fmt.Errorf("read maintenance requests: %w", err)
		}
		slots, err := tx.Slots(ctx)
		if err != nil {
			return fmt.Errorf("read maintenance slots: %w", err)
		}
		result.Slots = make([]MaintenanceSlot, 0, len(slots))
		for _, slot := range slots {
			decision, err := s.readMaintenanceDecision(ctx, tx, slot.ID)
			if err != nil {
				return err
			}
			result.Slots = append(result.Slots, MaintenanceSlot{
				SlotID: slot.ID, Health: slot.Health, MaintenanceMetrics: decision.Metrics,
			})
		}
		return nil
	})
	return result, err
}

func (s *Service) ShouldRequestMaintenance(ctx context.Context, slotID string) (MaintenanceDecision, error) {
	var decision MaintenanceDecision
	err := s.store.Read(ctx, func(tx Repository) error {
		if _, err := tx.Slot(ctx, slotID); err != nil {
			return fmt.Errorf("read slot for maintenance decision: %w", err)
		}
		var err error
		decision, err = s.readMaintenanceDecision(ctx, tx, slotID)
		return err
	})
	return decision, err
}

func (s *Service) readMaintenanceDecision(ctx context.Context, tx Repository, slotID string) (MaintenanceDecision, error) {
	attempts, err := tx.RecentDispenseAttempts(ctx, slotID, s.maintenancePolicy.WindowSize)
	if err != nil {
		return MaintenanceDecision{}, fmt.Errorf("read dispense history for maintenance: %w", err)
	}
	return s.maintenancePolicy.Evaluate(attempts), nil
}

func (s *Service) evaluateMaintenance(ctx context.Context, tx Repository, slot *domain.Slot,
	attempt domain.DispenseAttempt, now time.Time) (bool, error) {
	decision, err := s.readMaintenanceDecision(ctx, tx, slot.ID)
	if err != nil {
		return false, err
	}
	evaluation := domain.MaintenanceEvaluation{
		ID: s.newID(), SlotID: slot.ID, DispenseAttemptID: attempt.ID, TriggerReason: decision.Reason,
		Metrics: decision.Metrics, CreatedAt: now,
	}
	requested := false
	if decision.Required {
		request, err := tx.ActiveMaintenanceRequest(ctx, slot.ID)
		if errors.Is(err, domain.ErrNotFound) {
			request = domain.MaintenanceRequest{
				ID: s.newID(), SlotID: slot.ID, Status: maintenanceAwaitingApproval, TriggerReason: decision.Reason,
				Metrics: decision.Metrics, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.SaveMaintenanceRequest(ctx, request); err != nil {
				return false, fmt.Errorf("create maintenance request: %w", err)
			}
			requested = true
		} else if err != nil {
			return false, fmt.Errorf("read active maintenance request: %w", err)
		}
		slot.Health = domain.HealthBlocked
		evaluation.RequestID = request.ID
	}
	if err := tx.SaveMaintenanceEvaluation(ctx, evaluation); err != nil {
		return false, fmt.Errorf("record maintenance evaluation: %w", err)
	}
	return requested, nil
}

func (s *Service) DecideMaintenance(ctx context.Context, id, key, action string) (domain.MaintenanceRequest, error) {
	var result domain.MaintenanceRequest
	if err := validateKey(key); err != nil {
		return result, err
	}
	err := s.store.Write(ctx, func(tx Repository) error {
		previous, err := tx.MaintenanceEventByKey(ctx, key)
		switch {
		case err == nil && previous.RequestID == id && previous.Kind == action:
			if err := json.Unmarshal(previous.ResponseJSON, &result); err != nil {
				return fmt.Errorf("read saved maintenance response: %w", err)
			}
			return nil
		case err == nil:
			return domain.NewError("idempotency_conflict", "Idempotency-Key was already used with a different maintenance action")
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read maintenance event: %w", err)
		}

		result, err = tx.MaintenanceRequest(ctx, id)
		if err != nil {
			return fmt.Errorf("read maintenance request: %w", err)
		}
		now := s.now().UTC()
		if err := s.transitionMaintenance(ctx, tx, &result, action, now); err != nil {
			return err
		}
		result.UpdatedAt = now
		if err := tx.SaveMaintenanceRequest(ctx, result); err != nil {
			return fmt.Errorf("save maintenance request decision: %w", err)
		}
		return s.saveMaintenanceEvent(ctx, tx, result, action, key, now)
	})
	return result, err
}

func (s *Service) transitionMaintenance(ctx context.Context, tx Repository, request *domain.MaintenanceRequest, action string, now time.Time) error {
	switch action {
	case "approve":
		if request.Status == maintenanceRejected {
			if err := reconsiderMaintenance(ctx, tx, *request); err != nil {
				return err
			}
		} else if request.Status != maintenanceAwaitingApproval {
			return domain.NewError("maintenance_not_awaiting_approval", "Maintenance is no longer awaiting a decision")
		}
		request.Status = maintenanceApproved
	case "reject":
		if request.Status != maintenanceAwaitingApproval {
			return domain.NewError("maintenance_not_awaiting_approval", "Maintenance is no longer awaiting a decision")
		}
		request.Status = maintenanceRejected
	case "execute":
		if request.Status != maintenanceApproved {
			return domain.NewError("maintenance_not_approved", "Only approved maintenance can be executed")
		}
		return s.executeMaintenance(ctx, tx, request, now)
	default:
		return domain.NewError("invalid_request", "Unknown maintenance action")
	}
	return nil
}

func reconsiderMaintenance(ctx context.Context, tx Repository, request domain.MaintenanceRequest) error {
	slot, err := tx.Slot(ctx, request.SlotID)
	if err != nil {
		return fmt.Errorf("read blocked slot for reconsideration: %w", err)
	}
	if slot.Health != domain.HealthHealthy {
		requests, err := tx.MaintenanceRequests(ctx)
		if err != nil {
			return fmt.Errorf("read previous maintenance decisions: %w", err)
		}
		for _, recent := range requests {
			if recent.SlotID == slot.ID {
				if recent.ID == request.ID {
					return nil
				}
				break
			}
		}
	}
	return domain.NewError("maintenance_conflict", "Only the latest rejected request for a blocked slot can be reconsidered")
}

func (s *Service) saveMaintenanceEvent(ctx context.Context, tx Repository, request domain.MaintenanceRequest, kind, key string, now time.Time) error {
	response, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode maintenance event: %w", err)
	}
	if err := tx.SaveMaintenanceEvent(ctx, domain.MaintenanceEvent{
		ID: s.newID(), RequestID: request.ID, Kind: kind, IdempotencyKey: key, ResponseJSON: response, CreatedAt: now,
	}); err != nil {
		return fmt.Errorf("save maintenance event: %w", err)
	}
	return nil
}
