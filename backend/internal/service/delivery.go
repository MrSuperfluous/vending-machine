package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"vending/internal/domain"
)

const MockShelfLifeHours = 30 * 24

type DeliveryRequestItem struct {
	OrderItemID string    `json:"order_item_id"`
	Qty         int64     `json:"qty"`
	ExpiresAt   time.Time `json:"expires_at"`
	MRPMinor    *int64    `json:"mrp_minor,omitempty"`
}

type DeliveryRequest struct {
	Items []DeliveryRequestItem `json:"items"`
}

func (s *Service) ReceiveDelivery(ctx context.Context, id, key string, request DeliveryRequest) (OrderView, error) {
	var result OrderView
	if err := validateKey(key); err != nil {
		return result, err
	}
	items, err := canonicalDeliveryItems(request.Items)
	if err != nil {
		return result, err
	}
	hash, err := hashRequest(struct {
		OrderID string                `json:"order_id"`
		Items   []DeliveryRequestItem `json:"items"`
	}{id, items})
	if err != nil {
		return result, err
	}
	return s.receiveDelivery(ctx, id, key, hash, items, false)
}

func (s *Service) MockDelivery(ctx context.Context, id, key string) (OrderView, error) {
	var result OrderView
	if err := validateKey(key); err != nil {
		return result, err
	}
	hash, err := hashRequest(struct {
		OrderID string `json:"order_id"`
		Mode    string `json:"mode"`
	}{id, "mock"})
	if err != nil {
		return result, err
	}
	return s.receiveDelivery(ctx, id, key, hash, nil, true)
}

func (s *Service) receiveDelivery(ctx context.Context, id, key, hash string, items []DeliveryRequestItem, mock bool) (OrderView, error) {
	var result OrderView
	started := time.Now()
	queued := false
	err := s.store.Write(ctx, func(tx Repository) error {
		previous, err := tx.DeliveryByKey(ctx, key)
		switch {
		case err == nil:
			result, err = replay[OrderView](previous.DeliveryRequestHash, hash, previous.DeliveryResponseJSON)
			return err
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read delivery by key: %w", err)
		}
		result, err = s.commitDelivery(ctx, tx, id, key, hash, items, mock)
		queued = err == nil
		return err
	})
	if err == nil && queued {
		s.evaluationPublished(ctx, "delivery", result.ID, result.DeliveryRunID, started)
	}
	return result, err
}

func canonicalDeliveryItems(items []DeliveryRequestItem) ([]DeliveryRequestItem, error) {
	if len(items) == 0 || len(items) > 5 {
		return nil, domain.NewError("invalid_request", "A delivery must contain one to five distinct order items")
	}
	canonical := append([]DeliveryRequestItem(nil), items...)
	sort.Slice(canonical, func(i, j int) bool { return canonical[i].OrderItemID < canonical[j].OrderItemID })
	for index, item := range canonical {
		if item.OrderItemID == "" || item.Qty <= 0 || item.ExpiresAt.IsZero() {
			return nil, domain.NewError("invalid_request", "Every delivery item requires order_item_id, a positive qty and expires_at")
		}
		if item.MRPMinor != nil && *item.MRPMinor <= 0 {
			return nil, domain.NewError("invalid_request", "Printed MRP must be positive when supplied")
		}
		if index > 0 && canonical[index-1].OrderItemID == item.OrderItemID {
			return nil, domain.NewError("invalid_request", "A delivery may include each order item once")
		}
		canonical[index].ExpiresAt = item.ExpiresAt.UTC()
	}
	return canonical, nil
}

func (s *Service) commitDelivery(ctx context.Context, tx Repository, id, key, hash string, items []DeliveryRequestItem, mock bool) (OrderView, error) {
	var result OrderView
	order, err := tx.Order(ctx, id)
	if err != nil {
		return result, fmt.Errorf("read order for delivery: %w", err)
	}
	if order.Status == domain.OrderDelivered {
		return result, domain.NewError("already_delivered", "This order has already been delivered")
	}
	original, err := replay[OrderView](order.RequestHash, order.RequestHash, order.ResponseJSON)
	if err != nil {
		return result, err
	}
	now := s.now().UTC()
	slots, err := slotsBySKU(ctx, tx)
	if err != nil {
		return result, err
	}
	if mock {
		items = mockDeliveryItems(order.Items, now)
	}
	skuIDs, err := s.receiveStock(ctx, tx, &order, items, slots, now)
	if err != nil {
		return result, err
	}
	order.Status = domain.OrderDelivered
	order.DeliveredAt = &now
	order.UpdatedAt = now
	order.DeliveryIdempotencyKey = key
	order.DeliveryRequestHash = hash

	runID, err := s.queueRun(ctx, tx, "delivery", order.ID, triggerPayload{OrderID: order.ID, SKUIDs: skuIDs}, now)
	if err != nil {
		return result, err
	}
	result = orderView(order, original.RunID, runID)
	order.DeliveryResponseJSON, err = json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode delivery response: %w", err)
	}
	if err := tx.SaveDelivery(ctx, order); err != nil {
		return result, fmt.Errorf("save delivery: %w", err)
	}
	return result, nil
}

func mockDeliveryItems(ordered []domain.OrderItem, now time.Time) []DeliveryRequestItem {
	items := make([]DeliveryRequestItem, 0, len(ordered))
	expiry := now.Add(MockShelfLifeHours * time.Hour)
	for _, item := range ordered {
		items = append(items, DeliveryRequestItem{OrderItemID: item.ID, Qty: item.Qty, ExpiresAt: expiry})
	}
	return items
}

func (s *Service) receiveStock(ctx context.Context, tx Repository, order *domain.Order, items []DeliveryRequestItem, slots map[string]domain.Slot, now time.Time) ([]string, error) {
	if len(items) != len(order.Items) {
		return nil, domain.NewError("incomplete_delivery", "The delivery must include every ordered item in full")
	}
	pending, err := tx.PendingQty(ctx)
	if err != nil {
		return nil, fmt.Errorf("read pending supply for delivery: %w", err)
	}

	receivedByID := make(map[string]DeliveryRequestItem, len(items))
	for _, item := range items {
		receivedByID[item.OrderItemID] = item
	}
	skuIDs := make([]string, 0, len(items))
	for index, ordered := range order.Items {
		received, ok := receivedByID[ordered.ID]
		if !ok || received.Qty != ordered.Qty {
			return nil, domain.NewError("incomplete_delivery", "The delivery must include every ordered item in full")
		}
		slot, ok := slots[ordered.SKUID]
		if !ok {
			return nil, fmt.Errorf("ordered SKU has no slot")
		}
		if pending[ordered.SKUID] < ordered.Qty || pending[ordered.SKUID] > slot.Capacity-slot.Qty {
			return nil, domain.NewError("capacity_exceeded", "The delivery exceeds slot capacity with pending supply")
		}
		if err := s.receiveBatch(ctx, tx, slot, ordered, received, now); err != nil {
			return nil, err
		}
		order.Items[index].ReceivedExpiry = &received.ExpiresAt
		skuIDs = append(skuIDs, slot.SKUID)
	}
	sort.Strings(skuIDs)
	return skuIDs, nil
}

func (s *Service) receiveBatch(ctx context.Context, tx Repository, slot domain.Slot, ordered domain.OrderItem, received DeliveryRequestItem, now time.Time) error {
	if !received.ExpiresAt.After(now) {
		return domain.NewError("invalid_delivery_expiry", "Delivered stock must have a future expiry")
	}
	mrp := slot.MRPMinor
	if received.MRPMinor != nil {
		mrp = *received.MRPMinor
	}
	batch := domain.Batch{
		ID: s.newID(), SlotID: slot.ID, ReceivedOrderItemID: ordered.ID, Qty: ordered.Qty,
		MRPMinor: mrp, CostPriceMinor: ordered.UnitCostMinor, ExpiresAt: received.ExpiresAt,
	}
	if err := tx.InsertBatch(ctx, batch); err != nil {
		return fmt.Errorf("insert delivered batch: %w", err)
	}
	slot.CostPriceMinor = ordered.UnitCostMinor
	slot.Version++
	slot.UpdatedAt = now
	if err := tx.UpdateSlot(ctx, slot); err != nil {
		return fmt.Errorf("update delivered slot: %w", err)
	}
	return nil
}
