package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"

	"vending/internal/domain"
)

type OrderRequestItem = domain.ProcurementItem

type OrderRequest struct {
	Items []OrderRequestItem `json:"items"`
}

type OrderItemView struct {
	ID                        string     `json:"id"`
	SKUID                     string     `json:"sku_id"`
	Qty                       int64      `json:"qty"`
	UnitCostMinor             int64      `json:"unit_cost_minor"`
	AllocatedDeliveryFeeMinor int64      `json:"allocated_delivery_fee_minor"`
	ReceivedExpiry            *time.Time `json:"received_expiry,omitempty"`
}

type OrderView struct {
	ID                    string             `json:"id"`
	Status                domain.OrderStatus `json:"status"`
	Items                 []OrderItemView    `json:"items"`
	MerchandiseTotalMinor int64              `json:"merchandise_total_minor"`
	DeliveryFeeMinor      int64              `json:"delivery_fee_minor"`
	TotalMinor            int64              `json:"total_minor"`
	AcceptedQuote         json.RawMessage    `json:"accepted_quote"`
	ExpectedDeliveryAt    time.Time          `json:"expected_delivery_at"`
	DeliveredAt           *time.Time         `json:"delivered_at,omitempty"`
	RunID                 string             `json:"run_id"`
	DeliveryRunID         string             `json:"delivery_run_id,omitempty"`
	CreatedAt             time.Time          `json:"created_at"`
}

type PendingOrders struct {
	Orders []OrderView `json:"orders"`
}

func (s *Service) PendingOrders(ctx context.Context) (PendingOrders, error) {
	result := PendingOrders{Orders: []OrderView{}}
	err := s.store.Read(ctx, func(tx Repository) error {
		responses, err := tx.PendingOrderResponses(ctx)
		if err != nil {
			return err
		}
		for _, response := range responses {
			var order OrderView
			if err := json.Unmarshal(response, &order); err != nil {
				return fmt.Errorf("decode accepted order: %w", err)
			}
			result.Orders = append(result.Orders, order)
		}
		return nil
	})
	return result, err
}

func (s *Service) PlaceOrder(ctx context.Context, key string, request OrderRequest) (OrderView, error) {
	var result OrderView
	if err := validateKey(key); err != nil {
		return result, err
	}
	items, err := canonicalOrderItems(request.Items)
	if err != nil {
		return result, err
	}
	hash, err := hashRequest(OrderRequest{Items: items})
	if err != nil {
		return result, err
	}

	started := time.Now()
	queued := false
	err = s.store.Write(ctx, func(tx Repository) error {
		previous, err := tx.OrderByKey(ctx, key)
		switch {
		case err == nil:
			result, err = replay[OrderView](previous.RequestHash, hash, previous.ResponseJSON)
			return err
		case !errors.Is(err, domain.ErrNotFound):
			return fmt.Errorf("read purchase order by key: %w", err)
		}
		result, err = s.commitOrder(ctx, tx, key, hash, items)
		queued = err == nil
		return err
	})
	if err == nil && queued {
		s.evaluationPublished(ctx, "order_placed", result.ID, result.RunID, started)
	}
	return result, err
}

func canonicalOrderItems(items []OrderRequestItem) ([]OrderRequestItem, error) {
	if len(items) == 0 || len(items) > 5 {
		return nil, domain.NewError("invalid_request", "An order must contain one to five distinct SKUs")
	}
	canonical := append([]OrderRequestItem(nil), items...)
	sort.Slice(canonical, func(i, j int) bool { return canonical[i].SKUID < canonical[j].SKUID })
	for index, item := range canonical {
		if item.SKUID == "" || item.Qty <= 0 {
			return nil, domain.NewError("invalid_request", "Every order item requires sku_id and a positive qty")
		}
		if index > 0 && canonical[index-1].SKUID == item.SKUID {
			return nil, domain.NewError("invalid_request", "An order may include each SKU once")
		}
	}
	return canonical, nil
}

func (s *Service) commitOrder(ctx context.Context, tx Repository, key, hash string, items []OrderRequestItem) (OrderView, error) {
	var result OrderView
	now := s.now().UTC()
	basket, err := buildBasket(ctx, tx, items)
	if err != nil {
		return result, err
	}
	quote, err := s.supplier.Quote(ctx, basket, now)
	if err != nil {
		return result, fmt.Errorf("get mock supplier quote: %w", err)
	}
	if err := ValidateSupplierQuote(&quote, basket, now); err != nil {
		return result, fmt.Errorf("validate mock supplier quote: %w", err)
	}
	return s.commitQuotedOrder(ctx, tx, key, hash, quote, now)
}

func (s *Service) commitQuotedOrder(ctx context.Context, tx Repository, key, hash string, quote SupplierQuote, now time.Time) (OrderView, error) {
	var result OrderView
	quoteJSON, err := json.Marshal(quote)
	if err != nil {
		return result, fmt.Errorf("encode accepted quote: %w", err)
	}
	order := domain.Order{
		ID: s.newID(), Status: domain.OrderAccepted, MerchandiseTotalMinor: quote.MerchandiseTotalMinor,
		DeliveryFeeMinor: quote.DeliveryFeeMinor, TotalMinor: quote.TotalMinor, AcceptedQuoteJSON: quoteJSON,
		ExpectedDeliveryAt: quote.ExpectedDeliveryAt, IdempotencyKey: key, RequestHash: hash, CreatedAt: now, UpdatedAt: now,
	}
	skuIDs := make([]string, 0, len(quote.Items))
	allocations := allocateFreight(quote.Items, quote.MerchandiseTotalMinor, quote.DeliveryFeeMinor)
	for index, item := range quote.Items {
		skuIDs = append(skuIDs, item.SKUID)
		order.Items = append(order.Items, domain.OrderItem{
			ID: s.newID(), OrderID: order.ID, SKUID: item.SKUID, Qty: item.Qty,
			UnitCostMinor: item.UnitCostMinor, AllocatedDeliveryFeeMinor: allocations[index],
		})
	}
	runID, err := s.queueRun(ctx, tx, "order_placed", order.ID, triggerPayload{OrderID: order.ID, SKUIDs: skuIDs}, now)
	if err != nil {
		return result, err
	}
	result = orderView(order, runID, "")
	order.ResponseJSON, err = json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode order response: %w", err)
	}
	if err := tx.SaveOrder(ctx, order); err != nil {
		return result, fmt.Errorf("save order: %w", err)
	}
	return result, nil
}

func buildBasket(ctx context.Context, tx Repository, items []OrderRequestItem) ([]QuoteRequestItem, error) {
	slots, err := slotsBySKU(ctx, tx)
	if err != nil {
		return nil, err
	}
	pending, err := tx.PendingQty(ctx)
	if err != nil {
		return nil, fmt.Errorf("read pending supply: %w", err)
	}
	return supplierBasket(items, slots, pending)
}

func supplierBasket(items []OrderRequestItem, slots map[string]domain.Slot, pending map[string]int64) ([]QuoteRequestItem, error) {
	basket := make([]QuoteRequestItem, 0, len(items))
	for _, item := range items {
		slot, ok := slots[item.SKUID]
		if !ok {
			return nil, domain.NewError("unknown_sku", "An order item references an unknown SKU")
		}
		free := slot.Capacity - slot.Qty
		if pending[item.SKUID] > free || item.Qty > free-pending[item.SKUID] {
			return nil, domain.NewError("capacity_exceeded", "The order exceeds slot capacity with pending supply")
		}
		basket = append(basket, QuoteRequestItem{
			SKUID: item.SKUID, Qty: item.Qty, ReferenceUnitCostMinor: slot.CostPriceMinor,
		})
	}
	return basket, nil
}

func slotsBySKU(ctx context.Context, tx Repository) (map[string]domain.Slot, error) {
	all, err := tx.Slots(ctx)
	if err != nil {
		return nil, fmt.Errorf("read slots: %w", err)
	}
	slots := make(map[string]domain.Slot, len(all))
	for _, slot := range all {
		slots[slot.SKUID] = slot
	}
	return slots, nil
}

func ValidateSupplierQuote(quote *SupplierQuote, basket []QuoteRequestItem, now time.Time) error {
	if len(quote.Items) != len(basket) || quote.DeliveryFeeMinor < 0 || !quote.ExpectedDeliveryAt.After(now) || quote.MinShelfLifeHours < 0 {
		return fmt.Errorf("incomplete quote or invalid fees, delivery time, or shelf life")
	}
	quote.Items = append([]QuoteItem(nil), quote.Items...)
	sort.Slice(quote.Items, func(i, j int) bool { return quote.Items[i].SKUID < quote.Items[j].SKUID })
	basket = append([]QuoteRequestItem(nil), basket...)
	sort.Slice(basket, func(i, j int) bool { return basket[i].SKUID < basket[j].SKUID })
	quote.ExpectedDeliveryAt = quote.ExpectedDeliveryAt.UTC()
	var total int64
	for index, item := range quote.Items {
		if item.SKUID != basket[index].SKUID || item.Qty <= 0 || item.Qty != basket[index].Qty ||
			item.UnitCostMinor < 0 || item.UnitCostMinor > (math.MaxInt64-total)/item.Qty {
			return fmt.Errorf("quote basket does not match the requested SKUs or has invalid costs")
		}
		total += item.Qty * item.UnitCostMinor
	}
	if quote.MerchandiseTotalMinor != total || quote.DeliveryFeeMinor > math.MaxInt64-total ||
		quote.TotalMinor != total+quote.DeliveryFeeMinor {
		return fmt.Errorf("quote totals do not match its item costs and delivery fee")
	}
	return nil
}

// Allocate by merchandise value, or by quantity for a free basket. SKU ID
// resolves equal remainders consistently, independent of request order.
func allocateFreight(items []QuoteItem, subtotal, fee int64) []int64 {
	type remainder struct {
		index int
		value *big.Int
	}
	allocations := make([]int64, len(items))
	remainders := make([]remainder, 0, len(items))
	totalWeight := big.NewInt(subtotal)
	if subtotal == 0 {
		for _, item := range items {
			totalWeight.Add(totalWeight, big.NewInt(item.Qty))
		}
	}
	feeAmount := big.NewInt(fee)
	unallocated := fee
	for index, item := range items {
		weight := item.UnitCostMinor * item.Qty
		if subtotal == 0 {
			weight = item.Qty
		}
		numerator := big.NewInt(weight)
		numerator.Mul(numerator, feeAmount)
		quotient, rest := new(big.Int).QuoRem(numerator, totalWeight, new(big.Int))
		allocated := quotient.Int64()
		allocations[index] = allocated
		remainders = append(remainders, remainder{index: index, value: rest})
		unallocated -= allocated
	}
	sort.Slice(remainders, func(i, j int) bool {
		left, right := remainders[i], remainders[j]
		order := left.value.Cmp(right.value)
		if order == 0 {
			return items[left.index].SKUID < items[right.index].SKUID
		}
		return order > 0
	})
	for _, candidate := range remainders[:unallocated] {
		allocations[candidate.index]++
	}
	return allocations
}

func orderView(order domain.Order, runID, deliveryRunID string) OrderView {
	items := make([]OrderItemView, 0, len(order.Items))
	for _, item := range order.Items {
		items = append(items, OrderItemView{
			ID: item.ID, SKUID: item.SKUID, Qty: item.Qty, UnitCostMinor: item.UnitCostMinor,
			AllocatedDeliveryFeeMinor: item.AllocatedDeliveryFeeMinor, ReceivedExpiry: item.ReceivedExpiry,
		})
	}
	return OrderView{
		ID: order.ID, Status: order.Status, Items: items, MerchandiseTotalMinor: order.MerchandiseTotalMinor,
		DeliveryFeeMinor: order.DeliveryFeeMinor, TotalMinor: order.TotalMinor, AcceptedQuote: order.AcceptedQuoteJSON,
		ExpectedDeliveryAt: order.ExpectedDeliveryAt, DeliveredAt: order.DeliveredAt, RunID: runID,
		DeliveryRunID: deliveryRunID, CreatedAt: order.CreatedAt,
	}
}

func (s *Service) Order(ctx context.Context, id string) (OrderView, error) {
	var result OrderView
	err := s.store.Read(ctx, func(tx Repository) error {
		order, err := tx.Order(ctx, id)
		if err != nil {
			return fmt.Errorf("read purchase order: %w", err)
		}
		if order.Status == domain.OrderDelivered {
			result, err = replay[OrderView](order.DeliveryRequestHash, order.DeliveryRequestHash, order.DeliveryResponseJSON)
			return err
		}
		result, err = replay[OrderView](order.RequestHash, order.RequestHash, order.ResponseJSON)
		return err
	})
	return result, err
}
