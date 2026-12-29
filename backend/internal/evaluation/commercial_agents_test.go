package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/observability"
)

type fakeLanguage func(context.Context, LanguageRequest) (LanguageResponse, error)

func (f fakeLanguage) Mode() string    { return "fixture" }
func (f fakeLanguage) Version() string { return "v1" }

func (f fakeLanguage) Complete(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
	return f(ctx, request)
}

func specialistFixture() AgentInput {
	input := AgentInput{
		SKUIDs: []string{"a", "b", "c", "d", "e"}, Context: json.RawMessage(`{"machine":"example"}`),
		CurrentPricing: make(map[string]CurrentPrice),
	}
	for _, sku := range input.SKUIDs {
		input.CurrentPricing[sku] = CurrentPrice{SellingPriceMinor: 1000}
	}
	return input
}

type testAgentPrompt struct {
	Phase   string                `json:"phase"`
	Peer    json.RawMessage       `json:"other_specialist_recommendation"`
	Pricing []PriceRecommendation `json:"combined_pricing_strategy"`
	Issues  []ValidationIssue     `json:"correct_these_validation_issues"`
}

func TestSpecialistsRunInParallelAndReconcileBeforeProcurement(t *testing.T) {
	input := specialistFixture()
	started := make(chan string, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	trace := observability.NewTrace("parallel-run", 1)
	ctx = trace.Context(ctx)
	provider := fakeLanguage(func(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
		prompt := testPrompt(request)
		if prompt.Phase == "initial" {
			started <- request.Schema.Name
			select {
			case <-release:
			case <-ctx.Done():
				return LanguageResponse{}, ctx.Err()
			}
		}
		if prompt.Phase == "review_peer" && len(prompt.Peer) == 0 {
			return LanguageResponse{}, errors.New("review did not receive peer handoff")
		}
		if prompt.Phase == "review_combined_pricing" &&
			(len(prompt.Pricing) != 1 || prompt.Pricing[0].EffectivePriceMinor != 900) {
			return LanguageResponse{}, errors.New("procurement did not receive reconciled price")
		}
		reply, err := agentFixtureResponse(request.Schema.Name, input.SKUIDs, 2500)
		reply.TokenUsageOK, reply.InputTokens, reply.OutputTokens = true, 21, 8
		return reply, err
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		rec   Recommendations
		steps []AgentEvidence
		err   error
	}
	done := make(chan result, 1)
	go func() {
		var result result
		result.rec, result.err = agents.Evaluate(ctx, input, func(step AgentEvidence) error {
			result.steps = append(result.steps, step)
			return nil
		})
		done <- result
	}()
	seen := make(map[string]bool)
	for range 2 {
		select {
		case role := <-started:
			seen[role] = true
		case <-ctx.Done():
			t.Fatal("both pricing specialists must start before permitting a completion")
		}
	}
	close(release)
	run := <-done
	if run.err != nil || !seen["commercial_margin"] || !seen["commercial_promotion"] {
		t.Fatalf("parallel results: roles=%v error=%v", seen, run.err)
	}
	price := run.rec.Pricing[0]
	if !price.ChangePrice || !price.ChangePromotion || price.SellingPriceMinor != 1200 || price.DiscountBPS != 2500 ||
		price.EffectivePriceMinor != 900 || len(run.rec.Order) != 1 {
		t.Fatalf("combined plan: %+v", run.rec)
	}
	var handoffs, reconciliations int
	for _, step := range run.steps {
		switch step.StepType {
		case "agent_handoff":
			handoffs++
		case "reconciliation":
			reconciliations++
		}
	}
	if handoffs != 3 || reconciliations != 1 {
		t.Fatalf("recorded %d handoffs and %d reconciliations", handoffs, reconciliations)
	}
	assertParallelAgentSpans(t, trace.Spans())
}

func assertParallelAgentSpans(t *testing.T, spans []observability.Span) {
	t.Helper()
	agents := make(map[string]observability.Span)
	for _, span := range spans {
		if span.StepName == "agent_execution" {
			agents[span.SpanID] = span
		}
	}
	var latestStart, earliestEnd time.Time
	initial := 0
	for _, span := range agents {
		if span.Metadata.Operation != "initial" {
			continue
		}
		initial++
		if span.StartTime.After(latestStart) {
			latestStart = span.StartTime
		}
		if earliestEnd.IsZero() || span.EndTime.Before(earliestEnd) {
			earliestEnd = span.EndTime
		}
	}
	if initial != 2 || !latestStart.Before(earliestEnd) {
		t.Fatalf("%d initial specialists, overlap %s", initial, earliestEnd.Sub(latestStart))
	}
	var calls int
	for _, span := range spans {
		if span.StepName != "llm_call" {
			continue
		}
		calls++
		parent, ok := agents[span.ParentSpanID]
		if !ok || parent.AgentName != span.AgentName || span.StartTime.Before(parent.StartTime) || span.EndTime.After(parent.EndTime) ||
			span.Metadata.InputTokens != 21 || span.Metadata.OutputTokens != 8 {
			t.Fatalf("LLM call telemetry = %+v, parent = %+v", span, parent)
		}
	}
	if calls != 5 {
		t.Fatalf("recorded %d LLM calls, want 5", calls)
	}
}

func TestNoChangePricingSkipsPeerReviewsAndCallsProcurementOnce(t *testing.T) {
	input := specialistFixture()
	calls := make(chan string, 6)
	provider := fakeLanguage(func(_ context.Context, request LanguageRequest) (LanguageResponse, error) {
		prompt := testPrompt(request)
		calls <- request.Schema.Name + "/" + prompt.Phase
		if prompt.Phase == "review_peer" {
			return LanguageResponse{}, errors.New("unchanged pricing does not require a peer review")
		}
		switch request.Schema.Name {
		case "commercial_margin":
			var result specialistResponse[marginAdvice]
			for _, sku := range input.SKUIDs {
				result.SKUs = append(result.SKUs, marginAdvice{SKUID: sku})
			}
			return LanguageResponse{Text: string(evidenceJSON(result))}, nil
		case "commercial_promotion":
			var result specialistResponse[promoAdvice]
			for _, sku := range input.SKUIDs {
				result.SKUs = append(result.SKUs, promoAdvice{SKUID: sku})
			}
			return LanguageResponse{Text: string(evidenceJSON(result))}, nil
		case "commercial_procurement":
			if prompt.Phase != "review_combined_pricing" || len(prompt.Pricing) != 0 {
				return LanguageResponse{}, errors.New("procurement should receive the unchanged snapshot once")
			}
		}
		return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 0)
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := agents.Evaluate(t.Context(), input, func(AgentEvidence) error { return nil })
	if err != nil || len(calls) != 3 || len(rec.Order) != 1 || len(rec.Pricing) != 5 {
		t.Fatalf("expected three model requests and unchanged prices, got %d, %+v, %v", len(calls), rec, err)
	}
	for _, price := range rec.Pricing {
		if price.ChangePrice || price.ChangePromotion || price.EffectivePriceMinor != 1000 {
			t.Fatalf("pricing changed despite no proposals: %+v", price)
		}
	}
}

func TestOnlyEligibleSpecialistRuns(t *testing.T) {
	input := specialistFixture()
	input.Eligibility = &AgentEligibility{Promotion: true}
	calls := 0
	provider := fakeLanguage(func(_ context.Context, request LanguageRequest) (LanguageResponse, error) {
		if request.Schema.Name != "commercial_promotion" || testPrompt(request).Phase != "initial" {
			return LanguageResponse{}, errors.New("only an initial promotion request is expected")
		}
		calls++
		return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 1000)
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := agents.Evaluate(t.Context(), input, func(AgentEvidence) error { return nil })
	if err != nil || calls != 1 || len(rec.Pricing) != 5 || len(rec.Order) != 0 {
		t.Fatalf("eligible promotion got %d calls, recommendations %+v, error %v", calls, rec, err)
	}
	if price := rec.Pricing[0]; price.SKUID != "a" || price.ChangePrice || !price.ChangePromotion || price.EffectivePriceMinor != 900 {
		t.Fatalf("promotion was not combined with the current SKU price: %+v", price)
	}
}

func TestPromotionCorrectionPreservesMarginAndRerunsProcurement(t *testing.T) {
	input := specialistFixture()
	called := make(chan string, 3)
	provider := fakeLanguage(func(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
		prompt := testPrompt(request)
		called <- request.Schema.Name
		switch request.Schema.Name {
		case "commercial_promotion":
			if prompt.Phase != "correct_validation" || len(prompt.Issues) != 1 || prompt.Issues[0].Code != "min_margin" {
				return LanguageResponse{}, errors.New("promotion validation issue was lost")
			}
		case "commercial_procurement":
			if len(prompt.Pricing) != 1 || prompt.Pricing[0].EffectivePriceMinor != 1080 {
				return LanguageResponse{}, errors.New("procurement did not see corrected pricing")
			}
		default:
			return LanguageResponse{}, errors.New("unaffected specialist was invoked")
		}
		return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 1000)
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	current := Recommendations{MarginSummary: "Retain previous margin recommendation"}
	for index, sku := range input.SKUIDs {
		price := PriceRecommendation{SKUID: sku, SellingPriceMinor: 1000}
		if index == 0 {
			price.ChangePrice, price.ChangePromotion = true, true
			price.SellingPriceMinor, price.DiscountBPS, price.EffectivePriceMinor = 1200, 2500, 900
		}
		current.Pricing = append(current.Pricing, price)
	}
	rec, err := agents.Correct(context.Background(), input, current,
		[]ValidationIssue{{Agent: AgentPromotion, SKUID: "a", Code: "min_margin", Message: "Increase effective unit margin"}},
		func(AgentEvidence) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(called) != 2 || rec.MarginSummary != current.MarginSummary || rec.Pricing[0].SellingPriceMinor != 1200 ||
		rec.Pricing[0].EffectivePriceMinor != 1080 {
		t.Fatalf("corrected plan = %+v, %d calls", rec, len(called))
	}
}

func TestParallelEvidencePersistsWhileAnotherSpecialistIsRunning(t *testing.T) {
	input := specialistFixture()
	blocked := make(chan struct{})
	release := make(chan struct{})
	evidenceSaved := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	provider := fakeLanguage(func(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
		if request.Schema.Name == "commercial_promotion" {
			close(blocked)
			select {
			case <-release:
			case <-ctx.Done():
				return LanguageResponse{}, ctx.Err()
			}
		}
		return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 1000)
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := agents.runRoles(ctx, []roleRequest{
			{Role: AgentMargin, Phase: "initial", Input: input},
			{Role: AgentPromotion, Phase: "initial", Input: input},
		}, func(ev AgentEvidence) error {
			if ev.StepType == "agent_execution" && ev.Agent == AgentMargin {
				close(evidenceSaved)
			}
			return nil
		})
		done <- err
	}()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("promotion specialist never started")
	}
	select {
	case <-evidenceSaved:
	case <-ctx.Done():
		t.Fatal("margin evidence was held while the promotion specialist was blocked")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFailedSpecialistDoesNotCancelAnotherSpecialist(t *testing.T) {
	input := specialistFixture()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	marginFailed := make(chan struct{})
	promotionCalls := 0
	provider := fakeLanguage(func(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
		if request.Schema.Name == "commercial_margin" {
			return LanguageResponse{}, &providerHTTPError{status: 401}
		}
		select {
		case <-marginFailed:
			if err := ctx.Err(); err != nil {
				return LanguageResponse{}, err
			}
			promotionCalls++
			if promotionCalls == 1 {
				return LanguageResponse{}, &providerHTTPError{status: 429}
			}
			return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 1000)
		case <-ctx.Done():
			return LanguageResponse{}, ctx.Err()
		}
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	replies, err := agents.runRoles(ctx, []roleRequest{
		{Role: AgentMargin, Phase: "initial", Input: input},
		{Role: AgentPromotion, Phase: "initial", Input: input},
	}, func(ev AgentEvidence) error {
		if ev.StepType == "agent_execution" && ev.Agent == AgentMargin {
			close(marginFailed)
		}
		return nil
	})
	var failure *agentFailure
	if !errors.As(err, &failure) || failure.role != AgentMargin || promotionCalls != 2 || len(replies[1].Promotion.SKUs) != len(input.SKUIDs) {
		t.Fatalf("expected failed margin and successful promotion, got %+v / %v", replies, err)
	}
}

func TestRequestRetryDelay(t *testing.T) {
	err := &providerHTTPError{status: 429}
	if first, second := requestRetryDelay(err, 1), requestRetryDelay(err, 2); first != time.Second || second != 2*time.Second {
		t.Fatalf("expected exponential backoff, got %v and %v", first, second)
	}
	err.retryAfter = 90 * time.Second
	if got := requestRetryDelay(err, 2); got != err.retryAfter {
		t.Fatalf("expected provider retry interval, got %v", got)
	}
}

func TestCommercialPromptsIncludeBackendInventoryWithoutTools(t *testing.T) {
	input := inventoryPromptFixture(t, &AgentEligibility{Margin: true, Procurement: true})
	var providerCalls int
	provider := fakeLanguage(func(_ context.Context, request LanguageRequest) (LanguageResponse, error) {
		providerCalls++
		if request.Schema == nil || len(request.Tools) != 0 {
			return LanguageResponse{}, errors.New("expected a structured request without tool discovery")
		}
		var prompt struct {
			Context     EvaluationContext `json:"evaluation_context"`
			Procurement *struct {
				Supplier struct {
					Available bool                 `json:"available"`
					Quote     domain.SupplierQuote `json:"quote"`
				} `json:"supplier_quote"`
				Awaiting [][]domain.ProcurementItem `json:"awaiting_approval_baskets"`
			} `json:"procurement_evidence"`
		}
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &prompt); err != nil {
			return LanguageResponse{}, err
		}
		if len(prompt.Context.Slots) != len(input.SKUIDs) {
			return LanguageResponse{}, errors.New("prompt lost SKU inventory")
		}
		stock := prompt.Context.Slots[0]
		if stock.SKUID != "a" || stock.Qty != 8 || stock.ReservedQty != 2 || stock.SellableQty != 5 || stock.PendingQty != 3 ||
			stock.Capacity != 16 || !stock.Enabled || stock.Health != domain.HealthHealthy || len(stock.Batches) != 2 ||
			stock.Batches[0].ExpiryRisk != "expired" || stock.Batches[1].ReservedQty != 2 {
			return LanguageResponse{}, errors.New("prompt lost stock, reservations, pending supply or batch details")
		}
		if request.Schema.Name == "commercial_procurement" {
			evidence := prompt.Procurement
			if evidence == nil || !evidence.Supplier.Available || len(evidence.Supplier.Quote.Items) != 1 ||
				evidence.Supplier.Quote.Items[0].SKUID != "a" || len(evidence.Awaiting) != 1 {
				return LanguageResponse{}, errors.New("procurement did not receive indicative supplier and pending approval evidence")
			}
		} else if prompt.Procurement != nil {
			return LanguageResponse{}, errors.New("pricing received procurement-specific evidence")
		}
		return agentFixtureResponse(request.Schema.Name, input.SKUIDs, 0)
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = agents.Evaluate(t.Context(), input, func(AgentEvidence) error { return nil })
	if err != nil || providerCalls != 2 {
		t.Fatalf("expected one pricing and one procurement request, got %d calls (%v)", providerCalls, err)
	}
}

type promptJournalStore struct{ Store }

func (promptJournalStore) SaveStep(context.Context, string, int, time.Time, domain.EvaluationStep) error {
	return nil
}

func inventoryPromptFixture(t *testing.T, eligibility *AgentEligibility) AgentInput {
	t.Helper()
	observed := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	policy := DefaultPolicy()
	ctx := t.Context()
	journal := attemptJournal{ctx: ctx, store: promptJournalStore{}, logger: slog.New(slog.DiscardHandler), now: func() time.Time { return observed }}
	var snapshot CommercialSnapshot
	for _, sku := range specialistFixture().SKUIDs {
		slot := domain.Slot{
			ID: sku, SKUID: sku, Enabled: true, Health: domain.HealthHealthy, Capacity: 8, Qty: 8,
			SellingPriceMinor: 1000, CostPriceMinor: 600,
			Batches: []domain.Batch{{Qty: 8, MRPMinor: 1200, CostPriceMinor: 600, ExpiresAt: observed.Add(7 * 24 * time.Hour)}},
		}
		if sku == "a" {
			slot.Capacity, slot.ReservedQty = 16, 2
			slot.Batches[0].Qty, slot.Batches[0].ReservedQty = 7, 2
			slot.Batches = append([]domain.Batch{{Qty: 1, MRPMinor: 1200, CostPriceMinor: 600, ExpiresAt: observed.Add(-time.Hour)}}, slot.Batches...)
		}
		snapshot.Slots = append(snapshot.Slots, slot)
	}
	snapshot.PendingBySKU = map[string]int64{"a": 3}
	snapshot.ApprovalBaskets = [][]domain.ProcurementItem{{{SKUID: "a", Qty: 2}}}
	shared, err := buildCommercialContext(snapshot, observed, policy)
	if err != nil {
		t.Fatal(err)
	}
	orchestrator := orchestrator{policy: policy, supplier: adapters.MockSupplier{DeliveryFeeMinor: 1000}}
	input, err := orchestrator.cache(ctx, &journal, shared, eligibility)
	if err != nil {
		t.Fatal(err)
	}
	return input
}

func TestStructuredResponseRejectsMissingAndExtraFields(t *testing.T) {
	schema := schemaFor(AgentFeedback)
	for _, response := range []string{
		`{"lessons":[{"sku_id":""}]}`,
		`{"lessons":[{"sku_id":"","text":"observed","untrusted":true}]}`,
		`{"lessons":[{"sku_id":null,"text":"observed"}]}`,
	} {
		var feedback any
		if err := decodeStructured(LanguageResponse{Text: response}, schema, &feedback); err == nil {
			t.Fatalf("accepted invalid response %s", response)
		}
	}
}

func TestRateLimitRetriesSameRequestOnce(t *testing.T) {
	var calls int
	provider := fakeLanguage(func(_ context.Context, request LanguageRequest) (LanguageResponse, error) {
		calls++
		if len(request.Messages) != 1 || request.Messages[0].Content != "phase payload" {
			return LanguageResponse{}, errors.New("rate retry changed the request")
		}
		if calls == 1 {
			return LanguageResponse{}, &providerHTTPError{status: 429, retryAfter: time.Millisecond}
		}
		return LanguageResponse{Text: "finished"}, nil
	})
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	trace := observability.NewTrace("llm-retry", 1)
	reply, err := agents.complete(trace.Context(t.Context()), AgentMargin, "review", LanguageRequest{
		Messages: []LanguageMessage{{Role: "user", Content: "phase payload"}},
	}, func(ev AgentEvidence) error {
		stages = append(stages, ev.StepType)
		return nil
	})
	if err != nil || calls != 2 || reply.Text != "finished" ||
		!reflect.DeepEqual(stages, []string{"llm_call", "llm_retry_wait", "llm_call"}) {
		t.Fatalf("rate retry calls=%d evidence=%v error=%v", calls, stages, err)
	}
	var statuses []string
	for _, span := range trace.Spans() {
		if span.StepName == "llm_call" {
			statuses = append(statuses, span.Status)
			if span.AgentName != AgentMargin || (span.Status == observability.SpanFailed && span.Metadata.ErrorCode != "llm_rate_limited") {
				t.Fatalf("unexpected request telemetry: %+v", span)
			}
		}
	}
	if !reflect.DeepEqual(statuses, []string{observability.SpanFailed, observability.SpanCompleted}) {
		t.Fatalf("observed LLM attempt statuses %v", statuses)
	}
}

func testPrompt(request LanguageRequest) testAgentPrompt {
	var out testAgentPrompt
	_ = json.Unmarshal([]byte(request.Messages[1].Content), &out)
	return out
}

func agentFixtureResponse(schema string, skuIDs []string, discount int64) (LanguageResponse, error) {
	var value any
	switch schema {
	case "commercial_margin":
		result := specialistResponse[marginAdvice]{Summary: "Consider income and velocity"}
		for index, sku := range skuIDs {
			result.SKUs = append(result.SKUs, marginAdvice{SKUID: sku, ChangePrice: index == 0, SellingPriceMinor: 1200})
		}
		value = result
	case "commercial_promotion":
		result := specialistResponse[promoAdvice]{Summary: "Review expiry risk"}
		for index, sku := range skuIDs {
			result.SKUs = append(result.SKUs, promoAdvice{SKUID: sku, ChangePromotion: index == 0, DiscountBPS: discount, PromotionMinutes: 30})
		}
		value = result
	case "commercial_procurement":
		result := specialistResponse[OrderRecommendation]{Summary: "Replenish expected demand"}
		for index, sku := range skuIDs {
			qty := int64(0)
			if index == 0 {
				qty = 2
			}
			result.SKUs = append(result.SKUs, OrderRecommendation{SKUID: sku, Qty: qty})
		}
		value = result
	default:
		return LanguageResponse{}, errors.New("unexpected specialist schema")
	}
	content, err := json.Marshal(value)
	return LanguageResponse{Text: string(content)}, err
}
