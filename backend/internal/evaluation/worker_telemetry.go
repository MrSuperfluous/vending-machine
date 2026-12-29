package evaluation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
)

type spanSink interface {
	SaveSpans(context.Context, []observability.Span) error
}

func recordQueueWait(ctx context.Context, run domain.EvaluationRun, claimStarted, claimedAt time.Time) {
	if run.QueueSince == nil {
		return
	}
	// Anchor the domain clock's wait to the real claim interval.
	// This keeps the timeline consistent when the business clock is injected.
	start := claimStarted.Add(-max(0, run.UpdatedAt.Sub(*run.QueueSince)))
	_, wait := observability.StartSpanAt(ctx, "queue_wait", start)
	wait.EndAt(claimedAt, observability.SpanCompleted, observability.SpanMetadata{})
}

func consumerOutcome(outcome runOutcome, evaluationErr, returnedErr error) (string, observability.SpanMetadata) {
	switch {
	case evaluationErr != nil:
		return observability.SpanFailed, observability.SpanMetadata{ErrorCode: summarizeFailure(evaluationErr).Code}
	case returnedErr != nil:
		code := "completion_failed"
		if errors.Is(returnedErr, context.Canceled) {
			code = "consumer_canceled"
		}
		return observability.SpanFailed, observability.SpanMetadata{ErrorCode: code}
	case outcome.GateRequired != nil && !*outcome.GateRequired:
		return observability.SpanSkipped, observability.SpanMetadata{}
	default:
		return observability.SpanCompleted, observability.SpanMetadata{}
	}
}

func summarizeFailure(err error) errorEvidence {
	var operationErr *stageError
	if errors.As(err, &operationErr) {
		return operationErr.evidence
	}
	return errorEvidence{Stage: "evaluation", Code: "evaluation_failed", Message: "The evaluation attempt failed."}
}

func (w *Worker) persistTrace(ctx context.Context, logger *slog.Logger, trace *observability.Trace) {
	sink, ok := w.store.(spanSink)
	if !ok {
		return
	}
	spans := trace.Spans()
	// Write once, after the business result, with an independent deadline even on cancellation.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
	defer cancel()
	if err := sink.SaveSpans(writeCtx, spans); err != nil {
		logger.WarnContext(ctx, "evaluation_instrumentation_dropped", "operation", "evaluation.persist_spans", "span_count", len(spans))
	}
}
