package observability

import (
	"context"
	"crypto/rand"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	SpanCompleted = "completed"
	SpanFailed    = "failed"
	SpanSkipped   = "skipped"
)

// SpanMetadata admits measurements and bounded identifiers rather than provider payloads.
type SpanMetadata struct {
	InputTokens        int64            `json:"input_tokens,omitempty"`
	OutputTokens       int64            `json:"output_tokens,omitempty"`
	CachedInputTokens  int64            `json:"cached_input_tokens,omitempty"`
	MessageCount       int              `json:"message_count,omitempty"`
	AvailableTools     int              `json:"available_tools,omitempty"`
	ToolCalls          int              `json:"tool_calls,omitempty"`
	HTTPStatus         int              `json:"http_status,omitempty"`
	Provider           string           `json:"provider,omitempty"`
	Model              string           `json:"model,omitempty"`
	CacheHits          int64            `json:"cache_hits,omitempty"`
	CacheMisses        int64            `json:"cache_misses,omitempty"`
	ValidationFailures map[string]int64 `json:"validation_failures,omitempty"`
	GateDecision       string           `json:"gate_decision,omitempty"`
	GateReasons        []string         `json:"gate_reasons,omitempty"`
	Operation          string           `json:"operation,omitempty"`
	ErrorCode          string           `json:"error_code,omitempty"`
}

type Span struct {
	RunID        string       `json:"run_id"`
	SpanID       string       `json:"span_id"`
	ParentSpanID string       `json:"parent_span_id,omitempty"`
	AgentName    string       `json:"agent_name,omitempty"`
	StepName     string       `json:"step_name"`
	Attempt      int          `json:"attempt"`
	StartTime    time.Time    `json:"start_time"`
	EndTime      time.Time    `json:"end_time"`
	DurationMS   int64        `json:"duration_ms"`
	Status       string       `json:"status"`
	Metadata     SpanMetadata `json:"metadata"`
}

type Trace struct {
	runID   string
	attempt int
	logger  *slog.Logger
	mu      sync.Mutex
	spans   []Span
}

type spanContextKey struct{}

type spanContext struct {
	trace  *Trace
	spanID string
	agent  string
}

type ActiveSpan struct {
	ctx   context.Context
	trace *Trace
	span  Span
	once  sync.Once
}

func NewTrace(runID string, attempt int) *Trace {
	return NewLoggedTrace(runID, attempt, nil)
}

func NewLoggedTrace(runID string, attempt int, logger *slog.Logger) *Trace {
	return &Trace{runID: runID, attempt: attempt, logger: logger}
}

func (t *Trace) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, spanContextKey{}, spanContext{trace: t})
}

func StartSpan(ctx context.Context, stepName string) (context.Context, *ActiveSpan) {
	return StartSpanAt(ctx, stepName, time.Now())
}

func StartSpanAt(ctx context.Context, stepName string, start time.Time) (context.Context, *ActiveSpan) {
	return startSpan(ctx, "", stepName, start, nil)
}

func StartSpanWithMetadata(ctx context.Context, stepName string, metadata SpanMetadata) (context.Context, *ActiveSpan) {
	return startSpan(ctx, "", stepName, time.Now(), &metadata)
}

func StartAgentSpan(ctx context.Context, agentName, stepName string) (context.Context, *ActiveSpan) {
	return startSpan(ctx, agentName, stepName, time.Now(), nil)
}

func startSpan(ctx context.Context, agent, step string, start time.Time, metadata *SpanMetadata) (context.Context, *ActiveSpan) {
	parent, ok := ctx.Value(spanContextKey{}).(spanContext)
	if !ok {
		return ctx, nil
	}
	if agent == "" {
		agent = parent.agent
	}
	span := Span{
		RunID: parent.trace.runID, Attempt: parent.trace.attempt, SpanID: rand.Text(),
		ParentSpanID: parent.spanID, AgentName: agent, StepName: step, StartTime: start,
	}
	child := spanContext{trace: parent.trace, spanID: span.SpanID, agent: agent}
	parent.trace.logSpan(ctx, "evaluation_span_started", span, metadata)
	return context.WithValue(ctx, spanContextKey{}, child), &ActiveSpan{ctx: ctx, trace: parent.trace, span: span}
}

func (s *ActiveSpan) End(status string, metadata SpanMetadata) {
	s.EndAt(time.Now(), status, metadata)
}

func (s *ActiveSpan) EndError(err error, metadata SpanMetadata) {
	status := SpanCompleted
	if err != nil {
		status = SpanFailed
	}
	s.End(status, metadata)
}

func (s *ActiveSpan) EndAt(end time.Time, status string, metadata SpanMetadata) {
	if s == nil {
		return
	}
	s.once.Do(func() {
		span := s.span
		if end.Before(span.StartTime) {
			end = span.StartTime
		}
		span.DurationMS = end.Sub(span.StartTime).Milliseconds()
		span.StartTime, span.EndTime, span.Status = span.StartTime.UTC(), end.UTC(), status
		metadata.ValidationFailures = maps.Clone(metadata.ValidationFailures)
		metadata.GateReasons = slices.Clone(metadata.GateReasons)
		span.Metadata = metadata
		s.trace.mu.Lock()
		s.trace.spans = append(s.trace.spans, span)
		s.trace.mu.Unlock()
		s.trace.logSpan(s.ctx, "evaluation_span_finished", span, &span.Metadata)
	})
}

func (t *Trace) Spans() []Span {
	t.mu.Lock()
	defer t.mu.Unlock()
	spans := append([]Span(nil), t.spans...)
	for i := range spans {
		spans[i].Metadata.ValidationFailures = maps.Clone(spans[i].Metadata.ValidationFailures)
		spans[i].Metadata.GateReasons = slices.Clone(spans[i].Metadata.GateReasons)
	}
	return spans
}
