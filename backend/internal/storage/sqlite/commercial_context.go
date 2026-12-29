package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/observability"
)

func (db *DB) ReadCommercial(ctx context.Context, from, until time.Time) (evaluation.CommercialSnapshot, error) {
	var inputs evaluation.CommercialSnapshot
	err := db.readTx(ctx, func(repo repository) error {
		var err error
		inputs, err = repo.commercialMetrics(ctx, from, until)
		if err != nil {
			return err
		}
		inputs.Baseline, err = repo.commercialBaseline(ctx)
		if err != nil {
			return err
		}
		memoryCtx, retrieval := observability.StartSpan(ctx, "memory_retrieval")
		inputs.Feedback, err = repo.recentLessons(memoryCtx)
		retrieval.EndError(err, observability.SpanMetadata{Operation: "recent_lessons"})
		if err != nil {
			return err
		}
		inputs.ApprovalBaskets, err = repo.approvalBaskets(ctx)
		return err
	})
	return inputs, err
}

func (repo repository) approvalBaskets(ctx context.Context) ([][]domain.ProcurementItem, error) {
	recent, err := repo.listActions(ctx, "WHERE status = 'AWAITING_APPROVAL' ORDER BY created_at DESC, id LIMIT 20")
	if err != nil {
		return nil, err
	}
	baskets := make([][]domain.ProcurementItem, 0, len(recent))
	for _, action := range recent {
		var proposal domain.ProcurementProposal
		if err := json.Unmarshal(action.Proposed, &proposal); err != nil {
			return nil, fmt.Errorf("decode pending approval basket: %w", err)
		}
		baskets = append(baskets, proposal.Items)
	}
	return baskets, nil
}

func (db *DB) ReadExecution(ctx context.Context) (evaluation.ExecutionSnapshot, error) {
	var fresh evaluation.ExecutionSnapshot
	err := db.readTx(ctx, func(repo repository) error {
		var err error
		fresh.Slots, err = repo.Slots(ctx)
		if err != nil {
			return err
		}
		fresh.Pending, err = repo.PendingQty(ctx)
		if err != nil {
			return err
		}
		fresh.BasketKeys, err = repo.PendingBasketKeys(ctx)
		return err
	})
	return fresh, err
}

func (repo repository) commercialMetrics(ctx context.Context, from, until time.Time) (evaluation.CommercialSnapshot, error) {
	var result evaluation.CommercialSnapshot
	var err error
	result.Slots, err = repo.Slots(ctx)
	if err != nil {
		return result, err
	}
	result.PendingBySKU, err = repo.PendingQty(ctx)
	if err != nil {
		return result, err
	}
	result.Sales, err = repo.saleObservations(ctx, from, until)
	if err != nil {
		return result, err
	}
	result.InflowBySKU, err = repo.deliveredUnits(ctx, from, until)
	if err != nil {
		return result, err
	}
	result.Profit, err = repo.Profit(ctx)
	return result, err
}

func (repo repository) saleObservations(ctx context.Context, from, until time.Time) ([]evaluation.SaleObservation, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT sku_id, price_minor, cost_price_minor, discount_bps,
		dispense_status = 'COMPLETED', COUNT(*) FROM purchases
		WHERE updated_at > ? AND updated_at <= ? AND dispense_status IN ('COMPLETED', 'FAILED')
		GROUP BY sku_id, price_minor, cost_price_minor, discount_bps, dispense_status
		ORDER BY sku_id, price_minor, cost_price_minor, discount_bps, dispense_status`, timestamp(from), timestamp(until))
	if err != nil {
		return nil, fmt.Errorf("query sales observations: %w", err)
	}
	defer rows.Close()
	var sales []evaluation.SaleObservation
	for rows.Next() {
		var sale evaluation.SaleObservation
		if err := rows.Scan(&sale.SKUID, &sale.PriceMinor, &sale.CostMinor, &sale.DiscountBPS, &sale.Dispensed, &sale.Units); err != nil {
			return nil, fmt.Errorf("scan sales observations: %w", err)
		}
		sales = append(sales, sale)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read sales observations: %w", err)
	}
	return sales, nil
}

func (repo repository) deliveredUnits(ctx context.Context, from, until time.Time) (map[string]int64, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT items.sku_id, SUM(items.qty) FROM purchase_order_items items
		JOIN purchase_orders orders ON orders.id = items.order_id
		WHERE orders.status = 'delivered' AND orders.delivered_at > ? AND orders.delivered_at <= ?
		GROUP BY items.sku_id`, timestamp(from), timestamp(until))
	if err != nil {
		return nil, fmt.Errorf("query delivered units: %w", err)
	}
	defer rows.Close()
	counts := make(map[string]int64)
	for rows.Next() {
		var sku string
		var units int64
		if err := rows.Scan(&sku, &units); err != nil {
			return nil, fmt.Errorf("scan delivered units: %w", err)
		}
		counts[sku] = units
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read delivered units: %w", err)
	}
	return counts, nil
}

func (repo repository) commercialBaseline(ctx context.Context) (domain.EvaluationState, error) {
	var state domain.EvaluationState
	var snapshot []byte
	var evaluated scanTime
	err := repo.tx.QueryRowContext(ctx, `SELECT evaluation_type, scope_id, input_fingerprint, policy_version,
		provider_mode, last_run_id, evaluated_at, snapshot_json FROM evaluation_state
		WHERE evaluation_type = 'commercial' AND scope_id = 'machine'`).Scan(
		&state.EvaluationType, &state.ScopeID, &state.InputFingerprint, &state.PolicyVersion, &state.ProviderMode,
		&state.LastRunID, &evaluated, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("read last evaluated snapshot: %w", err)
	}
	state.EvaluatedAt, state.SnapshotJSON = evaluated.value, snapshot
	return state, nil
}
