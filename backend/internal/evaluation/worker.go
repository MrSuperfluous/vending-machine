package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
	"vending/internal/service"
)

var ErrLeaseLost = domain.ErrStaleClaim

type Completion struct {
	Outcome json.RawMessage
	Error   json.RawMessage
	States  []domain.EvaluationState
	RetryAt *time.Time
	Actions []domain.EvaluationAction
	Pricing []domain.PricingChange
	Lessons []FeedbackLesson
}

type Store interface {
	Claim(context.Context, time.Time, time.Duration, int) (domain.EvaluationRun, bool, error)
	ReadCommercial(context.Context, time.Time, time.Time) (CommercialSnapshot, error)
	ReadExecution(context.Context) (ExecutionSnapshot, error)
	ReadFeedback(context.Context, time.Time, time.Time) (FeedbackSnapshot, error)
	SaveRejectedActions(context.Context, string, int, time.Time, []domain.EvaluationAction) error
	SaveStep(context.Context, string, int, time.Time, domain.EvaluationStep) error
	Finish(context.Context, string, int, time.Time, Completion) error
}

type WorkerConfig struct {
	PollInterval   time.Duration
	LeaseDuration  time.Duration
	AttemptTimeout time.Duration
	RetryDelay     time.Duration
	MaxAttempts    int
	Now            func() time.Time
	Policy         CommercialPolicy
	Supplier       service.Supplier
}

type Worker struct {
	store        Store
	orchestrator orchestrator
	config       WorkerConfig
	logger       *slog.Logger
	wake         chan struct{}
}

func NewWorker(store Store, runner AgentRunner, config WorkerConfig, logger *slog.Logger) *Worker {
	if config.PollInterval <= 0 {
		config.PollInterval = 500 * time.Millisecond
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = 30 * time.Second
	}
	if config.AttemptTimeout <= 0 || config.AttemptTimeout >= config.LeaseDuration {
		config.AttemptTimeout = config.LeaseDuration - config.LeaseDuration/4
	}
	if config.RetryDelay <= 0 {
		config.RetryDelay = 250 * time.Millisecond
	}
	if config.MaxAttempts <= 0 {
		config.MaxAttempts = 3
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.Policy == (CommercialPolicy{}) {
		config.Policy = DefaultPolicy()
	}
	return &Worker{
		store: store, orchestrator: orchestrator{store: store, agents: runner, supplier: config.Supplier, policy: config.Policy, now: config.Now},
		config: config, logger: logger, wake: make(chan struct{}, 1),
	}
}

func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		for ctx.Err() == nil {
			claimed, err := w.ProcessOne(ctx)
			if err != nil || !claimed {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-ticker.C:
		}
	}
}

// ProcessOne claims at most one run. The durable queue is authoritative even if no wake arrives.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	started := time.Now()
	leaseCtx, release := context.WithDeadline(ctx, started.Add(w.config.LeaseDuration))
	defer release()
	run, ok, err := w.store.Claim(leaseCtx, w.config.Now().UTC(), w.config.LeaseDuration, w.config.MaxAttempts)
	claimedAt := time.Now()
	if err != nil {
		if ctx.Err() == nil {
			w.logger.WarnContext(ctx, "evaluation_claim_retry", "operation", "evaluation.claim", "outcome", "retry",
				"duration_ms", time.Since(started).Milliseconds(), "error", err)
		}
		return false, fmt.Errorf("claim evaluation: %w", err)
	}
	if !ok {
		return false, nil
	}

	logger := loggerForRun(w.logger, run)
	if run.Status == domain.RunFailed {
		var evidence errorEvidence
		_ = json.Unmarshal(run.ErrorJSON, &evidence)
		logger.ErrorContext(ctx, "evaluation_failed", "operation", "evaluation.recover", "outcome", domain.RunFailed,
			"error_code", evidence.Code, "duration_ms", time.Since(started).Milliseconds())
		trace := observability.NewTrace(run.ID, run.AttemptCount)
		_, span := observability.StartSpanAt(trace.Context(ctx), "claim_recovery", started)
		span.EndAt(claimedAt, observability.SpanFailed, observability.SpanMetadata{ErrorCode: evidence.Code})
		w.persistTrace(ctx, logger, trace)
		return true, nil
	}
	logger.DebugContext(ctx, "evaluation_claimed", "operation", "evaluation.claim", "outcome", domain.RunRunning,
		"duration_ms", time.Since(started).Milliseconds())
	return true, w.consume(ctx, leaseCtx, logger, run, started, claimedAt)
}

func (w *Worker) consume(ctx, leaseCtx context.Context, logger *slog.Logger, run domain.EvaluationRun, started, claimedAt time.Time) (returnedErr error) {
	trace := observability.NewLoggedTrace(run.ID, run.AttemptCount, w.logger)
	traceCtx := trace.Context(leaseCtx)
	recordQueueWait(traceCtx, run, started, claimedAt)
	consumerCtx, consumer := observability.StartSpanAt(traceCtx, "consumer_execution", claimedAt)
	attemptCtx, cancel := context.WithDeadline(consumerCtx, started.Add(w.config.AttemptTimeout))
	defer cancel()
	journal := attemptJournal{ctx: consumerCtx, store: w.store, now: w.config.Now, logger: logger, run: run}
	outcome, result, evaluationErr := w.orchestrator.evaluate(attemptCtx, &journal)
	defer func() {
		status, metadata := consumerOutcome(outcome, evaluationErr, returnedErr)
		consumer.End(status, metadata)
		w.persistTrace(ctx, logger, trace)
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if evaluationErr == nil && attemptCtx.Err() != nil {
		evaluationErr = failure("evaluation", "attempt_timeout", "The evaluation attempt timed out.", attemptCtx.Err())
	}
	if errors.Is(evaluationErr, ErrLeaseLost) {
		w.logPersistenceFailure(ctx, logger, started, evaluationErr)
		return fmt.Errorf("record evaluation %s attempt %d: %w", run.ID, run.AttemptCount, evaluationErr)
	}
	err := w.finish(consumerCtx, logger, run, started, outcome, result, evaluationErr)
	if errors.Is(err, domain.ErrCommercialStateChanged) {
		conflict := failure("action_execution", "stale_commercial_state", "Inputs changed while applying the validated strategy.", err)
		evaluationErr = conflict
		journalErr := journal.record(stage{kind: "action_execution", started: time.Now(), failure: conflict})
		if journalErr != conflict {
			return journalErr
		}
		err = w.finish(consumerCtx, logger, run, started, outcome, Completion{}, conflict)
	}
	if err != nil && ctx.Err() == nil {
		w.logPersistenceFailure(ctx, logger, started, err)
	}
	return err
}

func (w *Worker) finish(ctx context.Context, logger *slog.Logger, run domain.EvaluationRun, started time.Time,
	outcome runOutcome, result Completion, evaluationErr error) error {
	now := w.config.Now().UTC()
	var evidence errorEvidence
	if evaluationErr != nil {
		result = Completion{}
		evidence = summarizeFailure(evaluationErr)
		encoded, err := json.Marshal(evidence)
		if err != nil {
			return fmt.Errorf("encode evaluation failure: %w", err)
		}
		result.Error = encoded
		if run.AttemptCount < w.config.MaxAttempts {
			retryAt := now.Add(w.config.RetryDelay * time.Duration(run.AttemptCount))
			result.RetryAt = &retryAt
		}
	} else {
		encoded, err := json.Marshal(outcome)
		if err != nil {
			return fmt.Errorf("encode evaluation outcome: %w", err)
		}
		result.Outcome = encoded
	}

	persistStarted := time.Now()
	persistCtx, persist := observability.StartSpanAt(ctx, "persist_completion", persistStarted)
	err := w.store.Finish(persistCtx, run.ID, run.AttemptCount, now, result)
	persist.EndError(err, observability.SpanMetadata{})
	if err != nil {
		return fmt.Errorf("finish evaluation %s attempt %d: %w", run.ID, run.AttemptCount, err)
	}
	attrs := []any{"operation", "evaluation.finish", "duration_ms", time.Since(started).Milliseconds(),
		"persistence_duration_ms", time.Since(persistStarted).Milliseconds()}
	switch {
	case result.RetryAt != nil:
		logger.WarnContext(ctx, "evaluation_retry_queued", append(attrs, "outcome", domain.RunQueued,
			"error_code", evidence.Code, "stage", evidence.Stage, "error_message", evidence.Message)...)
	case evaluationErr != nil:
		logger.ErrorContext(ctx, "evaluation_failed", append(attrs, "outcome", domain.RunFailed,
			"error_code", evidence.Code, "stage", evidence.Stage, "error_message", evidence.Message)...)
	default:
		logger.InfoContext(ctx, "evaluation_completed", append(attrs, "outcome", domain.RunCompleted)...)
	}
	return nil
}

func (w *Worker) logPersistenceFailure(ctx context.Context, logger *slog.Logger, started time.Time, err error) {
	attrs := []any{"operation", "evaluation.persist", "outcome", "retry", "duration_ms", time.Since(started).Milliseconds()}
	if errors.Is(err, ErrLeaseLost) {
		logger.WarnContext(ctx, "evaluation_claim_lost", attrs...)
	} else {
		logger.WarnContext(ctx, "evaluation_persistence_retry", append(attrs, "error", err)...)
	}
}

func loggerForRun(logger *slog.Logger, run domain.EvaluationRun) *slog.Logger {
	logger = logger.With("run_id", run.ID, "attempt", run.AttemptCount, "trigger_type", run.TriggerType, "trigger_key", run.TriggerKey)
	var payload struct {
		PurchaseID string `json:"purchase_id"`
		OrderID    string `json:"order_id"`
	}
	if json.Unmarshal(run.TriggerPayload, &payload) != nil {
		return logger
	}
	if payload.PurchaseID != "" {
		logger = logger.With("purchase_id", payload.PurchaseID)
	}
	if payload.OrderID != "" {
		logger = logger.With("order_id", payload.OrderID)
	}
	return logger
}
