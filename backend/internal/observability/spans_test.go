package observability_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"vending/internal/observability"
)

func TestTraceLogsLiveSpanBoundariesWithoutErrorContent(t *testing.T) {
	var output bytes.Buffer
	logger := observability.NewLogger(&output, slog.LevelDebug)
	trace := observability.NewLoggedTrace("logged-run", 1, logger)
	ctx, agent := observability.StartAgentSpan(trace.Context(t.Context()), "margin", "agent_execution")
	_, call := observability.StartSpanWithMetadata(ctx, "llm_call", observability.SpanMetadata{Provider: "groq", Model: "configured-model"})
	if !strings.Contains(output.String(), `"msg":"evaluation_span_started"`) || len(trace.Spans()) != 0 {
		t.Fatalf("start should be logged before the span finishes: %s", output.String())
	}
	call.EndError(errors.New("private provider response"), observability.SpanMetadata{HTTPStatus: 429, ErrorCode: "llm_rate_limited"})
	call.End(observability.SpanCompleted, observability.SpanMetadata{})
	agent.End(observability.SpanCompleted, observability.SpanMetadata{})
	if strings.Contains(output.String(), "private provider response") {
		t.Fatal("span log included the provider error text")
	}
	decoder := json.NewDecoder(&output)
	var start, finish struct {
		Message  string                     `json:"msg"`
		RunID    string                     `json:"run_id"`
		SpanID   string                     `json:"span_id"`
		Agent    string                     `json:"agent"`
		Step     string                     `json:"step"`
		Outcome  string                     `json:"outcome"`
		Metadata observability.SpanMetadata `json:"metadata"`
	}
	if err := decoder.Decode(&start); err != nil { // Parent agent start.
		t.Fatal(err)
	}
	if err := decoder.Decode(&start); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&finish); err != nil {
		t.Fatal(err)
	}
	if start.Step != "llm_call" || start.Metadata.Provider != "groq" || start.Metadata.Model != "configured-model" ||
		start.SpanID == "" || finish.SpanID != start.SpanID || finish.RunID != "logged-run" || finish.Agent != "margin" ||
		finish.Step != "llm_call" || finish.Message != "evaluation_span_finished" || finish.Outcome != observability.SpanFailed ||
		finish.Metadata.HTTPStatus != 429 || finish.Metadata.ErrorCode != "llm_rate_limited" {
		t.Fatalf("unexpected completion log: %+v", finish)
	}
	if err := decoder.Decode(&finish); err != nil { // Parent agent finish.
		t.Fatal(err)
	}
	if err := decoder.Decode(&finish); err != io.EOF {
		t.Fatalf("unexpected extra span log: %+v", finish)
	}
}

func TestTraceRecordsNestedSpansOnce(t *testing.T) {
	trace := observability.NewTrace("one-run", 2)
	started := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	ctx, root := observability.StartSpanAt(trace.Context(t.Context()), "consumer_execution", started)
	ctx, agent := observability.StartAgentSpan(ctx, "margin", "agent_execution")
	_, call := observability.StartSpan(ctx, "llm_call")
	call.End(observability.SpanCompleted, observability.SpanMetadata{InputTokens: 10, OutputTokens: 5})
	call.End(observability.SpanFailed, observability.SpanMetadata{})
	agent.EndError(errors.New("private provider content"), observability.SpanMetadata{ErrorCode: "agent_failed"})
	root.EndAt(started.Add(21*time.Millisecond), observability.SpanCompleted, observability.SpanMetadata{})

	spans := make(map[string]observability.Span)
	for _, span := range trace.Spans() {
		if span.SpanID == "" || span.RunID != "one-run" || span.Attempt != 2 {
			t.Fatalf("missing span identity: %+v", span)
		}
		spans[span.StepName] = span
	}
	if all := trace.Spans(); len(all) != 3 {
		t.Fatalf("got %d spans, want three", len(all))
	}
	execution, role, model := spans["consumer_execution"], spans["agent_execution"], spans["llm_call"]
	if execution.ParentSpanID != "" || execution.DurationMS != 21 || role.ParentSpanID != execution.SpanID ||
		model.ParentSpanID != role.SpanID || model.AgentName != "margin" || model.Metadata.InputTokens != 10 ||
		role.Status != "failed" || role.Metadata.ErrorCode != "agent_failed" || model.Status != "completed" {
		t.Fatalf("incorrect nested spans: %+v", spans)
	}
}

func TestTracePreservesOverlappingAgentIntervals(t *testing.T) {
	trace := observability.NewTrace("parallel-run", 1)
	ctx, root := observability.StartSpan(trace.Context(t.Context()), "consumer_execution")
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var agents sync.WaitGroup
	for _, name := range []string{"margin", "promotion"} {
		agents.Add(1)
		go func() {
			defer agents.Done()
			_, span := observability.StartAgentSpan(ctx, name, "agent_execution")
			started <- struct{}{}
			<-release
			span.End(observability.SpanCompleted, observability.SpanMetadata{})
		}()
	}
	<-started
	<-started
	close(release)
	agents.Wait()
	root.End(observability.SpanCompleted, observability.SpanMetadata{})

	var execution observability.Span
	var parallel []observability.Span
	for _, span := range trace.Spans() {
		if span.StepName == "agent_execution" {
			parallel = append(parallel, span)
		} else {
			execution = span
		}
	}
	if len(parallel) != 2 || parallel[0].SpanID == parallel[1].SpanID ||
		parallel[0].ParentSpanID != execution.SpanID || parallel[1].ParentSpanID != execution.SpanID ||
		parallel[0].StartTime.After(parallel[1].EndTime) || parallel[1].StartTime.After(parallel[0].EndTime) {
		t.Fatalf("agent intervals lost their overlap: %+v", parallel)
	}
}
