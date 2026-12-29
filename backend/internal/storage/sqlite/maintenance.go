package sqlite

import (
	"context"
	"fmt"

	"vending/internal/domain"
)

const maintenanceColumns = `id, slot_id, status, trigger_reason, COALESCE(repair_outcome, ''),
	attempt_count, failed_count, consecutive_failures, failure_rate_bps,
	inventory_loss_qty, inventory_loss_minor, refunded_minor, created_at, updated_at, completed_at`

func scanMaintenanceRequest(row scanner) (domain.MaintenanceRequest, error) {
	var request domain.MaintenanceRequest
	var created, updated, completed scanTime
	err := row.Scan(&request.ID, &request.SlotID, &request.Status, &request.TriggerReason, &request.RepairOutcome,
		&request.Metrics.AttemptCount, &request.Metrics.FailedCount, &request.Metrics.ConsecutiveFailures,
		&request.Metrics.FailureRateBPS, &request.InventoryLossQty, &request.InventoryLossMinor,
		&request.RefundedMinor, &created, &updated, &completed)
	if err != nil {
		return domain.MaintenanceRequest{}, lookupError("read maintenance request", err)
	}
	request.CreatedAt, request.UpdatedAt, request.CompletedAt = created.value, updated.value, completed.pointer()
	return request, nil
}

func (repo repository) MaintenanceRequests(ctx context.Context) ([]domain.MaintenanceRequest, error) {
	rows, err := repo.tx.QueryContext(ctx, "SELECT "+maintenanceColumns+" FROM maintenance_requests ORDER BY created_at DESC, rowid DESC")
	if err != nil {
		return nil, fmt.Errorf("list maintenance requests: %w", err)
	}
	defer rows.Close()
	requests := make([]domain.MaintenanceRequest, 0)
	for rows.Next() {
		request, err := scanMaintenanceRequest(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, request)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read maintenance requests: %w", err)
	}
	return requests, nil
}

func (repo repository) MaintenanceRequest(ctx context.Context, id string) (domain.MaintenanceRequest, error) {
	return scanMaintenanceRequest(repo.tx.QueryRowContext(ctx,
		"SELECT "+maintenanceColumns+" FROM maintenance_requests WHERE id = ?", id))
}

func (repo repository) ActiveMaintenanceRequest(ctx context.Context, slotID string) (domain.MaintenanceRequest, error) {
	return scanMaintenanceRequest(repo.tx.QueryRowContext(ctx, "SELECT "+maintenanceColumns+` FROM maintenance_requests
		WHERE slot_id = ? AND status IN ('AWAITING_APPROVAL', 'APPROVED', 'IN_PROGRESS')`, slotID))
}

func (repo repository) SaveMaintenanceRequest(ctx context.Context, request domain.MaintenanceRequest) error {
	metrics := request.Metrics
	// Sequence records the exact attempt boundary, including attempts that share the clock time of the repair.
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO maintenance_requests
		(id, slot_id, status, trigger_reason, attempt_count, failed_count, consecutive_failures, failure_rate_bps,
		 repair_outcome, inventory_loss_qty, inventory_loss_minor, refunded_minor, created_at, updated_at, completed_at,
		 repair_attempt_sequence)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?,
		        CASE WHEN ? = 'COMPLETED' THEN COALESCE((SELECT MAX(sequence) FROM dispense_attempts WHERE slot_id = ?), 0) ELSE 0 END)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, repair_outcome = excluded.repair_outcome,
			inventory_loss_qty = excluded.inventory_loss_qty, inventory_loss_minor = excluded.inventory_loss_minor,
			refunded_minor = excluded.refunded_minor, updated_at = excluded.updated_at, completed_at = excluded.completed_at,
			repair_attempt_sequence = excluded.repair_attempt_sequence
		WHERE maintenance_requests.status <> 'COMPLETED'`,
		request.ID, request.SlotID, request.Status, request.TriggerReason, metrics.AttemptCount, metrics.FailedCount,
		metrics.ConsecutiveFailures, metrics.FailureRateBPS, request.RepairOutcome, request.InventoryLossQty,
		request.InventoryLossMinor, request.RefundedMinor, timestamp(request.CreatedAt), timestamp(request.UpdatedAt),
		timestampOrNull(request.CompletedAt), request.Status, request.SlotID)
	if err != nil {
		return fmt.Errorf("save maintenance request: %w", err)
	}
	return nil
}

func (repo repository) SaveMaintenanceEvaluation(ctx context.Context, evaluation domain.MaintenanceEvaluation) error {
	metrics := evaluation.Metrics
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO maintenance_evaluations
		(id, slot_id, dispense_attempt_id, request_id, trigger_reason, attempt_count, failed_count,
		 consecutive_failures, failure_rate_bps, created_at)
		VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?)`, evaluation.ID, evaluation.SlotID,
		evaluation.DispenseAttemptID, evaluation.RequestID, evaluation.TriggerReason, metrics.AttemptCount, metrics.FailedCount,
		metrics.ConsecutiveFailures, metrics.FailureRateBPS, timestamp(evaluation.CreatedAt))
	if err != nil {
		return fmt.Errorf("save maintenance evaluation: %w", err)
	}
	return nil
}

func (repo repository) MaintenanceEventByKey(ctx context.Context, key string) (domain.MaintenanceEvent, error) {
	var event domain.MaintenanceEvent
	var response []byte
	var created scanTime
	err := repo.tx.QueryRowContext(ctx, `SELECT id, request_id, kind, idempotency_key, response_json, created_at
		FROM maintenance_events WHERE idempotency_key = ?`, key).
		Scan(&event.ID, &event.RequestID, &event.Kind, &event.IdempotencyKey, &response, &created)
	if err != nil {
		return domain.MaintenanceEvent{}, lookupError("read maintenance event", err)
	}
	event.ResponseJSON, event.CreatedAt = response, created.value
	return event, nil
}

func (repo repository) SaveMaintenanceEvent(ctx context.Context, event domain.MaintenanceEvent) error {
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO maintenance_events
		(id, request_id, kind, idempotency_key, response_json, created_at) VALUES (?, ?, ?, NULLIF(?, ''), ?, ?)`,
		event.ID, event.RequestID, event.Kind, event.IdempotencyKey, jsonText(event.ResponseJSON), timestamp(event.CreatedAt))
	if err != nil {
		return fmt.Errorf("save maintenance event: %w", err)
	}
	return nil
}
