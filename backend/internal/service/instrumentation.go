package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"vending/internal/domain"
	"vending/internal/observability"
)

type InstrumentationRun struct {
	RunID               string    `json:"run_id"`
	TriggerType         string    `json:"trigger_type"`
	Status              string    `json:"status"`
	AttemptCount        int       `json:"attempt_count"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
	ExecutionDurationMS *int64    `json:"execution_duration_ms"`
	QueueDurationMS     *int64    `json:"queue_duration_ms"`
	TotalDurationMS     *int64    `json:"total_duration_ms"`
	GateDecision        string    `json:"gate_decision,omitempty"`
}

type InstrumentationMetrics struct {
	AverageExecutionMS   *float64         `json:"average_execution_ms"`
	P95ExecutionMS       *int64           `json:"p95_execution_ms"`
	ExecutionSamples     int              `json:"execution_samples"`
	LLMCalls             int64            `json:"llm_calls"`
	InputTokens          int64            `json:"input_tokens"`
	OutputTokens         int64            `json:"output_tokens"`
	CacheHits            int64            `json:"cache_hits"`
	CacheMisses          int64            `json:"cache_misses"`
	CacheHitRate         *float64         `json:"cache_hit_rate"`
	EvaluationsTriggered int64            `json:"evaluations_triggered"`
	EvaluationsSkipped   int64            `json:"evaluations_skipped"`
	EvaluationSkipRate   *float64         `json:"evaluation_skip_rate"`
	ValidationFailures   map[string]int64 `json:"validation_failures"`
}

type InstrumentationSummary struct {
	Runs    []InstrumentationRun   `json:"runs"`
	Metrics InstrumentationMetrics `json:"metrics"`
}

type InstrumentationDetail struct {
	Run   InstrumentationRun   `json:"run"`
	Spans []observability.Span `json:"spans"`
}

func (s *Service) InstrumentationSummary(ctx context.Context, limit int) (InstrumentationSummary, error) {
	var result InstrumentationSummary
	if limit < 1 || limit > 100 {
		return result, domain.NewError("invalid_limit", "limit must be from 1 to 100")
	}
	err := s.store.Read(ctx, func(tx Repository) error {
		runs, err := tx.Runs(ctx, time.Time{}, "", limit)
		if err != nil {
			return fmt.Errorf("list runs for instrumentation: %w", err)
		}
		ids := make([]string, 0, len(runs))
		for _, run := range runs {
			ids = append(ids, run.ID)
		}
		spans, err := tx.InstrumentationSpans(ctx, ids)
		if err != nil {
			return fmt.Errorf("load recent instrumentation: %w", err)
		}
		result = summarizeInstrumentation(runs, spans)
		return nil
	})
	return result, err
}

func (s *Service) InstrumentationRun(ctx context.Context, id string) (InstrumentationDetail, error) {
	var result InstrumentationDetail
	err := s.store.Read(ctx, func(tx Repository) error {
		run, err := tx.Run(ctx, id)
		if err != nil {
			return fmt.Errorf("read instrumented evaluation: %w", err)
		}
		result.Spans, err = tx.InstrumentationSpans(ctx, []string{id})
		if err != nil {
			return fmt.Errorf("read evaluation instrumentation: %w", err)
		}
		result.Run, _ = summarizeInstrumentedRun(run, result.Spans)
		return nil
	})
	return result, err
}

func summarizeInstrumentation(runs []domain.EvaluationRun, spans []observability.Span) InstrumentationSummary {
	result := InstrumentationSummary{
		Runs:    make([]InstrumentationRun, 0, len(runs)),
		Metrics: InstrumentationMetrics{ValidationFailures: make(map[string]int64)},
	}
	spansByRun := make(map[string][]observability.Span, len(runs))
	for _, span := range spans {
		spansByRun[span.RunID] = append(spansByRun[span.RunID], span)
		result.Metrics.addSpan(span)
	}
	executionTimes := make([]int64, 0, len(runs))
	for _, run := range runs {
		item, observedAttempts := summarizeInstrumentedRun(run, spansByRun[run.ID])
		result.Runs = append(result.Runs, item)
		switch item.GateDecision {
		case "triggered":
			result.Metrics.EvaluationsTriggered++
		case "skipped":
			result.Metrics.EvaluationsSkipped++
		}
		if item.ExecutionDurationMS != nil && observedAttempts == run.AttemptCount &&
			(run.Status == domain.RunCompleted || run.Status == domain.RunFailed) {
			executionTimes = append(executionTimes, *item.ExecutionDurationMS)
		}
	}
	result.Metrics.calculateRates(executionTimes)
	return result
}

func summarizeInstrumentedRun(run domain.EvaluationRun, spans []observability.Span) (InstrumentationRun, int) {
	result := InstrumentationRun{
		RunID: run.ID, TriggerType: run.TriggerType, Status: run.Status, AttemptCount: run.AttemptCount,
		CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
	}
	var gateAttempt int
	var execution, queued []observability.Span
	for _, span := range spans {
		switch span.StepName {
		case "consumer_execution":
			execution = append(execution, span)
		case "queue_wait":
			queued = append(queued, span)
		}
		decision := span.Metadata.GateDecision
		if (decision == "triggered" || decision == "skipped") && span.Attempt >= gateAttempt {
			result.GateDecision, gateAttempt = decision, span.Attempt
		}
	}
	result.ExecutionDurationMS, result.QueueDurationMS = coveredMillis(execution), coveredMillis(queued)
	if len(execution) > 0 && len(queued) > 0 {
		result.TotalDurationMS = coveredMillis(append(execution, queued...))
	}
	return result, len(execution)
}

// A stale worker can outlive its lease, overlapping a recovery attempt's queue
// or execution interval. Count shared time only once in each measurement.
func coveredMillis(spans []observability.Span) *int64 {
	if len(spans) == 0 {
		return nil
	}
	slices.SortFunc(spans, func(a, b observability.Span) int {
		return a.StartTime.Compare(b.StartTime)
	})
	start, end := spans[0].StartTime, spans[0].EndTime
	var elapsed time.Duration
	for _, span := range spans[1:] {
		if span.StartTime.After(end) {
			elapsed += end.Sub(start)
			start, end = span.StartTime, span.EndTime
		} else if span.EndTime.After(end) {
			end = span.EndTime
		}
	}
	millis := (elapsed + end.Sub(start)).Milliseconds()
	return &millis
}

func (m *InstrumentationMetrics) addSpan(span observability.Span) {
	if span.StepName == "llm_call" {
		m.LLMCalls++
		m.InputTokens += span.Metadata.InputTokens
		m.OutputTokens += span.Metadata.OutputTokens
	}
	m.CacheHits += span.Metadata.CacheHits
	m.CacheMisses += span.Metadata.CacheMisses
	for reason, count := range span.Metadata.ValidationFailures {
		m.ValidationFailures[reason] += count
	}
}

func (m *InstrumentationMetrics) calculateRates(executionTimes []int64) {
	m.CacheHitRate = recordedRate(m.CacheHits, m.CacheMisses)
	m.EvaluationSkipRate = recordedRate(m.EvaluationsSkipped, m.EvaluationsTriggered)
	m.ExecutionSamples = len(executionTimes)
	if m.ExecutionSamples == 0 {
		return
	}
	var sum float64
	for _, duration := range executionTimes {
		sum += float64(duration)
	}
	average := sum / float64(m.ExecutionSamples)
	slices.Sort(executionTimes)
	// The nearest-rank percentile works for small samples without interpolation.
	p95 := executionTimes[(95*m.ExecutionSamples+99)/100-1]
	m.AverageExecutionMS, m.P95ExecutionMS = &average, &p95
}

func recordedRate(matches, others int64) *float64 {
	if matches == 0 && others == 0 {
		return nil
	}
	rate := float64(matches) / (float64(matches) + float64(others))
	return &rate
}
