package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"vending/internal/domain"
)

const actionColumns = `id, run_id, COALESCE(sku_id, ''), kind, status, previous_json, proposed_json,
	validation_json, estimated_profit_minor, COALESCE(order_id, ''), attempt_number, created_at, updated_at,
	COALESCE(decision_key, ''), COALESCE(decision_hash, '')`

func scanAction(row scanner) (domain.EvaluationAction, error) {
	var action domain.EvaluationAction
	var estimate sql.NullInt64
	var created, updated scanTime
	var previous, proposed, validation []byte
	err := row.Scan(&action.ID, &action.RunID, &action.SKUID, &action.Kind, &action.Status, &previous,
		&proposed, &validation, &estimate, &action.OrderID, &action.Attempt, &created, &updated,
		&action.DecisionKey, &action.DecisionHash)
	if err != nil {
		return action, err
	}
	if estimate.Valid {
		action.EstimatedProfitMinor = &estimate.Int64
	}
	action.Previous, action.Proposed, action.Validation = previous, proposed, validation
	action.CreatedAt, action.UpdatedAt = created.value, updated.value
	return action, nil
}

func (repo repository) Action(ctx context.Context, id string) (domain.EvaluationAction, error) {
	action, err := scanAction(repo.tx.QueryRowContext(ctx,
		"SELECT "+actionColumns+" FROM evaluation_actions WHERE id = ?", id))
	if err != nil {
		return action, lookupError("read evaluation action", err)
	}
	return action, nil
}

func (repo repository) ActionByDecisionKey(ctx context.Context, key string) (domain.EvaluationAction, error) {
	action, err := scanAction(repo.tx.QueryRowContext(ctx,
		"SELECT "+actionColumns+" FROM evaluation_actions WHERE decision_key = ?", key))
	if err != nil {
		return action, lookupError("read approval decision by idempotency key", err)
	}
	return action, nil
}

func (repo repository) PendingActions(ctx context.Context) ([]domain.EvaluationAction, error) {
	return repo.listActions(ctx, "WHERE status = 'AWAITING_APPROVAL' ORDER BY created_at, id")
}

func (repo repository) ActionsForRun(ctx context.Context, runID string) ([]domain.EvaluationAction, error) {
	return repo.listActions(ctx, "WHERE run_id = ? ORDER BY attempt_number, created_at, id", runID)
}

func (repo repository) listActions(ctx context.Context, filter string, args ...any) ([]domain.EvaluationAction, error) {
	rows, err := repo.tx.QueryContext(ctx, "SELECT "+actionColumns+" FROM evaluation_actions "+filter, args...)
	if err != nil {
		return nil, fmt.Errorf("list evaluation actions: %w", err)
	}
	defer rows.Close()
	actions := []domain.EvaluationAction{}
	for rows.Next() {
		action, err := scanAction(rows)
		if err != nil {
			return nil, fmt.Errorf("scan evaluation action: %w", err)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read evaluation actions: %w", err)
	}
	return actions, nil
}

func (repo repository) PendingBasket(ctx context.Context, key string) (bool, error) {
	var found bool
	err := repo.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM evaluation_actions
		WHERE status = 'AWAITING_APPROVAL' AND basket_key = ?)`, key).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("read pending procurement basket: %w", err)
	}
	return found, nil
}

func (repo repository) PendingBasketKeys(ctx context.Context) ([]string, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT basket_key FROM evaluation_actions
		WHERE status = 'AWAITING_APPROVAL' ORDER BY basket_key`)
	if err != nil {
		return nil, fmt.Errorf("query pending procurement baskets: %w", err)
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan pending procurement basket: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read pending procurement baskets: %w", err)
	}
	return keys, nil
}

func (repo repository) SaveActionDecision(ctx context.Context, action domain.EvaluationAction) error {
	change, err := repo.tx.ExecContext(ctx, `UPDATE evaluation_actions SET status = ?, validation_json = ?,
		order_id = NULLIF(?, ''), decision_key = ?, decision_hash = ?, updated_at = ?
		WHERE id = ? AND status = 'AWAITING_APPROVAL'`, action.Status, jsonText(action.Validation),
		action.OrderID, action.DecisionKey, action.DecisionHash, timestamp(action.UpdatedAt), action.ID)
	if err != nil {
		return fmt.Errorf("save procurement decision: %w", err)
	}
	changed, err := affected(change)
	if err != nil {
		return err
	}
	if !changed {
		return domain.NewError("approval_decided", "The procurement proposal has already been decided")
	}
	return nil
}

func (repo repository) finishCommercial(ctx context.Context, runID string, attempt int, now time.Time,
	actions []domain.EvaluationAction, pricing []domain.PricingChange) error {
	for _, change := range pricing {
		if err := repo.applyPricing(ctx, runID, now, change); err != nil {
			return err
		}
	}
	for idx, action := range actions {
		action.RunID, action.Attempt = runID, attempt
		if action.ID == "" {
			action.ID = fmt.Sprintf("%s:%d:action:%d", runID, attempt, idx+1)
		}
		action.CreatedAt, action.UpdatedAt = now, now
		if err := repo.insertAction(ctx, action); err != nil {
			return err
		}
	}
	return nil
}

func (repo repository) insertAction(ctx context.Context, action domain.EvaluationAction) error {
	var basketKey string
	if action.Status == domain.ActionAwaitingApproval {
		var proposal domain.ProcurementProposal
		if err := json.Unmarshal(action.Proposed, &proposal); err != nil {
			return fmt.Errorf("decode procurement action: %w", err)
		}
		var err error
		basketKey, err = domain.BasketKey(proposal.Items)
		if err != nil {
			return err
		}
		exists, err := repo.PendingBasket(ctx, basketKey)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("matching procurement action is already awaiting approval: %w", domain.ErrCommercialStateChanged)
		}
	}
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO evaluation_actions
		(id, run_id, sku_id, kind, status, previous_json, proposed_json, validation_json,
		estimated_profit_minor, basket_key, order_id, attempt_number, created_at, updated_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?)`,
		action.ID, action.RunID, action.SKUID, action.Kind, action.Status, jsonText(action.Previous),
		string(action.Proposed), jsonText(action.Validation), action.EstimatedProfitMinor, basketKey,
		action.OrderID, action.Attempt, timestamp(action.CreatedAt), timestamp(action.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert evaluation action: %w", err)
	}
	return nil
}

func (repo repository) applyPricing(ctx context.Context, runID string, now time.Time, pricing domain.PricingChange) error {
	const sellable = `FROM slot_batches WHERE slot_id = slots.id AND qty > reserved_qty AND expires_at > ?`
	eligible := ` WHERE sku_id = ? AND version = ? AND enabled = 1 AND health = 'healthy'
		AND EXISTS (SELECT 1 ` + sellable + `)
		AND (? IS NULL OR MIN(sku_price_minor, (SELECT MIN(mrp_minor) ` + sellable + `)) = ?)
		AND (? IS NULL OR CASE WHEN promotion_ends_at > ? THEN discount_bps ELSE 0 END = ?)`
	matches := `sku_price_minor = ? AND discount_bps = ? AND promotion_ends_at IS ?`
	price, discount, end := pricing.SellingPriceMinor, pricing.DiscountBPS, timestampOrNull(pricing.PromotionEndsAt)
	observed := timestamp(now)
	validated := []any{pricing.SKUID, pricing.SlotVersion, observed, pricing.ExpectedBaseMinor, observed, pricing.ExpectedBaseMinor,
		pricing.ExpectedDiscountBPS, observed, pricing.ExpectedDiscountBPS, price, discount, end}
	change, err := repo.tx.ExecContext(ctx, `UPDATE slots SET sku_price_minor = ?, discount_bps = ?,
		promotion_ends_at = ?, pricing_run_id = ?, version = version + 1, updated_at = ?`+
		eligible+" AND NOT ("+matches+")", append([]any{price, discount, end, runID, observed}, validated...)...)
	if err != nil {
		return fmt.Errorf("apply combined pricing: %w", err)
	}
	changed, err := affected(change)
	if changed || err != nil {
		return err
	}
	var unchanged bool
	err = repo.tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM slots"+eligible+" AND "+matches+")",
		validated...).Scan(&unchanged)
	if err != nil {
		return fmt.Errorf("verify unchanged pricing strategy: %w", err)
	}
	if !unchanged {
		return fmt.Errorf("verify pricing inputs for %s: %w", pricing.SKUID, domain.ErrCommercialStateChanged)
	}
	return nil
}
