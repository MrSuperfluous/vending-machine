package integration_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

type countedCommercialStore struct {
	*sqlite.DB
	snapshotReads int
	freshReads    int
}

func (s *countedCommercialStore) ReadCommercial(ctx context.Context, from, until time.Time) (evaluation.CommercialSnapshot, error) {
	s.snapshotReads++
	return s.DB.ReadCommercial(ctx, from, until)
}

func (s *countedCommercialStore) ReadExecution(ctx context.Context) (evaluation.ExecutionSnapshot, error) {
	s.freshReads++
	return s.DB.ReadExecution(ctx)
}

type correctionFixture struct {
	evaluation.FixtureAgents
	calls  int
	issues [][]evaluation.ValidationIssue
}

func (c *correctionFixture) Evaluate(_ context.Context, input evaluation.AgentInput, _ func(evaluation.AgentEvidence) error) (evaluation.Recommendations, error) {
	return correctionPrice(input.CurrentPricing["sku-water"].SellingPriceMinor * 2), nil
}

func (c *correctionFixture) Correct(_ context.Context, _ evaluation.AgentInput, current evaluation.Recommendations,
	issues []evaluation.ValidationIssue, _ func(evaluation.AgentEvidence) error) (evaluation.Recommendations, error) {
	c.calls++
	c.issues = append(c.issues, issues)
	if c.calls == 2 {
		return correctionPrice(3030), nil
	}
	return current, nil
}

func correctionPrice(price int64) evaluation.Recommendations {
	return evaluation.Recommendations{Pricing: []evaluation.PriceRecommendation{
		{SKUID: "sku-water", ChangePrice: true, SellingPriceMinor: price},
	}}
}

func commercialWorker(store evaluation.Store, runner evaluation.AgentRunner, now func() time.Time) *evaluation.Worker {
	return evaluation.NewWorker(store, runner, evaluation.WorkerConfig{
		Now: now, Supplier: adapters.MockSupplier{DeliveryFeeMinor: 1000, LeadTime: 24 * time.Hour},
	}, workerTestLogger())
}

func TestCommercialOutflowUsesDispenseTime(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	purchase, err := manager.Buy(f.ctx, "reserve-water", buyWater())
	requireOK(t, err)
	f.now = f.now.Add(2 * time.Hour)
	windowStart := f.now.Add(-time.Minute)
	snapshot, err := f.db.ReadCommercial(f.ctx, windowStart, f.now)
	requireOK(t, err)
	wantProfit := domain.Profit{RevenueMinor: 3000, MerchandiseCOGSMinor: 1200, NetProfitMinor: 1800}
	if len(snapshot.Sales) != 0 || snapshot.Profit != wantProfit {
		t.Fatalf("authorized purchase should affect profit before inventory outflow: %+v / %+v", snapshot.Sales, snapshot.Profit)
	}

	_, err = manager.Dispense(f.ctx, purchase.ID, "dispense-water", service.DispenseRequest{})
	requireOK(t, err)
	snapshot, err = f.db.ReadCommercial(f.ctx, windowStart, f.now)
	requireOK(t, err)
	if len(snapshot.Sales) != 1 || !snapshot.Sales[0].Dispensed || snapshot.Sales[0].Units != 1 || snapshot.Profit != wantProfit {
		t.Fatalf("dispensed reservation missing from completion window: %+v / %+v", snapshot.Sales, snapshot.Profit)
	}
}

func TestCommercialValidationCorrectsAtMostTwiceAndKeepsRejectedEvidence(t *testing.T) {
	f := newBusinessFixture(t)
	store := &countedCommercialStore{DB: f.db}
	runner := &correctionFixture{}
	worker := commercialWorker(store, runner, func() time.Time { return f.now })
	manager := f.manager(service.DispenseSuccess)
	sale, err := buyAndDispense(manager, f.ctx, "correction-purchase", buyWater())
	requireOK(t, err)
	processed, err := worker.ProcessOne(f.ctx)
	requireOK(t, err)
	detail, err := manager.EvaluationRun(f.ctx, sale.RunID)
	requireOK(t, err)
	state, err := manager.State(f.ctx)
	requireOK(t, err)
	var rejected int
	for _, action := range detail.Actions {
		if action.Status == domain.ActionRejected {
			rejected++
		}
	}
	if !processed || detail.Run.Status != domain.RunCompleted || runner.calls != 2 ||
		rejected != 2 || state.Slots[0].EffectivePriceMinor != 3030 {
		t.Fatalf("processed=%v run=%s calls=%d rejected=%d price=%d",
			processed, detail.Run.Status, runner.calls, rejected, state.Slots[0].EffectivePriceMinor)
	}
	if store.snapshotReads != 1 || store.freshReads != 3 || runner.issues[0][0].Agent != evaluation.AgentMargin {
		t.Fatalf("snapshot reads=%d fresh reads=%d correction issues=%+v", store.snapshotReads, store.freshReads, runner.issues)
	}
}

type memoryFixture struct {
	evaluation.FixtureAgents
	seen []evaluation.FeedbackLesson
}

func (m *memoryFixture) Evaluate(ctx context.Context, input evaluation.AgentInput, emit func(evaluation.AgentEvidence) error) (evaluation.Recommendations, error) {
	var evidence struct {
		Feedback []evaluation.FeedbackLesson `json:"historical_feedback"`
	}
	if err := json.Unmarshal(input.Context, &evidence); err != nil {
		return evaluation.Recommendations{}, err
	}
	m.seen = evidence.Feedback
	return m.FixtureAgents.Evaluate(ctx, input, emit)
}

func TestCommercialFeedbackIsGeneratedPersistedAndInjected(t *testing.T) {
	f := newBusinessFixture(t)
	manager := f.manager(service.DispenseSuccess)
	runner := &memoryFixture{}
	worker := commercialWorker(f.db, runner, func() time.Time { return f.now })
	first, err := buyAndDispense(manager, f.ctx, "feedback-source", buyWater())
	requireOK(t, err)
	processWorkerRun(t, f.ctx, worker)
	f.now = f.now.Add(time.Second)
	inserted, err := f.db.EnqueueScheduled(f.ctx, "feedback:test", "feedback", f.now)
	requireOK(t, err)
	if !inserted {
		t.Fatal("feedback trigger was not inserted")
	}
	processWorkerRun(t, f.ctx, worker)
	detail, err := manager.EvaluationRun(f.ctx, "schedule-feedback:test")
	requireOK(t, err)
	var outcome struct {
		Count int `json:"feedback_count"`
	}
	requireOK(t, json.Unmarshal(detail.Run.Outcome, &outcome))
	if detail.Run.Status != domain.RunCompleted || outcome.Count != 6 {
		t.Fatalf("feedback run = %+v, outcome = %+v", detail.Run, outcome)
	}
	saved, err := f.db.ReadCommercial(f.ctx, f.now.Add(-time.Hour), f.now)
	requireOK(t, err)
	for _, lesson := range saved.Feedback {
		if lesson.Text == "" || !slices.Contains(lesson.SourceIDs, first.RunID) || !json.Valid(lesson.Metrics) {
			t.Fatalf("missing persisted lesson evidence: %+v", lesson)
		}
	}
	for _, key := range []string{"demand-one", "demand-two"} {
		f.now = f.now.Add(time.Second)
		_, err := buyAndDispense(manager, f.ctx, key, buyWater())
		requireOK(t, err)
	}
	processWorkerRun(t, f.ctx, worker)
	if len(runner.seen) != 6 {
		t.Fatalf("next run received %d lessons", len(runner.seen))
	}
}
