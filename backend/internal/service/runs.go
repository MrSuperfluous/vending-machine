package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"vending/internal/domain"
)

type RunView struct {
	ID           string          `json:"id"`
	TriggerType  string          `json:"trigger_type"`
	Status       string          `json:"status"`
	AttemptCount int             `json:"attempt_count"`
	ProviderMode string          `json:"provider_mode"`
	Outcome      json.RawMessage `json:"outcome,omitempty"`
	Error        json.RawMessage `json:"error,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type RunList struct {
	Runs       []RunView `json:"runs"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

type StepView struct {
	Sequence       int             `json:"sequence"`
	StepType       string          `json:"step_type"`
	EvaluationType string          `json:"evaluation_type,omitempty"`
	Input          json.RawMessage `json:"input,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	Status         string          `json:"status"`
	DurationMS     int64           `json:"duration_ms"`
	Error          json.RawMessage `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

type AttemptView struct {
	Number int        `json:"number"`
	Steps  []StepView `json:"steps"`
}

type RunDetails struct {
	Run                 RunView                   `json:"run"`
	TriggerPayload      json.RawMessage           `json:"trigger_payload"`
	Attempts            []AttemptView             `json:"attempts"`
	Actions             []domain.EvaluationAction `json:"actions"`
	RealizedGrossProfit domain.RealizedProfit     `json:"realized_gross_profit"`
}

type runCursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
}

func parseCursor(cursor string) (runCursor, error) {
	var parsed runCursor
	if cursor == "" {
		return parsed, nil
	}
	if len(cursor) > 512 {
		return parsed, domain.NewError("invalid_cursor", "The evaluation cursor is invalid")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(decoded, &parsed) != nil || parsed.CreatedAt.IsZero() || parsed.ID == "" {
		return parsed, domain.NewError("invalid_cursor", "The evaluation cursor is invalid")
	}
	return parsed, nil
}

func (s *Service) EvaluationRuns(ctx context.Context, cursor string, limit int) (RunList, error) {
	var result RunList
	if limit < 1 || limit > 100 {
		return result, domain.NewError("invalid_limit", "limit must be from 1 to 100")
	}
	before, err := parseCursor(cursor)
	if err != nil {
		return result, err
	}
	err = s.store.Read(ctx, func(tx Repository) error {
		runs, err := tx.Runs(ctx, before.CreatedAt, before.ID, limit+1)
		if err != nil {
			return fmt.Errorf("list evaluation runs: %w", err)
		}
		if len(runs) > limit {
			runs = runs[:limit]
			last := runs[limit-1]
			data, err := json.Marshal(runCursor{CreatedAt: last.CreatedAt, ID: last.ID})
			if err != nil {
				return fmt.Errorf("encode evaluation cursor: %w", err)
			}
			result.NextCursor = base64.RawURLEncoding.EncodeToString(data)
		}
		result.Runs = make([]RunView, 0, len(runs))
		for _, run := range runs {
			result.Runs = append(result.Runs, runView(run))
		}
		return nil
	})
	return result, err
}

func (s *Service) EvaluationRun(ctx context.Context, id string) (RunDetails, error) {
	var result RunDetails
	err := s.store.Read(ctx, func(tx Repository) error {
		run, err := tx.Run(ctx, id)
		if err != nil {
			return fmt.Errorf("read evaluation run: %w", err)
		}
		steps, err := tx.Steps(ctx, id)
		if err != nil {
			return fmt.Errorf("read evaluation steps: %w", err)
		}
		result.Run = runView(run)
		result.TriggerPayload = run.TriggerPayload
		result.Actions, err = tx.ActionsForRun(ctx, id)
		if err != nil {
			return fmt.Errorf("read evaluation actions: %w", err)
		}
		result.RealizedGrossProfit, err = tx.AttributedProfit(ctx, id)
		if err != nil {
			return fmt.Errorf("read evaluation gross profit: %w", err)
		}
		result.Attempts = make([]AttemptView, run.AttemptCount)
		for index := range result.Attempts {
			result.Attempts[index] = AttemptView{Number: index + 1, Steps: []StepView{}}
		}
		for _, step := range steps {
			if step.AttemptNumber < 1 || step.AttemptNumber > len(result.Attempts) {
				return fmt.Errorf("evaluation step has no associated attempt")
			}
			attempt := &result.Attempts[step.AttemptNumber-1]
			attempt.Steps = append(attempt.Steps, StepView{
				Sequence: step.Sequence, StepType: step.StepType, EvaluationType: step.EvaluationType, Input: step.InputJSON,
				Output: step.OutputJSON, Status: step.Status, DurationMS: step.DurationMS, Error: step.ErrorJSON, CreatedAt: step.CreatedAt,
			})
		}
		return nil
	})
	return result, err
}

func runView(run domain.EvaluationRun) RunView {
	return RunView{
		ID: run.ID, TriggerType: run.TriggerType, Status: run.Status, AttemptCount: run.AttemptCount,
		ProviderMode: run.ProviderMode, Outcome: run.OutcomeJSON, Error: run.ErrorJSON, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
	}
}
