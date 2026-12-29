package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"vending/internal/domain"
)

const attemptColumns = `sequence, id, purchase_id, slot_id, status, COALESCE(failure_reason, ''),
	COALESCE(idempotency_key, ''), request_hash, response_json, created_at, completed_at`

func scanDispenseAttempt(row scanner) (domain.DispenseAttempt, error) {
	var attempt domain.DispenseAttempt
	var created, completed scanTime
	var response string
	err := row.Scan(&attempt.Sequence, &attempt.ID, &attempt.PurchaseID, &attempt.SlotID, &attempt.Status,
		&attempt.FailureReason, &attempt.IdempotencyKey, &attempt.RequestHash, &response, &created, &completed)
	if err != nil {
		return domain.DispenseAttempt{}, lookupError("read dispense attempt", err)
	}
	attempt.ResponseJSON = []byte(response)
	attempt.CreatedAt, attempt.CompletedAt = created.value, completed.value
	return attempt, nil
}

func (repo repository) DispenseAttemptByKey(ctx context.Context, key string) (domain.DispenseAttempt, error) {
	return scanDispenseAttempt(repo.tx.QueryRowContext(ctx,
		"SELECT "+attemptColumns+" FROM dispense_attempts WHERE idempotency_key = ?", key))
}

func (repo repository) SaveDispenseAttempt(ctx context.Context, attempt domain.DispenseAttempt) error {
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO dispense_attempts
		(id, purchase_id, slot_id, status, failure_reason, idempotency_key, request_hash, response_json, created_at, completed_at)
		VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?)`, attempt.ID, attempt.PurchaseID, attempt.SlotID, attempt.Status,
		attempt.FailureReason, attempt.IdempotencyKey, attempt.RequestHash, string(attempt.ResponseJSON),
		timestamp(attempt.CreatedAt), timestamp(attempt.CompletedAt))
	if err != nil {
		return fmt.Errorf("save dispense attempt: %w", err)
	}
	return nil
}

func (repo repository) UpdateDispenseAttemptResponse(ctx context.Context, id string, response json.RawMessage) error {
	result, err := repo.tx.ExecContext(ctx, "UPDATE dispense_attempts SET response_json = ? WHERE id = ?", string(response), id)
	return mutationResult("update dispense attempt response", result, err)
}

func (repo repository) RecentDispenseAttempts(ctx context.Context, slotID string, limit int) ([]domain.DispenseAttempt, error) {
	rows, err := repo.tx.QueryContext(ctx, "SELECT "+attemptColumns+` FROM dispense_attempts
		WHERE slot_id = ? AND sequence > COALESCE((SELECT MAX(repair_attempt_sequence) FROM maintenance_requests
			WHERE slot_id = ? AND status = 'COMPLETED'), 0)
		ORDER BY sequence DESC LIMIT ?`, slotID, slotID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent dispense attempts: %w", err)
	}
	defer rows.Close()
	attempts := make([]domain.DispenseAttempt, 0)
	for rows.Next() {
		attempt, err := scanDispenseAttempt(rows)
		if err != nil {
			return nil, err
		}
		attempts = append(attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read recent dispense attempts: %w", err)
	}
	return attempts, nil
}

func mutationResult(operation string, result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	changed, err := affected(result)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if !changed {
		return fmt.Errorf("%s: %w", operation, domain.ErrNotFound)
	}
	return nil
}
