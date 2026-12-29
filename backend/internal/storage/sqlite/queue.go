package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"vending/internal/domain"
	"vending/internal/evaluation"
)

func (db *DB) Claim(ctx context.Context, now time.Time, lease time.Duration, maxAttempts int) (domain.EvaluationRun, bool, error) {
	var run domain.EvaluationRun
	found := false
	current := timestamp(now)
	err := db.writeTx(ctx, func(repo repository) error {
		var err error
		run, err = repo.failExhaustedRun(ctx, current, maxAttempts)
		if !errors.Is(err, sql.ErrNoRows) {
			found = err == nil
			return err
		}
		const candidate = ` FROM evaluation_runs WHERE attempt_count < ? AND
			((status = 'queued' AND next_attempt_at <= ?) OR (status = 'running' AND lease_expires_at <= ?))
			ORDER BY next_attempt_at, created_at, id LIMIT 1`
		var observedID string
		var queued scanTime
		// A retry waits from when it was requeued. A recovery waits from the previous lease expiry.
		_ = repo.tx.QueryRowContext(ctx, `SELECT id, CASE WHEN status = 'running' THEN lease_expires_at ELSE updated_at END`+
			candidate, maxAttempts, current, current).Scan(&observedID, &queued)
		run, err = scanRun(repo.tx.QueryRowContext(ctx, `UPDATE evaluation_runs SET
			status = 'running', attempt_count = attempt_count + 1, lease_expires_at = ?, updated_at = ?, provider_mode = ?
			WHERE id = (SELECT id`+candidate+`) RETURNING `+runColumns,
			timestamp(now.Add(lease)), current, db.providerMode, maxAttempts, current, current))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim evaluation run: %w", err)
		}
		if run.ID == observedID {
			run.QueueSince = queued.pointer()
		}
		found = true
		return nil
	})
	return run, found && err == nil, err
}

func (repo repository) failExhaustedRun(ctx context.Context, now string, maxAttempts int) (domain.EvaluationRun, error) {
	run, err := scanRun(repo.tx.QueryRowContext(ctx, `UPDATE evaluation_runs SET status = 'failed',
		error_json = CASE WHEN status = 'running' THEN ? ELSE ? END, lease_expires_at = NULL, updated_at = ?
		WHERE id = (
			SELECT id FROM evaluation_runs WHERE attempt_count >= ?
				AND (status = 'queued' OR (status = 'running' AND lease_expires_at <= ?))
			ORDER BY created_at, id LIMIT 1
		) RETURNING `+runColumns,
		`{"code":"lease_exhausted","message":"Evaluation lease expired on the last permitted attempt"}`,
		`{"code":"attempts_exhausted","message":"Evaluation reached its permitted attempt count"}`,
		now, maxAttempts, now))
	if err != nil {
		return domain.EvaluationRun{}, fmt.Errorf("fail exhausted evaluation: %w", err)
	}
	return run, nil
}

func (db *DB) SaveRejectedActions(ctx context.Context, runID string, attempt int, now time.Time, actions []domain.EvaluationAction) error {
	for _, action := range actions {
		if action.Status != domain.ActionRejected {
			return fmt.Errorf("only rejected proposals can be saved before completion")
		}
	}
	return db.writeTx(ctx, func(repo repository) error {
		var live bool
		err := repo.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM evaluation_runs
			WHERE id = ? AND status = 'running' AND attempt_count = ? AND lease_expires_at > ?)`,
			runID, attempt, timestamp(now)).Scan(&live)
		if err != nil {
			return fmt.Errorf("fence rejected proposals: %w", err)
		}
		if !live {
			return domain.ErrStaleClaim
		}
		return repo.finishCommercial(ctx, runID, attempt, now, actions, nil)
	})
}

func (db *DB) SaveStep(ctx context.Context, runID string, attempt int, now time.Time, step domain.EvaluationStep) error {
	return db.writeTx(ctx, func(repo repository) error {
		result, err := repo.tx.ExecContext(ctx, `INSERT INTO evaluation_steps
			(id, run_id, attempt_number, sequence, step_type, evaluation_type, input_json, output_json,
			status, duration_ms, error_json, created_at, updated_at)
			SELECT ?, id, attempt_count, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? FROM evaluation_runs
			WHERE id = ? AND status = 'running' AND attempt_count = ? AND lease_expires_at > ?`,
			step.ID, step.Sequence, step.StepType, step.EvaluationType, jsonText(step.InputJSON), jsonText(step.OutputJSON),
			step.Status, step.DurationMS, jsonText(step.ErrorJSON), timestamp(step.CreatedAt), timestamp(step.UpdatedAt),
			runID, attempt, timestamp(now))
		return fencedResult("save evaluation step", result, err)
	})
}

func (db *DB) Finish(ctx context.Context, runID string, attempt int, now time.Time, result evaluation.Completion) error {
	status, next := domain.RunCompleted, now
	if len(result.Error) > 0 {
		status = domain.RunFailed
		if result.RetryAt != nil {
			status, next = domain.RunQueued, *result.RetryAt
		}
	}
	return db.writeTx(ctx, func(repo repository) error {
		change, err := repo.tx.ExecContext(ctx, `UPDATE evaluation_runs SET status = ?, next_attempt_at = ?,
			lease_expires_at = NULL, outcome_json = ?, error_json = ?, updated_at = ?
			WHERE id = ? AND status = 'running' AND attempt_count = ? AND lease_expires_at > ?`,
			status, timestamp(next), jsonText(result.Outcome), jsonText(result.Error), timestamp(now),
			runID, attempt, timestamp(now))
		if err := fencedResult("finish evaluation", change, err); err != nil {
			return err
		}
		if status != domain.RunCompleted {
			return nil
		}
		return repo.completeCommercial(ctx, runID, attempt, now, result)
	})
}

func (repo repository) saveFingerprints(ctx context.Context, runID string, states []domain.EvaluationState) error {
	for _, state := range states {
		_, err := repo.tx.ExecContext(ctx, `INSERT INTO evaluation_state
			(evaluation_type, scope_id, input_fingerprint, policy_version, provider_mode, last_run_id, evaluated_at, snapshot_json)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(evaluation_type, scope_id) DO UPDATE SET
				input_fingerprint = excluded.input_fingerprint, policy_version = excluded.policy_version,
				provider_mode = excluded.provider_mode, last_run_id = excluded.last_run_id,
				evaluated_at = excluded.evaluated_at, snapshot_json = excluded.snapshot_json
			WHERE excluded.evaluated_at >= evaluation_state.evaluated_at`,
			state.EvaluationType, state.ScopeID, state.InputFingerprint, state.PolicyVersion, state.ProviderMode,
			runID, timestamp(state.EvaluatedAt), jsonText(state.SnapshotJSON))
		if err != nil {
			return fmt.Errorf("save evaluation fingerprint: %w", err)
		}
	}
	return nil
}

func fencedResult(operation string, result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	changed, err := affected(result)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if !changed {
		return fmt.Errorf("%s: %w", operation, domain.ErrStaleClaim)
	}
	return nil
}

func (db *DB) EnqueueScheduled(ctx context.Context, triggerKey, triggerType string, scheduledAt time.Time) (bool, error) {
	payload, err := json.Marshal(struct {
		ScheduledAt time.Time `json:"scheduled_at"`
	}{ScheduledAt: scheduledAt.UTC()})
	if err != nil {
		return false, fmt.Errorf("encode scheduled trigger: %w", err)
	}
	var inserted bool
	err = db.writeTx(ctx, func(repo repository) error {
		run := domain.EvaluationRun{
			ID: "schedule-" + triggerKey, TriggerKey: triggerKey, TriggerType: triggerType,
			TriggerPayload: payload, Status: domain.RunQueued, ProviderMode: db.providerMode,
			NextAttemptAt: scheduledAt, CreatedAt: scheduledAt, UpdatedAt: scheduledAt,
		}
		result, err := repo.tx.ExecContext(ctx, insertRun+" ON CONFLICT(trigger_key) DO NOTHING", runValues(run)...)
		if err != nil {
			return fmt.Errorf("queue scheduled evaluation: %w", err)
		}
		inserted, err = affected(result)
		return err
	})
	return inserted && err == nil, err
}
