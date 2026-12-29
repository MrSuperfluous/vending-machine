package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
	"vending/internal/service"
)

const triggerFeedback = "feedback"

type runOutcome struct {
	ProviderMode               string `json:"provider_mode"`
	ProviderVersion            string `json:"provider_version"`
	GateRequired               *bool  `json:"gate_required,omitempty"`
	ActionCount                int    `json:"action_count"`
	RejectedCount              int    `json:"rejected_count"`
	EstimatedProfitImpactMinor *int64 `json:"estimated_profit_impact_minor,omitempty"`
	FeedbackCount              int    `json:"feedback_count,omitempty"`
}

type orchestrator struct {
	store    Store
	agents   AgentRunner
	supplier service.Supplier
	policy   CommercialPolicy
	now      func() time.Time
}

func (o orchestrator) evaluate(ctx context.Context, j *attemptJournal) (runOutcome, Completion, error) {
	outcome := runOutcome{ProviderMode: o.agents.Mode(), ProviderVersion: o.agents.Version()}
	if j.run.TriggerType == triggerFeedback {
		return o.feedback(ctx, j, outcome)
	}
	shared, baseline, version, err := o.prepare(ctx, j, outcome)
	if err != nil {
		return outcome, Completion{}, err
	}
	outcome.GateRequired = &shared.Gate.Required
	var completion Completion
	if baseline != nil {
		completion.States = []domain.EvaluationState{{
			EvaluationType: commercialState, ScopeID: machineScope, PolicyVersion: version,
			ProviderMode: outcome.ProviderMode, InputFingerprint: fingerprint(baseline),
			SnapshotJSON: baseline, LastRunID: j.run.ID, EvaluatedAt: shared.ObservedAt,
		}}
	}
	if !shared.Gate.Required {
		return outcome, completion, nil
	}
	input, err := o.cache(ctx, j, shared, shared.Gate.Eligibility)
	if err != nil {
		return outcome, Completion{}, err
	}
	agentCtx, evaluation := observability.StartSpan(ctx, "agent_evaluation")
	recommendations, err := o.agents.Evaluate(agentCtx, input, j.agentEvidence)
	evaluation.EndError(err, observability.SpanMetadata{})
	if err != nil {
		return outcome, Completion{}, failure("agent_execution", "agents_failed", commercialFailureMessage(err), err)
	}
	validation, rejected, err := o.validate(ctx, j, input, recommendations)
	if err != nil {
		return outcome, Completion{}, err
	}
	outcome.ActionCount, outcome.RejectedCount = len(validation.Accepted), rejected
	outcome.EstimatedProfitImpactMinor = estimateActions(validation.Accepted)
	completion.Actions, completion.Pricing = validation.Accepted, validation.Pricing
	return outcome, completion, nil
}

func estimateActions(actions []domain.EvaluationAction) *int64 {
	var total *int64
	for _, action := range actions {
		if action.EstimatedProfitMinor != nil {
			if total == nil {
				total = new(int64)
			}
			*total += *action.EstimatedProfitMinor
		}
	}
	return total
}

func commercialVersion(policy CommercialPolicy, providerVersion string) string {
	return fingerprint(evidenceJSON(struct {
		Version  string
		Provider string
		Policy   CommercialPolicy
	}{"commercial-v3", providerVersion, policy}))
}

func fingerprint(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
