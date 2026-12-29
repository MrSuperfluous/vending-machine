package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vending/internal/observability"
)

// SaveSpans commits a completed telemetry batch independently of the evaluation outcome.
func (db *DB) SaveSpans(ctx context.Context, spans []observability.Span) error {
	if len(spans) == 0 {
		return nil
	}
	return db.writeTx(ctx, func(repo repository) error {
		statement, err := repo.tx.PrepareContext(ctx, `INSERT INTO evaluation_spans(
			run_id, span_id, parent_span_id, attempt_number, agent_name, step_name,
			start_time, end_time, duration_ms, status, metadata_json
		) VALUES (?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, span_id) DO NOTHING`)
		if err != nil {
			return fmt.Errorf("prepare instrumentation write: %w", err)
		}
		defer statement.Close()
		for _, span := range spans {
			metadata, err := json.Marshal(span.Metadata)
			if err != nil {
				return fmt.Errorf("encode instrumentation metadata: %w", err)
			}
			_, err = statement.ExecContext(ctx, span.RunID, span.SpanID, span.ParentSpanID, span.Attempt,
				span.AgentName, span.StepName, timestamp(span.StartTime), timestamp(span.EndTime),
				span.DurationMS, span.Status, string(metadata))
			if err != nil {
				return fmt.Errorf("write instrumentation span: %w", err)
			}
		}
		return nil
	})
}

func (repo repository) InstrumentationSpans(ctx context.Context, runIDs []string) ([]observability.Span, error) {
	spans := make([]observability.Span, 0)
	if len(runIDs) == 0 {
		return spans, nil
	}
	args := make([]any, 0, len(runIDs))
	for _, id := range runIDs {
		args = append(args, id)
	}
	placeholders := strings.Repeat("?,", len(args)-1) + "?"
	rows, err := repo.tx.QueryContext(ctx, `SELECT run_id, span_id, COALESCE(parent_span_id, ''), attempt_number,
		COALESCE(agent_name, ''), step_name, start_time, end_time, duration_ms, status, metadata_json
		FROM evaluation_spans WHERE run_id IN (`+placeholders+`)
		ORDER BY run_id, attempt_number, start_time, span_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("query instrumentation spans: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		span, err := scanSpan(rows)
		if err != nil {
			return nil, err
		}
		spans = append(spans, span)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read instrumentation spans: %w", err)
	}
	return spans, nil
}

func scanSpan(row scanner) (observability.Span, error) {
	var span observability.Span
	var start, end scanTime
	var metadata []byte
	if err := row.Scan(&span.RunID, &span.SpanID, &span.ParentSpanID, &span.Attempt,
		&span.AgentName, &span.StepName, &start, &end, &span.DurationMS, &span.Status, &metadata); err != nil {
		return observability.Span{}, fmt.Errorf("scan instrumentation span: %w", err)
	}
	if err := json.Unmarshal(metadata, &span.Metadata); err != nil {
		return observability.Span{}, fmt.Errorf("decode instrumentation metadata: %w", err)
	}
	span.StartTime, span.EndTime = start.value, end.value
	return span, nil
}
