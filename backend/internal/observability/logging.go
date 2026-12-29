package observability

import (
	"context"
	"io"
	"log/slog"
)

func NewLogger(output io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(output, &slog.HandlerOptions{Level: level}))
}

func (t *Trace) logSpan(ctx context.Context, event string, span Span, metadata *SpanMetadata) {
	if t.logger == nil || !t.logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	switch span.StepName {
	case "agent_execution", "backend_validation", "consumer_execution", "llm_call", "llm_token_budget_admission", "reconciliation", "should_evaluate":
	default:
		return
	}
	attrs := []slog.Attr{
		slog.String("run_id", span.RunID), slog.Int("attempt", span.Attempt),
		slog.String("span_id", span.SpanID), slog.String("step", span.StepName),
	}
	if span.ParentSpanID != "" {
		attrs = append(attrs, slog.String("parent_span_id", span.ParentSpanID))
	}
	if span.AgentName != "" {
		attrs = append(attrs, slog.String("agent", span.AgentName))
	}
	if span.Status != "" {
		attrs = append(attrs, slog.String("outcome", span.Status), slog.Int64("duration_ms", span.DurationMS))
	}
	if metadata != nil {
		attrs = append(attrs, slog.Any("metadata", *metadata))
	}
	t.logger.LogAttrs(ctx, slog.LevelDebug, event, attrs...)
}
