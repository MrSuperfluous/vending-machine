package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"vending/internal/domain"
)

const runColumns = `id, trigger_key, trigger_type, trigger_payload, status, attempt_count,
	next_attempt_at, lease_expires_at, provider_mode, outcome_json, error_json, created_at, updated_at`

const insertRun = "INSERT INTO evaluation_runs(" + runColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

func runValues(run domain.EvaluationRun) []any {
	return []any{run.ID, run.TriggerKey, run.TriggerType, string(run.TriggerPayload), run.Status, run.AttemptCount,
		timestamp(run.NextAttemptAt), timestampOrNull(run.LeaseExpiresAt), run.ProviderMode, jsonText(run.OutcomeJSON),
		jsonText(run.ErrorJSON), timestamp(run.CreatedAt), timestamp(run.UpdatedAt)}
}

func (repo repository) Queue(ctx context.Context, run domain.EvaluationRun) error {
	if _, err := repo.tx.ExecContext(ctx, insertRun, runValues(run)...); err != nil {
		return fmt.Errorf("queue evaluation: %w", err)
	}
	return nil
}

func scanRun(row scanner) (domain.EvaluationRun, error) {
	var run domain.EvaluationRun
	var next, lease, created, updated scanTime
	var trigger, outcome, failure []byte
	err := row.Scan(&run.ID, &run.TriggerKey, &run.TriggerType, &trigger, &run.Status, &run.AttemptCount,
		&next, &lease, &run.ProviderMode, &outcome, &failure, &created, &updated)
	run.TriggerPayload, run.OutcomeJSON, run.ErrorJSON = trigger, outcome, failure
	run.NextAttemptAt, run.LeaseExpiresAt = next.value, lease.pointer()
	run.CreatedAt, run.UpdatedAt = created.value, updated.value
	return run, err
}

func (repo repository) Run(ctx context.Context, id string) (domain.EvaluationRun, error) {
	run, err := scanRun(repo.tx.QueryRowContext(ctx, "SELECT "+runColumns+" FROM evaluation_runs WHERE id = ?", id))
	if err != nil {
		return domain.EvaluationRun{}, lookupError("read evaluation run", err)
	}
	return run, nil
}

func (repo repository) Runs(ctx context.Context, before time.Time, beforeID string, limit int) ([]domain.EvaluationRun, error) {
	query := "SELECT " + runColumns + " FROM evaluation_runs"
	var args []any
	if !before.IsZero() {
		query += " WHERE (created_at, id) < (?, ?)"
		args = append(args, timestamp(before), beforeID)
	}
	rows, err := repo.tx.QueryContext(ctx, query+" ORDER BY created_at DESC, id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("query evaluation runs: %w", err)
	}
	defer rows.Close()
	runs := make([]domain.EvaluationRun, 0, limit)
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan evaluation run: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read evaluation runs: %w", err)
	}
	return runs, nil
}

func (repo repository) Steps(ctx context.Context, runID string) ([]domain.EvaluationStep, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT id, run_id, attempt_number, sequence, step_type, evaluation_type,
		input_json, output_json, status, duration_ms, error_json, created_at, updated_at
		FROM evaluation_steps WHERE run_id = ? ORDER BY attempt_number, sequence`, runID)
	if err != nil {
		return nil, fmt.Errorf("query evaluation steps: %w", err)
	}
	defer rows.Close()
	steps := make([]domain.EvaluationStep, 0)
	for rows.Next() {
		var step domain.EvaluationStep
		var created, updated scanTime
		var input, output, failure []byte
		if err := rows.Scan(&step.ID, &step.RunID, &step.AttemptNumber, &step.Sequence, &step.StepType, &step.EvaluationType,
			&input, &output, &step.Status, &step.DurationMS, &failure, &created, &updated); err != nil {
			return nil, fmt.Errorf("scan evaluation step: %w", err)
		}
		step.InputJSON, step.OutputJSON, step.ErrorJSON = input, output, failure
		step.CreatedAt, step.UpdatedAt = created.value, updated.value
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read evaluation steps: %w", err)
	}
	return steps, nil
}

func (repo repository) fingerprints(ctx context.Context) ([]domain.EvaluationState, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT evaluation_type, scope_id, input_fingerprint, policy_version,
		provider_mode, last_run_id, evaluated_at FROM evaluation_state ORDER BY evaluation_type, scope_id`)
	if err != nil {
		return nil, fmt.Errorf("query evaluation fingerprints: %w", err)
	}
	defer rows.Close()
	states := make([]domain.EvaluationState, 0)
	for rows.Next() {
		var state domain.EvaluationState
		var evaluated scanTime
		if err := rows.Scan(&state.EvaluationType, &state.ScopeID, &state.InputFingerprint, &state.PolicyVersion,
			&state.ProviderMode, &state.LastRunID, &evaluated); err != nil {
			return nil, fmt.Errorf("scan evaluation fingerprint: %w", err)
		}
		state.EvaluatedAt = evaluated.value
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read evaluation fingerprints: %w", err)
	}
	return states, nil
}

func affected(result sql.Result) (bool, error) {
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read changed row count: %w", err)
	}
	return count > 0, nil
}
