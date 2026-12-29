package evaluation

import (
	"context"
	"encoding/json"
	"fmt"

	"vending/internal/domain"
	"vending/internal/observability"
)

// FixtureAgents provides deterministic decisions for tests without a model call.
type FixtureAgents struct {
	Demonstrate bool
}

func (FixtureAgents) Mode() string { return "fixture" }

func (f FixtureAgents) Version() string {
	if f.Demonstrate {
		return "fixture-commercial-demo-v1"
	}
	return "fixture-commercial-empty-v1"
}

func (f FixtureAgents) Evaluate(ctx context.Context, input AgentInput, emit func(AgentEvidence) error) (result Recommendations, err error) {
	_, execution := observability.StartAgentSpan(ctx, "fixture", "agent_execution")
	defer func() { execution.EndError(err, observability.SpanMetadata{Operation: "fixture_evaluation"}) }()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if f.Demonstrate {
		var snapshot EvaluationContext
		if err := json.Unmarshal(input.Context, &snapshot); err != nil {
			return result, fmt.Errorf("decode fixture snapshot: %w", err)
		}
		result = exampleRecommendations(snapshot)
	}
	return result, emit(AgentEvidence{StepType: "agent_execution", Agent: "fixture", Output: result})
}

func exampleRecommendations(snapshot EvaluationContext) Recommendations {
	var result Recommendations
	for _, slot := range snapshot.Slots {
		if slot.SKUID != "sku-water" || slot.SellingPriceMinor != 3_000 || !slot.Enabled ||
			slot.Health != domain.HealthHealthy || slot.SellableQty == 0 ||
			slot.PriceCeilingMinor == nil || *slot.PriceCeilingMinor < 3_030 {
			continue
		}
		result.Pricing = []PriceRecommendation{{
			SKUID: slot.SKUID, ChangePrice: true, SellingPriceMinor: 3_030,
			Rationale: "Fixture price change", EstimatedProfitImpactMinor: 30,
		}}
		if slot.PendingQty == 0 && slot.Qty < slot.Capacity {
			result.Order = []OrderRecommendation{{SKUID: slot.SKUID, Qty: 1, Rationale: "Fixture one-unit replenishment"}}
		}
		break
	}
	return result
}

func (FixtureAgents) Correct(ctx context.Context, _ AgentInput, _ Recommendations, issues []ValidationIssue, emit func(AgentEvidence) error) (result Recommendations, err error) {
	_, execution := observability.StartAgentSpan(ctx, "fixture", "agent_execution")
	defer func() { execution.EndError(err, observability.SpanMetadata{Operation: "fixture_correction"}) }()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	return result, emit(AgentEvidence{StepType: "agent_execution", Agent: "fixture",
		Input: issues, Output: result})
}

func (FixtureAgents) Feedback(ctx context.Context, input json.RawMessage, emit func(AgentEvidence) error) (lessons []Lesson, err error) {
	_, execution := observability.StartAgentSpan(ctx, AgentFeedback, "agent_execution")
	defer func() { execution.EndError(err, observability.SpanMetadata{Operation: "fixture_feedback"}) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var history historicalEvidence
	if err := json.Unmarshal(input, &history); err != nil {
		return nil, fmt.Errorf("decode fixture feedback inputs: %w", err)
	}
	lessons = make([]Lesson, 0, len(history.SKUs)+1)
	lessons = append(lessons, Lesson{
		Text: fmt.Sprintf("Observed %d evaluation runs and %d action records in this window.", len(history.Sources), len(history.Actions)),
	})
	for _, sku := range history.SKUs {
		lessons = append(lessons, Lesson{
			SKUID: sku.SKUID,
			Text:  fmt.Sprintf("Observed %d units of demand and %d dispensed units in this window.", sku.DemandUnits, sku.OutflowUnits),
		})
	}
	return lessons, emit(AgentEvidence{
		StepType: "agent_execution", Agent: AgentFeedback, Output: map[string][]Lesson{"lessons": lessons},
	})
}
