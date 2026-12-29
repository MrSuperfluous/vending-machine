package domain

type ProcurementPolicy struct {
	MinQty              int64 `json:"min_qty"`
	MaxQty              int64 `json:"max_qty"`
	MinValueMinor       int64 `json:"min_value_minor"`
	MaxValueMinor       int64 `json:"max_value_minor"`
	MaxDeliveryFeeMinor int64 `json:"max_delivery_fee_minor"`
	MinShelfLifeHours   int64 `json:"min_shelf_life_hours"`
}

func DefaultProcurementPolicy() ProcurementPolicy {
	return ProcurementPolicy{
		MinQty: 1, MaxQty: 30, MinValueMinor: 1, MaxValueMinor: 100_000,
		MaxDeliveryFeeMinor: 5_000, MinShelfLifeHours: 24,
	}
}

type ValidationIssue struct {
	Code    string `json:"code"`
	SKUID   string `json:"sku_id,omitempty"`
	Message string `json:"message"`
}
