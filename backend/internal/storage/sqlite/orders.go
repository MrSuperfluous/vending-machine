package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"vending/internal/domain"
)

const orderColumns = `id, status, merchandise_total_minor, delivery_fee_minor, total_minor,
	accepted_quote_json, expected_delivery_at, delivered_at, idempotency_key, request_hash, response_json,
	delivery_idempotency_key, delivery_request_hash, delivery_response_json, created_at, updated_at`

func (repo repository) PendingOrderResponses(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT response_json FROM purchase_orders
		WHERE status = 'accepted' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("query accepted orders: %w", err)
	}
	defer rows.Close()
	responses := []json.RawMessage{}
	for rows.Next() {
		var response []byte
		if err := rows.Scan(&response); err != nil {
			return nil, fmt.Errorf("scan accepted order: %w", err)
		}
		responses = append(responses, response)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read accepted orders: %w", err)
	}
	return responses, nil
}

func (repo repository) Order(ctx context.Context, id string) (domain.Order, error) {
	return repo.readOrder(ctx, "id", id)
}

func (repo repository) OrderByKey(ctx context.Context, key string) (domain.Order, error) {
	return repo.readOrder(ctx, "idempotency_key", key)
}

func (repo repository) DeliveryByKey(ctx context.Context, key string) (domain.Order, error) {
	return repo.readOrder(ctx, "delivery_idempotency_key", key)
}

func (repo repository) readOrder(ctx context.Context, column, value string) (domain.Order, error) {
	var order domain.Order
	var quote, response string
	var deliveryKey, deliveryHash, deliveryResponse sql.NullString
	var expected, delivered, created, updated scanTime
	err := repo.tx.QueryRowContext(ctx,
		"SELECT "+orderColumns+" FROM purchase_orders WHERE "+column+" = ?", value).Scan(
		&order.ID, &order.Status, &order.MerchandiseTotalMinor, &order.DeliveryFeeMinor, &order.TotalMinor,
		&quote, &expected, &delivered, &order.IdempotencyKey, &order.RequestHash, &response,
		&deliveryKey, &deliveryHash, &deliveryResponse, &created, &updated)
	if err != nil {
		return domain.Order{}, lookupError("read purchase order", err)
	}
	order.AcceptedQuoteJSON, order.ResponseJSON = []byte(quote), []byte(response)
	order.DeliveryIdempotencyKey, order.DeliveryRequestHash = deliveryKey.String, deliveryHash.String
	if deliveryResponse.Valid {
		order.DeliveryResponseJSON = []byte(deliveryResponse.String)
	}
	order.ExpectedDeliveryAt, order.DeliveredAt = expected.value, delivered.pointer()
	order.CreatedAt, order.UpdatedAt = created.value, updated.value
	order.Items, err = repo.orderItems(ctx, order.ID)
	if err != nil {
		return domain.Order{}, err
	}
	return order, nil
}

func (repo repository) orderItems(ctx context.Context, orderID string) ([]domain.OrderItem, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT id, order_id, sku_id, qty, unit_cost_minor,
		allocated_delivery_fee_minor, received_expiry FROM purchase_order_items
		WHERE order_id = ? ORDER BY sku_id`, orderID)
	if err != nil {
		return nil, fmt.Errorf("list order items: %w", err)
	}
	defer rows.Close()
	items := make([]domain.OrderItem, 0)
	for rows.Next() {
		var item domain.OrderItem
		var expiry scanTime
		if err := rows.Scan(&item.ID, &item.OrderID, &item.SKUID, &item.Qty, &item.UnitCostMinor,
			&item.AllocatedDeliveryFeeMinor, &expiry); err != nil {
			return nil, fmt.Errorf("scan order item: %w", err)
		}
		item.ReceivedExpiry = expiry.pointer()
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read order items: %w", err)
	}
	return items, nil
}

func (repo repository) SaveOrder(ctx context.Context, order domain.Order) error {
	_, err := repo.tx.ExecContext(ctx, `INSERT INTO purchase_orders(`+orderColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, NULL, NULL, NULL, ?, ?)`,
		order.ID, order.Status, order.MerchandiseTotalMinor, order.DeliveryFeeMinor, order.TotalMinor,
		string(order.AcceptedQuoteJSON), timestamp(order.ExpectedDeliveryAt), order.IdempotencyKey,
		order.RequestHash, string(order.ResponseJSON), timestamp(order.CreatedAt), timestamp(order.UpdatedAt))
	if err != nil {
		return fmt.Errorf("save purchase order: %w", err)
	}
	for _, item := range order.Items {
		_, err := repo.tx.ExecContext(ctx, `INSERT INTO purchase_order_items
			(id, order_id, sku_id, qty, unit_cost_minor, allocated_delivery_fee_minor)
			VALUES (?, ?, ?, ?, ?, ?)`,
			item.ID, order.ID, item.SKUID, item.Qty, item.UnitCostMinor, item.AllocatedDeliveryFeeMinor)
		if err != nil {
			return fmt.Errorf("save purchase order item: %w", err)
		}
	}
	return nil
}

func (repo repository) SaveDelivery(ctx context.Context, order domain.Order) error {
	_, err := repo.tx.ExecContext(ctx, `UPDATE purchase_orders SET status = ?, delivered_at = ?,
		delivery_idempotency_key = ?, delivery_request_hash = ?, delivery_response_json = ?, updated_at = ?
		WHERE id = ?`,
		order.Status, timestampOrNull(order.DeliveredAt), order.DeliveryIdempotencyKey, order.DeliveryRequestHash,
		string(order.DeliveryResponseJSON), timestamp(order.UpdatedAt), order.ID)
	if err != nil {
		return fmt.Errorf("save delivery: %w", err)
	}
	for _, item := range order.Items {
		_, err := repo.tx.ExecContext(ctx, `UPDATE purchase_order_items SET received_expiry = ?
			WHERE id = ? AND order_id = ?`, timestampOrNull(item.ReceivedExpiry), item.ID, order.ID)
		if err != nil {
			return fmt.Errorf("save received expiry: %w", err)
		}
	}
	return nil
}

func (repo repository) PendingQty(ctx context.Context) (map[string]int64, error) {
	rows, err := repo.tx.QueryContext(ctx, `SELECT i.sku_id, SUM(i.qty) FROM purchase_order_items i
		JOIN purchase_orders o ON o.id = i.order_id WHERE o.status = 'accepted' GROUP BY i.sku_id`)
	if err != nil {
		return nil, fmt.Errorf("query pending supply: %w", err)
	}
	defer rows.Close()
	pending := make(map[string]int64)
	for rows.Next() {
		var sku string
		var qty int64
		if err := rows.Scan(&sku, &qty); err != nil {
			return nil, fmt.Errorf("scan pending supply: %w", err)
		}
		pending[sku] = qty
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read pending supply: %w", err)
	}
	return pending, nil
}
