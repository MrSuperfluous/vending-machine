package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const (
	ActionPricing     = "pricing"
	ActionPromotion   = "promotion"
	ActionProcurement = "procurement"

	ActionCompleted        = "COMPLETED"
	ActionRejected         = "REJECTED"
	ActionAwaitingApproval = "AWAITING_APPROVAL"
	ActionApproved         = "APPROVED"
)

type EvaluationAction struct {
	ID                   string          `json:"id"`
	RunID                string          `json:"run_id"`
	SKUID                string          `json:"sku_id,omitempty"`
	Kind                 string          `json:"kind"`
	Status               string          `json:"status"`
	Previous             json.RawMessage `json:"previous,omitempty"`
	Proposed             json.RawMessage `json:"proposed"`
	Validation           json.RawMessage `json:"validation,omitempty"`
	EstimatedProfitMinor *int64          `json:"estimated_profit_minor,omitempty"`
	OrderID              string          `json:"order_id,omitempty"`
	Attempt              int             `json:"attempt"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
	DecisionKey          string          `json:"-"`
	DecisionHash         string          `json:"-"`
}

type PricingChange struct {
	SKUID               string
	SlotVersion         int64
	ExpectedBaseMinor   *int64
	ExpectedDiscountBPS *int64
	SellingPriceMinor   int64
	DiscountBPS         int64
	PromotionEndsAt     *time.Time
}

type ProcurementItem struct {
	SKUID string `json:"sku_id"`
	Qty   int64  `json:"qty"`
}

type QuoteItem struct {
	SKUID         string `json:"sku_id"`
	Qty           int64  `json:"qty"`
	UnitCostMinor int64  `json:"unit_cost_minor"`
}

type SupplierQuote struct {
	Items                 []QuoteItem `json:"items"`
	MerchandiseTotalMinor int64       `json:"merchandise_total_minor"`
	DeliveryFeeMinor      int64       `json:"delivery_fee_minor"`
	TotalMinor            int64       `json:"total_minor"`
	ExpectedDeliveryAt    time.Time   `json:"expected_delivery_at"`
	MinShelfLifeHours     int64       `json:"min_shelf_life_hours,omitempty"`
}

type ProcurementProposal struct {
	Items    []ProcurementItem `json:"items"`
	Quote    SupplierQuote     `json:"quote"`
	QuotedAt time.Time         `json:"quoted_at"`
}

func BasketKey(items []ProcurementItem) (string, error) {
	basket := append([]ProcurementItem(nil), items...)
	sort.Slice(basket, func(i, j int) bool { return basket[i].SKUID < basket[j].SKUID })
	data, err := json.Marshal(basket)
	if err != nil {
		return "", fmt.Errorf("encode procurement basket: %w", err)
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

type RealizedProfit struct {
	Units                int64               `json:"units"`
	RevenueMinor         int64               `json:"revenue_minor"`
	MerchandiseCOGSMinor int64               `json:"merchandise_cogs_minor"`
	GrossProfitMinor     int64               `json:"gross_profit_minor"`
	SKUs                 []SKURealizedProfit `json:"skus"`
}

type SKURealizedProfit struct {
	SKUID                string `json:"sku_id"`
	Units                int64  `json:"units"`
	RevenueMinor         int64  `json:"revenue_minor"`
	MerchandiseCOGSMinor int64  `json:"merchandise_cogs_minor"`
	GrossProfitMinor     int64  `json:"gross_profit_minor"`
}
