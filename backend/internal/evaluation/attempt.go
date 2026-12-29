package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"vending/internal/domain"
)

type errorEvidence struct {
	Stage   string `json:"stage"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type stageError struct {
	evidence errorEvidence
	cause    error
}

func failure(stage, code, message string, cause error) *stageError {
	return &stageError{evidence: errorEvidence{Stage: stage, Code: code, Message: message}, cause: cause}
}

func (e *stageError) Error() string { return fmt.Sprintf("%s: %v", e.evidence.Code, e.cause) }
func (e *stageError) Unwrap() error { return e.cause }

type stage struct {
	kind           string
	evaluationType string
	started        time.Time
	durationMS     *int64
	input          any
	output         any
	failure        *stageError
}

type attemptJournal struct {
	ctx      context.Context
	store    Store
	now      func() time.Time
	logger   *slog.Logger
	run      domain.EvaluationRun
	sequence int
}

func (j *attemptJournal) record(operation stage) error {
	duration := time.Since(operation.started).Milliseconds()
	if operation.durationMS != nil {
		duration = *operation.durationMS
	}
	now := j.now().UTC()
	j.sequence++
	step := domain.EvaluationStep{
		ID:    fmt.Sprintf("%s:%d:%d", j.run.ID, j.run.AttemptCount, j.sequence),
		RunID: j.run.ID, AttemptNumber: j.run.AttemptCount, Sequence: j.sequence,
		StepType: operation.kind, EvaluationType: operation.evaluationType,
		Status: domain.RunCompleted, DurationMS: duration, CreatedAt: now, UpdatedAt: now,
	}
	if err := encodeStep(&step, operation); err != nil {
		return failure("persistence", "step_encode_failed", "Could not encode evaluation evidence.", err)
	}

	started := time.Now()
	if err := j.store.SaveStep(j.ctx, j.run.ID, j.run.AttemptCount, now, step); err != nil {
		return failure("persistence", "step_write_failed", "Could not save evaluation evidence.", err)
	}
	j.logger.DebugContext(j.ctx, "evaluation_step_persisted", "operation", "evaluation.persist_step",
		"step_type", operation.kind, "evaluation_type", operation.evaluationType, "outcome", step.Status,
		"step_duration_ms", duration, "duration_ms", time.Since(started).Milliseconds())
	if operation.failure != nil {
		return operation.failure
	}
	return nil
}

func (j *attemptJournal) agentEvidence(evidence AgentEvidence) error {
	operation := stage{kind: evidence.StepType, evaluationType: evidence.Agent, durationMS: &evidence.DurationMS,
		input: evidence.Input, output: evidence.Output}
	if evidence.ErrorCode != "" {
		message := evidence.ErrorMessage
		if message == "" {
			message = "The agent stage returned an error."
		}
		operation.failure = failure(operation.kind, evidence.ErrorCode, message, nil)
	}
	err := j.record(operation)
	if operation.failure != nil && err == operation.failure {
		return nil
	}
	return err
}

func encodeStep(step *domain.EvaluationStep, operation stage) error {
	input, err := json.Marshal(operation.input)
	if err != nil {
		return fmt.Errorf("encode step input: %w", err)
	}
	output, err := json.Marshal(operation.output)
	if err != nil {
		return fmt.Errorf("encode step output: %w", err)
	}
	step.InputJSON, step.OutputJSON = input, output
	if operation.failure != nil {
		step.Status = domain.RunFailed
		step.ErrorJSON, err = json.Marshal(operation.failure.evidence)
		if err != nil {
			return fmt.Errorf("encode step failure: %w", err)
		}
	}
	return nil
}
