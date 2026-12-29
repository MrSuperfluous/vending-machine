package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"vending/internal/evaluation"
	"vending/internal/observability"
)

func (repo repository) completeCommercial(ctx context.Context, runID string, attempt int, now time.Time, result evaluation.Completion) error {
	if len(result.Actions) > 0 || len(result.Pricing) > 0 {
		started := time.Now()
		actionCtx, span := observability.StartSpanAt(ctx, "action_execution", started)
		err := repo.finishCommercial(actionCtx, runID, attempt, now, result.Actions, result.Pricing)
		span.EndError(err, observability.SpanMetadata{})
		if err != nil {
			return err
		}
		if err := repo.recordActionExecution(ctx, runID, attempt, now, time.Since(started), result); err != nil {
			return err
		}
	}
	if len(result.Lessons) > 0 {
		if err := repo.saveLessons(ctx, runID, now, result.Lessons); err != nil {
			return err
		}
	}
	return repo.saveFingerprints(ctx, runID, result.States)
}

func (repo repository) recordActionExecution(ctx context.Context, runID string, attempt int, now time.Time, duration time.Duration, result evaluation.Completion) error {
	evidence, err := json.Marshal(struct {
		CombinedPricingUpdates int `json:"combined_pricing_updates"`
		RecordedActions        int `json:"recorded_actions"`
	}{len(result.Pricing), len(result.Actions)})
	if err != nil {
		return fmt.Errorf("encode action execution evidence: %w", err)
	}
	_, err = repo.tx.ExecContext(ctx, `INSERT INTO evaluation_steps
		(id, run_id, attempt_number, sequence, step_type, evaluation_type, output_json, status, duration_ms, created_at, updated_at)
		SELECT ?, ?, ?, COALESCE(MAX(sequence), 0) + 1, 'action_execution', 'commercial', ?, 'completed', ?, ?, ?
		FROM evaluation_steps WHERE run_id = ? AND attempt_number = ?`,
		fmt.Sprintf("%s:%d:execution", runID, attempt), runID, attempt, string(evidence), duration.Milliseconds(),
		timestamp(now), timestamp(now), runID, attempt)
	if err != nil {
		return fmt.Errorf("record action execution: %w", err)
	}
	return nil
}
