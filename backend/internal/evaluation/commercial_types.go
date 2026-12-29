package evaluation

import (
	"context"
	"encoding/json"
)

const (
	AgentMargin      = "margin"
	AgentPromotion   = "promotion"
	AgentProcurement = "procurement"
	AgentFeedback    = "feedback"
)

type CurrentPrice struct {
	SellingPriceMinor int64  `json:"selling_price_minor"`
	DiscountBPS       int64  `json:"discount_bps"`
	PriceCeilingMinor *int64 `json:"price_ceiling_minor,omitempty"`
}

type AgentInput struct {
	SKUIDs              []string
	Context             json.RawMessage
	ProcurementEvidence json.RawMessage
	CurrentPricing      map[string]CurrentPrice
	Eligibility         *AgentEligibility
}

type AgentEligibility struct {
	Margin      bool `json:"margin"`
	Promotion   bool `json:"promotion"`
	Procurement bool `json:"procurement"`
}

type AgentEvidence struct {
	StepType, Agent string
	DurationMS      int64
	Input, Output   any
	ErrorCode       string
	ErrorMessage    string
}

type ValidationIssue struct {
	Agent   string `json:"agent"`
	SKUID   string `json:"sku_id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type PriceRecommendation struct {
	SKUID                      string `json:"sku_id"`
	ChangePrice                bool   `json:"change_price"`
	SellingPriceMinor          int64  `json:"selling_price_minor"`
	ChangePromotion            bool   `json:"change_promotion"`
	DiscountBPS                int64  `json:"discount_bps"`
	PromotionMinutes           int64  `json:"promotion_minutes"`
	EffectivePriceMinor        int64  `json:"effective_price_minor"`
	Rationale                  string `json:"rationale"`
	EstimatedProfitImpactMinor int64  `json:"estimated_profit_impact_minor"`
}

type OrderRecommendation struct {
	SKUID                      string `json:"sku_id"`
	Qty                        int64  `json:"qty"`
	Rationale                  string `json:"rationale"`
	EstimatedProfitImpactMinor int64  `json:"estimated_profit_impact_minor"`
}

type Recommendations struct {
	Pricing            []PriceRecommendation `json:"pricing"`
	Order              []OrderRecommendation `json:"order"`
	MarginSummary      string                `json:"margin_summary"`
	PromotionSummary   string                `json:"promotion_summary"`
	ProcurementSummary string                `json:"procurement_summary"`
}

type Lesson struct {
	SKUID string `json:"sku_id"`
	Text  string `json:"text"`
}

type AgentRunner interface {
	Evaluate(context.Context, AgentInput, func(AgentEvidence) error) (Recommendations, error)
	Correct(context.Context, AgentInput, Recommendations, []ValidationIssue, func(AgentEvidence) error) (Recommendations, error)
	Feedback(context.Context, json.RawMessage, func(AgentEvidence) error) ([]Lesson, error)
	Mode() string
	Version() string
}

type PriorityWeights struct {
	Profitability int `json:"profitability"`
	Demand        int `json:"demand"`
	Expiry        int `json:"expiry"`
	Inventory     int `json:"inventory"`
	History       int `json:"history"`
}

type AgentWeights struct {
	Margin      PriorityWeights `json:"margin"`
	Promotion   PriorityWeights `json:"promotion"`
	Procurement PriorityWeights `json:"procurement"`
}

type marginAdvice struct {
	SKUID                      string `json:"sku_id"`
	ChangePrice                bool   `json:"change_price"`
	SellingPriceMinor          int64  `json:"selling_price_minor"`
	Rationale                  string `json:"rationale"`
	EstimatedProfitImpactMinor int64  `json:"estimated_profit_impact_minor"`
}

type promoAdvice struct {
	SKUID                      string `json:"sku_id"`
	ChangePromotion            bool   `json:"change_promotion"`
	DiscountBPS                int64  `json:"discount_bps"`
	PromotionMinutes           int64  `json:"promotion_minutes"`
	Rationale                  string `json:"rationale"`
	EstimatedProfitImpactMinor int64  `json:"estimated_profit_impact_minor"`
}

type specialistResponse[T any] struct {
	Summary string `json:"summary"`
	SKUs    []T    `json:"skus"`
}
