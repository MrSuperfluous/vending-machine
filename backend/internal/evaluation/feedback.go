package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"vending/internal/domain"
	"vending/internal/observability"
)

type FeedbackSource struct {
	ID          string          `json:"run_id"`
	TriggerType string          `json:"trigger_type"`
	Status      string          `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	ErrorJSON   json.RawMessage `json:"error,omitempty"`
}

type FeedbackAttributedSale struct {
	RunID        string `json:"run_id"`
	SKUID        string `json:"sku_id"`
	Units        int64  `json:"units"`
	RevenueMinor int64  `json:"revenue_minor"`
	CostMinor    int64  `json:"merchandise_cogs_minor"`
}

type FeedbackSnapshot struct {
	Metrics         CommercialSnapshot
	Sources         []FeedbackSource
	Actions         []domain.EvaluationAction
	AttributedSales []FeedbackAttributedSale
}

type historicalEvidence struct {
	WindowFrom      time.Time                 `json:"window_from"`
	WindowUntil     time.Time                 `json:"window_until"`
	SKUs            []SKUContext              `json:"sku_observations"`
	MachineProfit   ProfitMetrics             `json:"machine_profit_to_date"`
	Sources         []FeedbackSource          `json:"evaluation_sources"`
	Actions         []domain.EvaluationAction `json:"action_observations"`
	AttributedSales []FeedbackAttributedSale  `json:"attributed_sales_observations"`
	Interpretation  string                    `json:"interpretation"`
}

func (o orchestrator) feedback(ctx context.Context, j *attemptJournal, outcome runOutcome) (runOutcome, Completion, error) {
	now := o.now().UTC()
	operation := stage{kind: "feedback_input", started: time.Now()}
	policy := o.policy
	policy.WindowHours = 24 * policy.FeedbackWindowDays
	from := now.Add(-time.Duration(policy.WindowHours) * time.Hour)
	prepCtx, preparation := observability.StartSpan(ctx, "context_preparation")
	readCtx, retrieval := observability.StartSpan(prepCtx, "historical_snapshot_read")
	raw, err := o.store.ReadFeedback(readCtx, from, now)
	retrieval.EndError(err, observability.SpanMetadata{})
	var metrics EvaluationContext
	if err == nil {
		_, compute := observability.StartSpan(prepCtx, "shared_computations")
		metrics, err = buildCommercialContext(raw.Metrics, now, policy)
		compute.EndError(err, observability.SpanMetadata{})
	}
	preparation.EndError(err, observability.SpanMetadata{Operation: "feedback"})
	if err != nil {
		operation.failure = failure("feedback_input", "feedback_input_failed", "Could not prepare historical observations.", err)
		return outcome, Completion{}, j.record(operation)
	}
	history := historicalEvidence{
		WindowFrom: from, WindowUntil: now, SKUs: metrics.Slots, MachineProfit: metrics.Profit,
		Sources: raw.Sources, Actions: raw.Actions, AttributedSales: raw.AttributedSales,
		Interpretation: "Observed associations and purchase-attributed gross are descriptive. Estimated impact is unverified; no causal lift was measured.",
	}
	operation.output = history
	if err := j.record(operation); err != nil {
		return outcome, Completion{}, err
	}
	return o.generateLessons(ctx, j, outcome, history)
}

func (o orchestrator) generateLessons(ctx context.Context, j *attemptJournal, outcome runOutcome, history historicalEvidence) (runOutcome, Completion, error) {
	ctx, feedback := observability.StartSpan(ctx, "feedback_evaluation")
	operation := stage{kind: "feedback", started: time.Now()}
	if len(history.Sources) == 0 && len(history.Actions) == 0 && len(history.AttributedSales) == 0 {
		operation.output = map[string]string{"status": "insufficient_evaluation_history"}
		feedback.End(observability.SpanSkipped, observability.SpanMetadata{})
		return outcome, Completion{}, j.record(operation)
	}
	generated, err := o.agents.Feedback(ctx, modelFeedbackHistory(history), j.agentEvidence)
	var lessons []FeedbackLesson
	if err == nil {
		_, validation := observability.StartSpan(ctx, "backend_validation")
		lessons, err = corroborateLessons(generated, history)
		metadata := observability.SpanMetadata{Operation: "feedback"}
		if err != nil {
			metadata.ValidationFailures = map[string]int64{"invalid_feedback_lessons": 1}
		}
		validation.EndError(err, metadata)
	}
	feedback.EndError(err, observability.SpanMetadata{})
	if err != nil {
		operation.failure = failure("feedback", "feedback_failed", agentFailureMessage(AgentFeedback, "feedback", err, "The model did not produce valid feedback lessons."), err)
	} else {
		operation.output = lessons
		outcome.FeedbackCount = len(lessons)
	}
	return outcome, Completion{Lessons: lessons}, j.record(operation)
}

func modelFeedbackHistory(history historicalEvidence) json.RawMessage {
	view := history
	view.SKUs = append([]SKUContext(nil), history.SKUs...)
	for index := range view.SKUs {
		view.SKUs[index].HistoricalSales = notableSales(view.SKUs[index].HistoricalSales)
	}
	view.Sources = history.Sources[:min(12, len(history.Sources))]
	view.Actions = history.Actions[:min(8, len(history.Actions))]
	view.AttributedSales = history.AttributedSales[:min(12, len(history.AttributedSales))]
	actionCounts := make(map[string]int)
	runCounts := make(map[string]int)
	breaches := make(map[string]int)
	for _, run := range history.Sources {
		runCounts[run.Status]++
	}
	for _, action := range history.Actions {
		actionCounts[action.Kind+":"+action.Status]++
		var validation struct {
			Issues         []domain.ValidationIssue `json:"issues"`
			ApprovalIssues []domain.ValidationIssue `json:"approval_issues"`
		}
		if json.Unmarshal(action.Validation, &validation) == nil {
			for _, issue := range append(validation.Issues, validation.ApprovalIssues...) {
				breaches[issue.Code]++
			}
		}
	}
	observed := make(map[string]int64)
	for _, sale := range history.AttributedSales {
		observed[sale.SKUID] += sale.RevenueMinor - sale.CostMinor
	}
	return evidenceJSON(struct {
		historicalEvidence
		ActionCounts       map[string]int   `json:"action_counts"`
		RunCounts          map[string]int   `json:"run_counts"`
		ValidationBreaches map[string]int   `json:"validation_breaches"`
		ObservedGross      map[string]int64 `json:"attributed_gross_minor_by_sku"`
	}{view, actionCounts, runCounts, breaches, observed})
}

func corroborateLessons(generated []Lesson, history historicalEvidence) ([]FeedbackLesson, error) {
	bySKU := make(map[string]SKUContext, len(history.SKUs))
	for _, sku := range history.SKUs {
		bySKU[sku.SKUID] = sku
	}
	seen := make(map[string]bool, len(generated))
	lessons := make([]FeedbackLesson, 0, len(generated))
	for _, lesson := range generated {
		body := strings.TrimSpace(lesson.Text)
		sku, known := bySKU[lesson.SKUID]
		if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > 600 ||
			seen[lesson.SKUID] || (!known && lesson.SKUID != "") {
			return nil, fmt.Errorf("feedback contains an invalid, unknown or duplicate lesson")
		}
		seen[lesson.SKUID] = true
		metrics, sources := lessonEvidence(history, sku)
		lessons = append(lessons, FeedbackLesson{SKUID: lesson.SKUID, Text: body, Metrics: metrics, SourceIDs: sources})
	}
	if len(lessons) != len(bySKU)+1 {
		return nil, fmt.Errorf("feedback requires a machine lesson and one lesson for each SKU")
	}
	return lessons, nil
}

func lessonEvidence(history historicalEvidence, sku SKUContext) (json.RawMessage, []string) {
	metrics := struct {
		WindowFrom           time.Time `json:"window_from"`
		WindowUntil          time.Time `json:"window_until"`
		DemandUnits          int64     `json:"demand_units"`
		OutflowUnits         int64     `json:"outflow_units"`
		OutflowMilliPerDay   int64     `json:"outflow_milli_per_day"`
		ObservedGrossMinor   int64     `json:"observed_gross_minor"`
		EffectiveMarginBPS   *int64    `json:"effective_margin_bps,omitempty"`
		ExecutedActions      int       `json:"executed_actions"`
		RejectedActions      int       `json:"rejected_actions"`
		AttributedGrossMinor int64     `json:"attributed_gross_minor"`
		CausalImpactMeasured bool      `json:"causal_impact_measured"`
	}{WindowFrom: history.WindowFrom, WindowUntil: history.WindowUntil}
	for _, s := range history.SKUs {
		if sku.SKUID != "" && s.SKUID != sku.SKUID {
			continue
		}
		metrics.DemandUnits += s.DemandUnits
		metrics.OutflowUnits += s.OutflowUnits
		metrics.OutflowMilliPerDay += s.OutflowMilliPerDay
		metrics.ObservedGrossMinor += s.RealizedGrossMinor
	}
	if sku.SKUID != "" {
		metrics.EffectiveMarginBPS = &sku.EffectiveMarginBPS
	}
	sources := make(map[string]bool)
	for _, source := range history.Sources {
		sources[source.ID] = true
	}
	for _, action := range history.Actions {
		if sku.SKUID != "" && sku.SKUID != action.SKUID {
			continue
		}
		sources[action.RunID] = true
		switch action.Status {
		case domain.ActionCompleted, domain.ActionApproved:
			metrics.ExecutedActions++
		case domain.ActionRejected:
			metrics.RejectedActions++
		}
	}
	for _, sale := range history.AttributedSales {
		if sku.SKUID == "" || sku.SKUID == sale.SKUID {
			sources[sale.RunID] = true
			metrics.AttributedGrossMinor += sale.RevenueMinor - sale.CostMinor
		}
	}
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return evidenceJSON(metrics), ids
}
