package evaluation

import (
	"context"
	"fmt"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
)

const maxCorrections = 2

func (o orchestrator) validate(ctx context.Context, j *attemptJournal, input AgentInput, proposal Recommendations) (validationResult, int, error) {
	rejected := 0
	for round := 0; ; round++ {
		if err := ctx.Err(); err != nil {
			return validationResult{}, rejected, err
		}
		result, err := o.validateRound(ctx, j, proposal, round)
		if err != nil {
			return result, rejected, err
		}
		rejected += len(result.Rejected)
		if len(result.Issues) == 0 || round == maxCorrections {
			return result, rejected, nil
		}
		started := time.Now()
		correctionCtx, attempt := observability.StartSpan(ctx, "correction_attempt")
		proposal, err = o.agents.Correct(correctionCtx, input, proposal, result.Issues, j.agentEvidence)
		attempt.EndError(err, observability.SpanMetadata{})
		correction := stage{kind: "correction", started: started, input: result.Issues, output: proposal}
		if err != nil {
			correction.output = nil
			correction.failure = failure("correction", "correction_failed", "The agents could not correct their proposals.", err)
		}
		if err := j.record(correction); err != nil {
			return result, rejected, err
		}
	}
}

func hasActions(proposals Recommendations) bool {
	for _, price := range proposals.Pricing {
		if price.ChangePrice || price.ChangePromotion {
			return true
		}
	}
	return len(proposals.Order) != 0
}

func (o orchestrator) validateRound(ctx context.Context, j *attemptJournal, proposal Recommendations, round int) (validationResult, error) {
	operation := stage{kind: "validation", started: time.Now(), input: struct {
		Round    int             `json:"correction_attempt"`
		Proposal Recommendations `json:"proposal"`
	}{round, proposal}}
	var result validationResult
	checkCtx, check := observability.StartSpan(ctx, "backend_validation")
	if hasActions(proposal) {
		fresh, err := o.store.ReadExecution(checkCtx)
		if err == nil {
			result, err = validateBatch(checkCtx, proposal, fresh, o.now().UTC(), o.policy, o.supplier)
		}
		if err != nil {
			check.EndError(err, observability.SpanMetadata{ErrorCode: "validation_read_failed"})
			operation.failure = failure("validation", "validation_read_failed", "Fresh action validation could not finish.", err)
			return result, j.record(operation)
		}
		if len(result.Issues) == 0 {
			check.End(observability.SpanCompleted, observability.SpanMetadata{})
		} else {
			reasons := make(map[string]int64)
			for _, issue := range result.Issues {
				reasons[issue.Code]++
			}
			check.End(observability.SpanFailed, observability.SpanMetadata{ValidationFailures: reasons})
		}
	} else {
		check.End(observability.SpanSkipped, observability.SpanMetadata{Operation: "no_proposed_actions"})
	}
	for index := range result.Rejected {
		result.Rejected[index].ID = actionID(j.run.ID, j.run.AttemptCount, round, index+1)
	}
	if len(result.Rejected) > 0 {
		if err := o.store.SaveRejectedActions(j.ctx, j.run.ID, j.run.AttemptCount, o.now().UTC(), result.Rejected); err != nil {
			return result, fmt.Errorf("persist rejected proposals: %w", err)
		}
	}
	for index := range result.Accepted {
		result.Accepted[index].ID = actionID(j.run.ID, j.run.AttemptCount, round, len(result.Rejected)+index+1)
	}
	operation.output = struct {
		Issues   []ValidationIssue         `json:"issues"`
		Accepted []domain.EvaluationAction `json:"accepted"`
		Rejected []domain.EvaluationAction `json:"rejected"`
	}{result.Issues, result.Accepted, result.Rejected}
	return result, j.record(operation)
}
