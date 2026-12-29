package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"vending/internal/evaluation"
)

func (db *DB) ReadFeedback(ctx context.Context, from, until time.Time) (evaluation.FeedbackSnapshot, error) {
	var snapshot evaluation.FeedbackSnapshot
	err := db.readTx(ctx, func(repo repository) error {
		var err error
		snapshot.Metrics, err = repo.commercialMetrics(ctx, from, until)
		if err != nil {
			return err
		}
		snapshot.Sources, err = repo.feedbackSources(ctx, from, until)
		if err != nil {
			return err
		}
		snapshot.Actions, err = repo.listActions(ctx, `WHERE updated_at > ? AND updated_at <= ?
			ORDER BY updated_at DESC, id LIMIT 100`, timestamp(from), timestamp(until))
		if err != nil {
			return err
		}
		snapshot.AttributedSales, err = repo.feedbackAttributedSales(ctx, from, until)
		return err
	})
	return snapshot, err
}

func (repo repository) feedbackSources(ctx context.Context, from, until time.Time) ([]evaluation.FeedbackSource, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT id, trigger_type, status, created_at, error_json
		FROM evaluation_runs WHERE trigger_type <> 'feedback' AND status IN ('completed', 'failed')
		AND updated_at > ? AND updated_at <= ? ORDER BY updated_at DESC, id LIMIT 100`,
		timestamp(from), timestamp(until))
	if err != nil {
		return nil, fmt.Errorf("query feedback source evaluations: %w", err)
	}
	defer rows.Close()
	sources := []evaluation.FeedbackSource{}
	for rows.Next() {
		var source evaluation.FeedbackSource
		var created scanTime
		var errorJSON []byte
		if err := rows.Scan(&source.ID, &source.TriggerType, &source.Status, &created, &errorJSON); err != nil {
			return nil, fmt.Errorf("scan feedback source evaluation: %w", err)
		}
		source.CreatedAt, source.ErrorJSON = created.value, errorJSON
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read feedback source evaluations: %w", err)
	}
	return sources, nil
}

func (repo repository) feedbackAttributedSales(ctx context.Context, from, until time.Time) ([]evaluation.FeedbackAttributedSale, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT pricing_run_id, sku_id, COUNT(*), SUM(charged_minor), SUM(cost_price_minor)
		FROM purchases WHERE dispense_status = 'COMPLETED' AND pricing_run_id IS NOT NULL
		AND updated_at > ? AND updated_at <= ?
		GROUP BY pricing_run_id, sku_id ORDER BY MAX(updated_at) DESC, pricing_run_id, sku_id LIMIT 100`,
		timestamp(from), timestamp(until))
	if err != nil {
		return nil, fmt.Errorf("query feedback attributed sales: %w", err)
	}
	defer rows.Close()
	sales := []evaluation.FeedbackAttributedSale{}
	for rows.Next() {
		var sale evaluation.FeedbackAttributedSale
		if err := rows.Scan(&sale.RunID, &sale.SKUID, &sale.Units, &sale.RevenueMinor, &sale.CostMinor); err != nil {
			return nil, fmt.Errorf("scan feedback attributed sale: %w", err)
		}
		sales = append(sales, sale)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read feedback attributed sales: %w", err)
	}
	return sales, nil
}

func (repo repository) recentLessons(ctx context.Context) ([]evaluation.FeedbackLesson, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT scope_id, lesson, supporting_metrics_json, source_run_ids_json
		FROM (SELECT id, scope_id, lesson, supporting_metrics_json, source_run_ids_json, created_at,
			ROW_NUMBER() OVER (PARTITION BY scope_id ORDER BY created_at DESC, id DESC) AS scope_rank
			FROM evaluation_feedback)
		WHERE scope_rank <= 2 ORDER BY created_at DESC, id DESC LIMIT 12`)
	if err != nil {
		return nil, fmt.Errorf("query recent feedback lessons: %w", err)
	}
	defer rows.Close()
	lessons := []evaluation.FeedbackLesson{}
	for rows.Next() {
		var scope string
		var lesson evaluation.FeedbackLesson
		var metrics, sources []byte
		if err := rows.Scan(&scope, &lesson.Text, &metrics, &sources); err != nil {
			return nil, fmt.Errorf("scan feedback lesson: %w", err)
		}
		if scope != "machine" {
			lesson.SKUID = scope
		}
		lesson.Metrics = metrics
		if err := json.Unmarshal(sources, &lesson.SourceIDs); err != nil {
			return nil, fmt.Errorf("decode feedback lesson provenance: %w", err)
		}
		lessons = append(lessons, lesson)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read feedback lessons: %w", err)
	}
	return lessons, nil
}

func (repo repository) saveLessons(ctx context.Context, runID string, now time.Time, lessons []evaluation.FeedbackLesson) error {
	for _, lesson := range lessons {
		scope := lesson.SKUID
		if scope == "" {
			scope = "machine"
		}
		sourceIDs, err := json.Marshal(append([]string{}, lesson.SourceIDs...))
		if err != nil {
			return fmt.Errorf("encode feedback lesson provenance: %w", err)
		}
		if !json.Valid(lesson.Metrics) {
			return fmt.Errorf("feedback lesson for scope %s lacks valid supporting metrics", scope)
		}
		_, err = repo.tx.ExecContext(ctx, `INSERT INTO evaluation_feedback
			(id, run_id, scope_id, lesson, supporting_metrics_json, source_run_ids_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, runID+":"+scope, runID, scope, lesson.Text,
			string(lesson.Metrics), string(sourceIDs), timestamp(now))
		if err != nil {
			return fmt.Errorf("save feedback lesson: %w", err)
		}
	}
	return nil
}
