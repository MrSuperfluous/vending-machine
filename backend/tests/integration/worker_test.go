package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"vending/internal/adapters"
	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

func TestWorkerRecoversQueueAndKeepsPriorAttemptAfterReopen(t *testing.T) {
	ctx := context.Background()
	now := workerTestTime()
	db, path := newWorkerDatabase(t, ctx, now)
	queueWorkerRun(t, ctx, db, "interrupted", "periodic", `{"scheduled_at":"2026-08-01T09:00:00Z"}`, now)
	first := claimWorkerRun(t, ctx, db, now, time.Second)
	checkpoint := domain.EvaluationStep{
		ID: "first-checkpoint", Sequence: 1, StepType: "input_preparation", Status: domain.RunCompleted,
		InputJSON: json.RawMessage(`{"snapshot":"saved-before-restart"}`), CreatedAt: now, UpdatedAt: now,
	}
	if err := db.SaveStep(ctx, first.ID, first.AttemptCount, now, checkpoint); err != nil {
		t.Fatal(err)
	}
	queueWorkerRun(t, ctx, db, "waiting", "periodic", `{}`, now.Add(time.Second))
	db.Close()

	reopened, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	now = now.Add(time.Second)
	config := workerTestConfig(&now)
	config.PollInterval = time.Hour
	worker := evaluation.NewWorker(reopened, evaluation.FixtureAgents{}, config, workerTestLogger())
	workerCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		worker.Run(workerCtx)
	}()
	t.Cleanup(func() { stop(); <-stopped })
	awaitWorkerCompletion(t, workerCtx, reopened, "waiting")

	recovered, steps := readWorkerRun(t, ctx, reopened, first.ID)
	if recovered.Status != domain.RunCompleted || recovered.AttemptCount != 2 {
		t.Fatalf("recovered run = %+v", recovered)
	}
	if len(steps) < 2 || steps[0].ID != checkpoint.ID || steps[0].AttemptNumber != 1 ||
		string(steps[0].InputJSON) != string(checkpoint.InputJSON) ||
		steps[1].AttemptNumber != 2 || steps[1].StepType != "input_preparation" {
		t.Fatalf("recovered attempt evidence = %+v", steps)
	}
	waiting, waitingSteps := readWorkerRun(t, ctx, reopened, "waiting")
	if waiting.Status != domain.RunCompleted || waiting.AttemptCount != 1 || len(waitingSteps) == 0 {
		t.Fatalf("waiting run = %+v, steps=%d", waiting, len(waitingSteps))
	}
}

func TestWorkerLeaseFenceRejectsExpiredAndReplacedAttempts(t *testing.T) {
	ctx := context.Background()
	now := workerTestTime()
	db, _ := newWorkerDatabase(t, ctx, now)
	queueWorkerRun(t, ctx, db, "fence", "periodic", `{}`, now)
	first := claimWorkerRun(t, ctx, db, now, time.Second)
	staleStep := domain.EvaluationStep{
		ID: "stale-step", Sequence: 1, StepType: "gate", Status: domain.RunCompleted,
		CreatedAt: now, UpdatedAt: now,
	}

	now = now.Add(time.Second)
	if err := db.SaveStep(ctx, first.ID, first.AttemptCount, now, staleStep); !errors.Is(err, domain.ErrStaleClaim) {
		t.Fatalf("expired step error = %v, want stale claim", err)
	}
	second := claimWorkerRun(t, ctx, db, now, time.Second)
	if second.ID != first.ID || second.AttemptCount != first.AttemptCount+1 {
		t.Fatalf("replacement claim = %+v, first = %+v", second, first)
	}
	if err := db.SaveStep(ctx, first.ID, first.AttemptCount, now, staleStep); !errors.Is(err, domain.ErrStaleClaim) {
		t.Fatalf("replaced step error = %v, want stale claim", err)
	}
	if err := db.SaveRejectedActions(ctx, first.ID, first.AttemptCount, now, []domain.EvaluationAction{{
		Kind: domain.ActionPricing, Status: domain.ActionRejected, Proposed: json.RawMessage(`{}`),
	}}); !errors.Is(err, domain.ErrStaleClaim) {
		t.Fatalf("replaced action error = %v, want stale claim", err)
	}
	staleCompletion := evaluation.Completion{
		Outcome: json.RawMessage(`{"stale":true}`),
		States: []domain.EvaluationState{{EvaluationType: "commercial", ScopeID: "machine", InputFingerprint: "stale",
			PolicyVersion: "v1", ProviderMode: "fixture", EvaluatedAt: now, SnapshotJSON: json.RawMessage(`{"stale":true}`)}},
	}
	if err := db.Finish(ctx, first.ID, first.AttemptCount, now, staleCompletion); !errors.Is(err, domain.ErrStaleClaim) {
		t.Fatalf("replaced completion error = %v, want stale claim", err)
	}
	if err := db.Finish(ctx, second.ID, second.AttemptCount, now, evaluation.Completion{Outcome: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	current, steps := readWorkerRun(t, ctx, db, first.ID)
	if current.Status != domain.RunCompleted || string(current.OutcomeJSON) != `{}` || len(steps) != 0 {
		t.Fatalf("current run = %+v, steps=%+v", current, steps)
	}
	if snapshot := readWorkerSnapshot(t, ctx, db, now); snapshot.Baseline.LastRunID != "" {
		t.Fatalf("stale attempt published a baseline: %+v", snapshot.Baseline)
	}
}

func TestWorkerAdvancesCentralSnapshotOnlyAfterSignificantChange(t *testing.T) {
	ctx := context.Background()
	now := workerTestTime()
	db, _ := newWorkerDatabase(t, ctx, now)
	worker := evaluation.NewWorker(db, evaluation.FixtureAgents{}, workerTestConfig(&now), workerTestLogger())
	queueWorkerRun(t, ctx, db, "baseline", "purchase", `{"sku_id":"sku-water","slot_id":"slot-1","purchase_id":"original"}`, now)
	processWorkerRun(t, ctx, worker)
	baseline := readWorkerSnapshot(t, ctx, db, now).Baseline
	if baseline.LastRunID != "baseline" || !json.Valid(baseline.SnapshotJSON) {
		t.Fatalf("expected initial evaluation snapshot: %+v", baseline)
	}

	now = now.Add(time.Minute)
	queueWorkerRun(t, ctx, db, "same", "delivery", `{"order_id":"different-trigger"}`, now)
	processWorkerRun(t, ctx, worker)
	_, same := readWorkerRun(t, ctx, db, "same")
	assertWorkerGate(t, same, false)
	if state := readWorkerSnapshot(t, ctx, db, now).Baseline; state.LastRunID != "baseline" {
		t.Fatalf("unchanged state advanced baseline: %+v", state)
	}

	now = now.Add(time.Minute)
	if err := db.Write(ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(ctx, "slot-1")
		if err != nil {
			return err
		}
		batch := slot.Batches[0]
		batch.Qty -= 2
		if err := repo.UpdateBatch(ctx, batch); err != nil {
			return err
		}
		slot.Version++
		slot.UpdatedAt = now
		return repo.UpdateSlot(ctx, slot)
	}); err != nil {
		t.Fatal(err)
	}
	queueWorkerRun(t, ctx, db, "new-stock", "periodic", `{}`, now)
	processWorkerRun(t, ctx, worker)
	changed, steps := readWorkerRun(t, ctx, db, "new-stock")
	if changed.Status != domain.RunCompleted {
		t.Fatalf("changed run status = %q", changed.Status)
	}
	assertWorkerGate(t, steps, false)
	state := readWorkerSnapshot(t, ctx, db, now).Baseline
	if state.LastRunID != "new-stock" || state.InputFingerprint == baseline.InputFingerprint {
		t.Fatalf("material no-action decision did not advance baseline: %+v", state)
	}
}

type failingWorkerAgents struct{ evaluation.FixtureAgents }

func (failingWorkerAgents) Evaluate(context.Context, evaluation.AgentInput, func(evaluation.AgentEvidence) error) (evaluation.Recommendations, error) {
	return evaluation.Recommendations{}, errors.New("unsanitized-agent-error")
}

func TestWorkerBoundsRetriesAndSanitizesAgentErrors(t *testing.T) {
	ctx := context.Background()
	now := workerTestTime()
	db, _ := newWorkerDatabase(t, ctx, now)
	config := workerTestConfig(&now)
	config.MaxAttempts, config.RetryDelay = 2, time.Second
	worker := evaluation.NewWorker(db, failingWorkerAgents{}, config, workerTestLogger())
	queueWorkerRun(t, ctx, db, "bad-proposal", "periodic", `{}`, now)
	processWorkerRun(t, ctx, worker)
	retry, _ := readWorkerRun(t, ctx, db, "bad-proposal")
	if retry.Status != domain.RunQueued || retry.AttemptCount != 1 || !retry.NextAttemptAt.Equal(now.Add(time.Second)) {
		t.Fatalf("retry run = %+v", retry)
	}
	if claimed, err := worker.ProcessOne(ctx); err != nil || claimed {
		t.Fatalf("worker ignored retry delay: claimed=%t, error=%v", claimed, err)
	}

	now = now.Add(time.Second)
	processWorkerRun(t, ctx, worker)
	failed, steps := readWorkerRun(t, ctx, db, "bad-proposal")
	if failed.Status != domain.RunFailed || failed.AttemptCount != 2 {
		t.Fatalf("failed run = %+v, evidence count = %d", failed, len(steps))
	}
	attempts := map[int]bool{}
	for _, step := range steps {
		if step.StepType == "input_preparation" {
			attempts[step.AttemptNumber] = true
		}
	}
	if !attempts[1] || !attempts[2] {
		t.Fatalf("missing input checkpoint across attempts: %+v", steps)
	}
	evidence, err := json.Marshal(steps)
	requireOK(t, err)
	if !bytes.Contains(failed.ErrorJSON, []byte("agents_failed")) ||
		bytes.Contains(failed.ErrorJSON, []byte("unsanitized-agent-error")) || bytes.Contains(evidence, []byte("unsanitized-agent-error")) {
		t.Fatalf("unexpected failure evidence: %s / %s", failed.ErrorJSON, evidence)
	}
	if snapshot := readWorkerSnapshot(t, ctx, db, now); snapshot.Baseline.LastRunID != "" {
		t.Fatalf("failed attempt published a baseline: %+v", snapshot.Baseline)
	}
}

func TestWorkerTerminalizesExhaustedClaimsAndRetries(t *testing.T) {
	tests := []struct {
		name  string
		retry bool
		code  string
	}{
		{"expired_final_lease", false, "lease_exhausted"},
		{"retry_budget_reduced", true, "attempts_exhausted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			now := workerTestTime()
			db, _ := newWorkerDatabase(t, ctx, now)
			queueWorkerRun(t, ctx, db, "exhausted", "periodic", `{}`, now)
			initial := claimWorkerRun(t, ctx, db, now, time.Second)
			if tt.retry {
				retryAt := now.Add(time.Second)
				if err := db.Finish(ctx, initial.ID, initial.AttemptCount, now, evaluation.Completion{
					Error: json.RawMessage(`{"code":"retryable"}`), RetryAt: &retryAt,
				}); err != nil {
					t.Fatal(err)
				}
			}
			now = now.Add(time.Second)
			config := workerTestConfig(&now)
			config.MaxAttempts = 1
			worker := evaluation.NewWorker(db, evaluation.FixtureAgents{}, config, workerTestLogger())
			processWorkerRun(t, ctx, worker)
			failed, steps := readWorkerRun(t, ctx, db, initial.ID)
			var evidence struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(failed.ErrorJSON, &evidence); err != nil {
				t.Fatal(err)
			}
			if failed.Status != domain.RunFailed || failed.AttemptCount != 1 || evidence.Code != tt.code || len(steps) != 0 {
				t.Fatalf("exhausted run = %+v, error code=%q, steps=%d", failed, evidence.Code, len(steps))
			}
		})
	}
}

func workerTestTime() time.Time { return time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC) }

func workerTestLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func workerTestConfig(now *time.Time) evaluation.WorkerConfig {
	return evaluation.WorkerConfig{
		Now: func() time.Time { return *now }, Supplier: adapters.MockSupplier{DeliveryFeeMinor: 1000, LeadTime: 24 * time.Hour},
	}
}

func newWorkerDatabase(t *testing.T, ctx context.Context, now time.Time) (*sqlite.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.sqlite")
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Seed(ctx, now); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func queueWorkerRun(t *testing.T, ctx context.Context, db *sqlite.DB, id, kind, payload string, now time.Time) {
	t.Helper()
	if err := db.Write(ctx, func(repo service.Repository) error {
		return repo.Queue(ctx, domain.EvaluationRun{
			ID: id, TriggerType: kind, TriggerKey: id, TriggerPayload: json.RawMessage(payload), ProviderMode: "fixture",
			Status: domain.RunQueued, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func awaitWorkerCompletion(t *testing.T, ctx context.Context, db *sqlite.DB, id string) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		run, _ := readWorkerRun(t, ctx, db, id)
		if run.Status == domain.RunCompleted {
			return
		}
		if run.Status == domain.RunFailed {
			t.Fatalf("startup worker failed %s: %s", id, run.ErrorJSON)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("startup worker left %s %s: %v", id, run.Status, ctx.Err())
		case <-ticker.C:
		}
	}
}

func claimWorkerRun(t *testing.T, ctx context.Context, db *sqlite.DB, now time.Time, lease time.Duration) domain.EvaluationRun {
	t.Helper()
	run, ok, err := db.Claim(ctx, now, lease, 3)
	if err != nil || !ok {
		t.Fatalf("claim run: claimed=%t, error=%v", ok, err)
	}
	return run
}

func processWorkerRun(t *testing.T, ctx context.Context, worker *evaluation.Worker) {
	t.Helper()
	if claimed, err := worker.ProcessOne(ctx); err != nil || !claimed {
		t.Fatalf("process run: claimed=%t, error=%v", claimed, err)
	}
}

func readWorkerRun(t *testing.T, ctx context.Context, db *sqlite.DB, id string) (domain.EvaluationRun, []domain.EvaluationStep) {
	t.Helper()
	var run domain.EvaluationRun
	var steps []domain.EvaluationStep
	if err := db.Read(ctx, func(repo service.Repository) error {
		var err error
		run, err = repo.Run(ctx, id)
		if err != nil {
			return err
		}
		steps, err = repo.Steps(ctx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return run, steps
}

func readWorkerSnapshot(t *testing.T, ctx context.Context, db *sqlite.DB, now time.Time) evaluation.CommercialSnapshot {
	t.Helper()
	snapshot, err := db.ReadCommercial(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertWorkerGate(t *testing.T, steps []domain.EvaluationStep, want bool) {
	t.Helper()
	var gate *bool
	var ranAgents bool
	for _, step := range steps {
		switch step.StepType {
		case "commercial_gate":
			var outcome struct {
				Required *bool `json:"required"`
			}
			requireOK(t, json.Unmarshal(step.OutputJSON, &outcome))
			gate = outcome.Required
		case "agent_execution":
			ranAgents = true
		}
	}
	if gate == nil || *gate != want || ranAgents != want {
		t.Fatalf("gate or agent execution disagreed with expected result %t: %+v", want, steps)
	}
}
