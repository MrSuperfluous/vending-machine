package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/httpapi"
	"vending/internal/observability"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

func TestWorkerExposesFailedSuccessfulAndSkippedInstrumentation(t *testing.T) {
	ctx := t.Context()
	now := workerTestTime()
	db, _ := newWorkerDatabase(t, ctx, now)
	config := workerTestConfig(&now)
	config.MaxAttempts = 1
	failed := evaluation.NewWorker(db, failingWorkerAgents{}, config, workerTestLogger())
	worker := evaluation.NewWorker(db, evaluation.FixtureAgents{}, config, workerTestLogger())
	handler := httpapi.New(service.New(db, nil, nil, nil, service.Options{}), workerTestLogger())
	for _, sample := range []struct {
		id, consumerStatus, gateDecision, runStatus string
		worker                                      *evaluation.Worker
	}{
		{"failed", "failed", "triggered", domain.RunFailed, failed},
		{"evaluated", "completed", "triggered", domain.RunCompleted, worker},
		{"skipped", "skipped", "skipped", domain.RunCompleted, worker},
	} {
		queueWorkerRun(t, ctx, db, sample.id, "periodic", `{}`, now)
		now = now.Add(150 * time.Millisecond)
		processWorkerRun(t, ctx, sample.worker)
		response := callAPI(t, handler, http.MethodGet, "/api/instrumentation/runs/"+sample.id, "", "", http.StatusOK)
		if bytes.Contains(response.Body.Bytes(), []byte("unsanitized-agent-error")) {
			t.Fatal("instrumentation contains a raw provider error")
		}
		var detail service.InstrumentationDetail
		requireOK(t, json.Unmarshal(response.Body.Bytes(), &detail))
		if detail.Run.Status != sample.runStatus || detail.Run.QueueDurationMS == nil || *detail.Run.QueueDurationMS < 150 ||
			detail.Run.ExecutionDurationMS == nil || detail.Run.TotalDurationMS == nil {
			t.Fatalf("unexpected timings or status for %s: %+v", sample.id, detail.Run)
		}
		consumer := requireInstrumentationSpan(t, detail, "consumer_execution")
		gate := requireInstrumentationSpan(t, detail, "should_evaluate")
		wait := requireInstrumentationSpan(t, detail, "queue_wait")
		if consumer.Status != sample.consumerStatus || gate.Metadata.GateDecision != sample.gateDecision ||
			gate.ParentSpanID != consumer.SpanID || !wait.EndTime.Equal(consumer.StartTime) ||
			*detail.Run.TotalDurationMS != consumer.EndTime.Sub(wait.StartTime).Milliseconds() {
			t.Fatalf("unexpected trace for %s: %+v", sample.id, detail.Spans)
		}
		if sample.gateDecision == "skipped" && slices.ContainsFunc(detail.Spans, func(span observability.Span) bool {
			return span.StepName == "agent_execution" || span.StepName == "llm_call"
		}) {
			t.Fatalf("a gated skip included agent execution: %+v", detail.Spans)
		}
	}
	response := callAPI(t, handler, http.MethodGet, "/api/instrumentation/summary?limit=3", "", "", http.StatusOK)
	var summary service.InstrumentationSummary
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &summary))
	if summary.Metrics.ExecutionSamples != 3 || summary.Metrics.EvaluationsTriggered != 2 ||
		summary.Metrics.EvaluationsSkipped != 1 || summary.Metrics.LLMCalls != 0 {
		t.Fatalf("unexpected instrumentation summary: %+v", summary.Metrics)
	}
}

func requireInstrumentationSpan(t *testing.T, detail service.InstrumentationDetail, name string) observability.Span {
	t.Helper()
	for _, span := range detail.Spans {
		if span.StepName == name {
			return span
		}
	}
	t.Fatalf("missing span %q in run %s", name, detail.Run.RunID)
	return observability.Span{}
}

type unavailableSpanStore struct {
	*sqlite.DB
	writes int
}

func (s *unavailableSpanStore) SaveSpans(context.Context, []observability.Span) error {
	s.writes++
	return errors.New("instrumentation storage unavailable")
}

func TestInstrumentationFailureDoesNotFailEvaluation(t *testing.T) {
	ctx := t.Context()
	now := workerTestTime()
	db, _ := newWorkerDatabase(t, ctx, now)
	store := &unavailableSpanStore{DB: db}
	worker := evaluation.NewWorker(store, evaluation.FixtureAgents{Demonstrate: true}, workerTestConfig(&now), workerTestLogger())
	queueWorkerRun(t, ctx, db, "trace-write-failure", "periodic", `{}`, now)
	processWorkerRun(t, ctx, worker)
	run, steps := readWorkerRun(t, ctx, db, "trace-write-failure")
	if store.writes != 1 || run.Status != domain.RunCompleted || !slices.ContainsFunc(steps, func(step domain.EvaluationStep) bool {
		return step.StepType == "action_execution"
	}) {
		t.Fatalf("span storage failure interfered with evaluation or actions: status=%s, writes=%d", run.Status, store.writes)
	}
}
