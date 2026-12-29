package evaluation

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
	"vending/internal/service"
)

func (o orchestrator) prepare(ctx context.Context, j *attemptJournal, outcome runOutcome) (EvaluationContext, json.RawMessage, string, error) {
	started := time.Now()
	now := o.now().UTC()
	prepCtx, preparation := observability.StartSpan(ctx, "context_preparation")
	readCtx, snapshotRead := observability.StartSpan(prepCtx, "commercial_snapshot_read")
	raw, err := o.store.ReadCommercial(readCtx, now.Add(-time.Duration(o.policy.WindowHours)*time.Hour), now)
	snapshotRead.EndError(err, observability.SpanMetadata{})
	var shared EvaluationContext
	if err == nil {
		_, compute := observability.StartSpan(prepCtx, "shared_computations")
		shared, err = buildCommercialContext(raw, now, o.policy)
		compute.EndError(err, observability.SpanMetadata{})
	}
	var previous *GateSnapshot
	if err == nil && len(raw.Baseline.SnapshotJSON) > 0 {
		previous = new(GateSnapshot)
		err = json.Unmarshal(raw.Baseline.SnapshotJSON, previous)
	}
	preparation.EndError(err, observability.SpanMetadata{})
	input := stage{kind: "input_preparation", started: started}
	if err != nil {
		input.failure = failure("input_preparation", "input_preparation_failed", "Could not prepare the commercial snapshot.", err)
		return shared, nil, "", j.record(input)
	}
	prepDuration := time.Since(started).Milliseconds()
	started = time.Now()
	snapshot := shared.Snapshot()
	var baseline json.RawMessage
	version := commercialVersion(o.policy, outcome.ProviderVersion)
	_, gate := observability.StartSpan(ctx, "should_evaluate")
	shared.Gate = ShouldEvaluate(snapshot, previous, o.policy.Gate)
	configurationChanged := previous != nil && (raw.Baseline.PolicyVersion != version || raw.Baseline.ProviderMode != outcome.ProviderMode)
	if configurationChanged {
		shared.Gate.Required = true
		if len(shared.Gate.Reasons) == 1 && shared.Gate.Reasons[0] == "below_thresholds" {
			shared.Gate.Reasons = shared.Gate.Reasons[:0]
		}
		shared.Gate.Reasons = append(shared.Gate.Reasons, "policy_or_provider_changed")
	}
	if shared.Gate.Required {
		// A deterministic no-action decision has settled this material change, just as a
		// completed model evaluation would. Smaller changes still accumulate against it.
		baseline = evidenceJSON(snapshot)
		eligible := eligibleSpecialists(shared, o.policy, previous == nil || configurationChanged)
		shared.Gate.Eligibility = &eligible
		if eligible == (AgentEligibility{}) {
			shared.Gate.Required = false
			shared.Gate.Reasons = append(shared.Gate.Reasons, "no_actionable_opportunity")
		}
	}
	gateDecision, gateStatus := "triggered", observability.SpanCompleted
	if !shared.Gate.Required {
		gateDecision, gateStatus = "skipped", observability.SpanSkipped
	}
	gate.End(gateStatus, observability.SpanMetadata{GateDecision: gateDecision, GateReasons: shared.Gate.Reasons})
	gateDuration := time.Since(started).Milliseconds()
	input.output, input.durationMS = shared, &prepDuration
	if err := j.record(input); err != nil {
		return shared, nil, "", err
	}
	err = j.record(stage{kind: "commercial_gate", started: started, durationMS: &gateDuration, output: shared.Gate})
	return shared, baseline, version, err
}

func (o orchestrator) cache(ctx context.Context, j *attemptJournal, shared EvaluationContext, eligibility *AgentEligibility) (input AgentInput, err error) {
	ctx, cache := observability.StartSpan(ctx, "cache_preparation")
	defer func() { cache.EndError(err, observability.SpanMetadata{}) }()
	operation := stage{kind: "cache", started: time.Now()}
	input = AgentInput{Eligibility: eligibility, CurrentPricing: make(map[string]CurrentPrice, len(shared.Slots))}
	var quoteBasket []service.QuoteRequestItem
	compactSlots := make([]SKUContext, 0, len(shared.Slots))
	lessons := promptLessons(shared.Feedback)
	includeProcurement := eligibility == nil || eligibility.Procurement
	for _, s := range shared.Slots {
		input.SKUIDs = append(input.SKUIDs, s.SKUID)
		input.CurrentPricing[s.SKUID] = CurrentPrice{
			SellingPriceMinor: s.SellingPriceMinor, DiscountBPS: s.DiscountBPS, PriceCeilingMinor: s.PriceCeilingMinor,
		}
		s.HistoricalSales = notableSales(s.HistoricalSales)
		if s.DiscountBPS == 0 {
			s.PromotionEndsAt = nil
		}
		compactSlots = append(compactSlots, s)
		if includeProcurement && s.Enabled && s.Health == domain.HealthHealthy && s.PendingQty < s.Capacity-s.Qty {
			quoteBasket = append(quoteBasket, service.QuoteRequestItem{SKUID: s.SKUID, Qty: 1, ReferenceUnitCostMinor: s.ReferenceCostMinor})
		}
	}
	input.Context = modelContext(shared, compactSlots, lessons, o.policy)
	if includeProcurement {
		quote, err := o.indicativeQuote(ctx, j, quoteBasket, shared.ObservedAt)
		if err != nil {
			return input, err
		}
		input.ProcurementEvidence = evidenceJSON(struct {
			Quote    json.RawMessage            `json:"supplier_quote"`
			Awaiting [][]domain.ProcurementItem `json:"awaiting_approval_baskets,omitempty"`
		}{quote, shared.ApprovalBaskets})
	}
	operation.output = map[string]any{"snapshot_reads": 1, "metric_computations": 1, "inventory_supplied": true, "procurement_evidence_supplied": includeProcurement}
	return input, j.record(operation)
}

func (o orchestrator) indicativeQuote(ctx context.Context, j *attemptJournal, basket []service.QuoteRequestItem, now time.Time) (json.RawMessage, error) {
	stage := stage{kind: "supplier_quote", started: time.Now(), input: basket}
	result := map[string]any{"indicative": true, "available": len(basket) > 0}
	if len(basket) > 0 {
		ctx, quoteCall := observability.StartSpan(ctx, "supplier_quote")
		quote, err := o.supplier.Quote(ctx, basket, now)
		if err == nil {
			err = service.ValidateSupplierQuote(&quote, basket, now)
		}
		quoteCall.EndError(err, observability.SpanMetadata{Operation: "indicative"})
		if err != nil {
			stage.failure = failure("supplier_quote", "indicative_quote_failed", "Could not read the indicative supplier quote.", err)
			return nil, j.record(stage)
		}
		result["quote"] = quote
	}
	stage.output = result
	return evidenceJSON(result), j.record(stage)
}

func modelContext(shared EvaluationContext, slots []SKUContext, lessons []Lesson, policy CommercialPolicy) json.RawMessage {
	return evidenceJSON(struct {
		ObservedAt  time.Time                `json:"observed_at"`
		WindowHours int64                    `json:"window_hours"`
		SKUs        []SKUContext             `json:"skus"`
		Profit      ProfitMetrics            `json:"machine_profit"`
		Memory      []Lesson                 `json:"historical_feedback,omitempty"`
		Pricing     PricingPolicy            `json:"pricing_limits"`
		Procurement domain.ProcurementPolicy `json:"procurement_limits"`
	}{shared.ObservedAt, shared.WindowHours, slots, shared.Profit, lessons, policy.Pricing, policy.Procurement})
}

func notableSales(sales []SaleObservation) []SaleObservation {
	ranked := slices.Clone(sales)
	slices.SortStableFunc(ranked, func(left, right SaleObservation) int {
		switch {
		case left.Units > right.Units:
			return -1
		case left.Units < right.Units:
			return 1
		default:
			return 0
		}
	})
	return ranked[:min(len(ranked), 2)]
}

func promptLessons(lessons []FeedbackLesson) []Lesson {
	result := make([]Lesson, 0, 6)
	seen := make(map[string]bool, 6)
	for _, lesson := range lessons {
		if seen[lesson.SKUID] {
			continue
		}
		seen[lesson.SKUID] = true
		text := []rune(lesson.Text)
		result = append(result, Lesson{SKUID: lesson.SKUID, Text: string(text[:min(len(text), 360)])})
	}
	return result
}
