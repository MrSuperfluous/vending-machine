package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/httpapi"
	"vending/internal/observability"
	"vending/internal/service"
)

func TestInstrumentationSummaryReportsAnEmptyWindow(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), workerTestLogger())
	path := "/api/instrumentation/summary"

	response := callAPI(t, handler, http.MethodGet, path, "", "", http.StatusOK)
	var summary service.InstrumentationSummary
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &summary))
	if summary.Runs == nil || len(summary.Runs) != 0 || summary.Metrics.ExecutionSamples != 0 ||
		summary.Metrics.AverageExecutionMS != nil || summary.Metrics.P95ExecutionMS != nil ||
		summary.Metrics.CacheHitRate != nil || summary.Metrics.EvaluationSkipRate != nil ||
		summary.Metrics.ValidationFailures == nil {
		t.Fatalf("summary did not represent an empty window: %s", response.Body.String())
	}

	badLimit := callAPI(t, handler, http.MethodGet, path+"?limit=101", "", "", http.StatusBadRequest)
	expectAPIError(t, badLimit, "invalid_limit")
	unknown := callAPI(t, handler, http.MethodGet, "/api/instrumentation/runs/missing", "", "", http.StatusNotFound)
	expectAPIError(t, unknown, "not_found")
}

func TestInstrumentationAggregatesConsumerTimeAndRecordedMetrics(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), workerTestLogger())
	var spans []observability.Span
	for index := 1; index <= 20; index++ {
		id := fmt.Sprintf("timed-run-%02d", index)
		start := f.now.Add(time.Duration(index) * time.Minute)
		if index == 20 {
			saveInstrumentationRun(t, f, id, domain.RunFailed, 2, start)
			spans = append(spans, retryInstrumentationSpans(id, start)...)
			continue
		}
		saveInstrumentationRun(t, f, id, domain.RunCompleted, 1, start)
		spans = append(spans, instrumentationSpan(id, 1, "consumer_execution", start, int64(index)*10))
	}
	spans[0].Status = observability.SpanSkipped
	spans[0].Metadata.GateDecision = "skipped"
	requireOK(t, f.db.SaveSpans(f.ctx, spans))
	requireOK(t, f.db.SaveSpans(f.ctx, spans))

	response := callAPI(t, handler, http.MethodGet, "/api/instrumentation/summary", "", "", http.StatusOK)
	var summary service.InstrumentationSummary
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &summary))
	metrics := summary.Metrics
	if len(summary.Runs) != 20 || metrics.ExecutionSamples != 20 ||
		metrics.AverageExecutionMS == nil || *metrics.AverageExecutionMS != 105 ||
		metrics.P95ExecutionMS == nil || *metrics.P95ExecutionMS != 190 {
		t.Fatalf("unexpected sample or latency aggregate: %+v", metrics)
	}
	if metrics.LLMCalls != 2 || metrics.InputTokens != 18 || metrics.OutputTokens != 7 ||
		metrics.CacheHits != 3 || metrics.CacheMisses != 1 || metrics.CacheHitRate == nil || *metrics.CacheHitRate != 0.75 ||
		metrics.EvaluationsTriggered != 1 || metrics.EvaluationsSkipped != 1 ||
		metrics.EvaluationSkipRate == nil || *metrics.EvaluationSkipRate != 0.5 ||
		len(metrics.ValidationFailures) != 2 || metrics.ValidationFailures["margin_too_low"] != 3 || metrics.ValidationFailures["unknown_sku"] != 1 {
		t.Fatalf("unexpected instrumentation metrics: %+v", metrics)
	}
	run := summary.Runs[0]
	if run.RunID != "timed-run-20" || run.Status != domain.RunFailed || run.GateDecision != "triggered" ||
		run.ExecutionDurationMS == nil || *run.ExecutionDurationMS != 200 ||
		run.QueueDurationMS == nil || *run.QueueDurationMS != 57 ||
		run.TotalDurationMS == nil || *run.TotalDurationMS != 257 {
		t.Fatalf("expected only the two consumer intervals plus queue time: %+v", run)
	}

	response = callAPI(t, handler, http.MethodGet, "/api/instrumentation/runs/"+run.RunID, "", "", http.StatusOK)
	var detail service.InstrumentationDetail
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &detail))
	var calls []observability.Span
	for _, span := range detail.Spans {
		if span.StepName == "llm_call" {
			calls = append(calls, span)
		}
	}
	if len(calls) != 2 || calls[0].ParentSpanID != "2-margin" || calls[1].ParentSpanID != "2-promotion" ||
		calls[0].AgentName != "margin" || calls[1].AgentName != "promotion" ||
		!calls[1].StartTime.Before(calls[0].EndTime) {
		t.Fatalf("waterfall lost agent attribution, parentage, or concurrency: %+v", calls)
	}
}

func TestInstrumentationLeavesLegacyDurationsUnmeasured(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), workerTestLogger())
	saveInstrumentationRun(t, f, "legacy-evaluation", domain.RunCompleted, 1, f.now)
	response := callAPI(t, handler, http.MethodGet, "/api/instrumentation/runs/legacy-evaluation", "", "", http.StatusOK)
	var detail service.InstrumentationDetail
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &detail))
	if detail.Spans == nil || len(detail.Spans) != 0 || detail.Run.ExecutionDurationMS != nil ||
		detail.Run.QueueDurationMS != nil || detail.Run.TotalDurationMS != nil || detail.Run.Status != domain.RunCompleted {
		t.Fatalf("legacy telemetry should report unavailable measurements: %+v", detail)
	}
}

func TestInstrumentationLatencyDoesNotDoubleCountRecoveredAttemptOverlap(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), workerTestLogger())
	const id = "overlapping-recovery"
	saveInstrumentationRun(t, f, id, domain.RunCompleted, 2, f.now)
	requireOK(t, f.db.SaveSpans(f.ctx, []observability.Span{
		instrumentationSpan(id, 1, "queue_wait", f.now, 10),
		instrumentationSpan(id, 1, "consumer_execution", f.now.Add(10*time.Millisecond), 90),
		instrumentationSpan(id, 2, "queue_wait", f.now.Add(70*time.Millisecond), 10),
		instrumentationSpan(id, 2, "consumer_execution", f.now.Add(80*time.Millisecond), 70),
	}))
	response := callAPI(t, handler, http.MethodGet, "/api/instrumentation/runs/"+id, "", "", http.StatusOK)
	var detail service.InstrumentationDetail
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &detail))
	if detail.Run.ExecutionDurationMS == nil || *detail.Run.ExecutionDurationMS != 140 ||
		detail.Run.QueueDurationMS == nil || *detail.Run.QueueDurationMS != 20 ||
		detail.Run.TotalDurationMS == nil || *detail.Run.TotalDurationMS != 150 {
		t.Fatalf("overlapping measurements were double counted: %s", response.Body.String())
	}
}

func saveInstrumentationRun(t *testing.T, f *businessFixture, id, status string, attempts int, start time.Time) {
	t.Helper()
	run := domain.EvaluationRun{
		ID: id, TriggerKey: id, TriggerType: "periodic", TriggerPayload: json.RawMessage(`{}`),
		Status: status, AttemptCount: attempts, NextAttemptAt: start, CreatedAt: start, UpdatedAt: start,
	}
	requireOK(t, f.db.Write(f.ctx, func(tx service.Repository) error { return tx.Queue(f.ctx, run) }))
}

func retryInstrumentationSpans(id string, start time.Time) []observability.Span {
	queuedFirst := instrumentationSpan(id, 1, "queue_wait", start, 30)
	firstAttempt := instrumentationSpan(id, 1, "consumer_execution", queuedFirst.EndTime, 70)
	firstAttempt.Status = observability.SpanFailed
	firstAttempt.Metadata.GateDecision = "skipped"
	queuedAgain := instrumentationSpan(id, 2, "queue_wait", firstAttempt.EndTime, 27)
	retry := instrumentationSpan(id, 2, "consumer_execution", queuedAgain.EndTime, 130)
	retry.Status = observability.SpanFailed
	retry.Metadata.GateDecision = "triggered"

	margin := instrumentationSpan(id, 2, "agent_execution", retry.StartTime.Add(10*time.Millisecond), 100)
	margin.SpanID, margin.AgentName, margin.ParentSpanID = "2-margin", "margin", retry.SpanID
	promotion := instrumentationSpan(id, 2, "agent_execution", retry.StartTime.Add(5*time.Millisecond), 105)
	promotion.SpanID, promotion.AgentName, promotion.ParentSpanID = "2-promotion", "promotion", retry.SpanID
	marginCall := instrumentationSpan(id, 2, "llm_call", margin.StartTime, 45)
	marginCall.SpanID, marginCall.AgentName, marginCall.ParentSpanID = "2-margin-call", margin.AgentName, margin.SpanID
	marginCall.Metadata.InputTokens, marginCall.Metadata.OutputTokens = 11, 6
	promotionCall := instrumentationSpan(id, 2, "llm_call", promotion.StartTime.Add(10*time.Millisecond), 56)
	promotionCall.SpanID, promotionCall.AgentName, promotionCall.ParentSpanID = "2-promotion-call", promotion.AgentName, promotion.SpanID
	promotionCall.Metadata.InputTokens, promotionCall.Metadata.OutputTokens = 7, 1
	promotionCall.Status = observability.SpanFailed

	cache := instrumentationSpan(id, 2, "cache_lookup", retry.StartTime, 1)
	cache.ParentSpanID = retry.SpanID
	cache.Metadata.CacheHits, cache.Metadata.CacheMisses = 3, 1
	validation := instrumentationSpan(id, 2, "backend_validation", retry.EndTime.Add(-10*time.Millisecond), 10)
	validation.ParentSpanID = retry.SpanID
	validation.Metadata.ValidationFailures = map[string]int64{"margin_too_low": 3, "unknown_sku": 1}
	return []observability.Span{queuedFirst, firstAttempt, queuedAgain, retry, margin, promotion, marginCall, promotionCall, cache, validation}
}

func instrumentationSpan(runID string, attempt int, name string, start time.Time, durationMS int64) observability.Span {
	return observability.Span{
		RunID: runID, SpanID: fmt.Sprintf("%d-%s", attempt, name), Attempt: attempt, StepName: name,
		StartTime: start, EndTime: start.Add(time.Duration(durationMS) * time.Millisecond),
		DurationMS: durationMS, Status: observability.SpanCompleted,
	}
}
