package adapters

import (
	"context"
	"fmt"
	"math"
	"time"

	"vending/internal/service"
)

type MockSupplier struct {
	DeliveryFeeMinor int64
	LeadTime         time.Duration
}

func (m MockSupplier) Quote(ctx context.Context, basket []service.QuoteRequestItem, now time.Time) (service.SupplierQuote, error) {
	var quote service.SupplierQuote
	if err := ctx.Err(); err != nil {
		return quote, err
	}
	if m.LeadTime <= 0 {
		m.LeadTime = 24 * time.Hour
	}
	quote.ExpectedDeliveryAt = now.Add(m.LeadTime)
	quote.MinShelfLifeHours = service.MockShelfLifeHours
	quote.DeliveryFeeMinor = m.DeliveryFeeMinor
	quote.Items = make([]service.QuoteItem, 0, len(basket))
	for _, item := range basket {
		if item.Qty <= 0 || item.ReferenceUnitCostMinor < 0 ||
			item.ReferenceUnitCostMinor > (math.MaxInt64-quote.MerchandiseTotalMinor)/item.Qty {
			return quote, fmt.Errorf("invalid mock basket quantity or cost")
		}
		quote.Items = append(quote.Items, service.QuoteItem{
			SKUID: item.SKUID, Qty: item.Qty, UnitCostMinor: item.ReferenceUnitCostMinor,
		})
		quote.MerchandiseTotalMinor += item.Qty * item.ReferenceUnitCostMinor
	}
	if m.DeliveryFeeMinor < 0 || m.DeliveryFeeMinor > math.MaxInt64-quote.MerchandiseTotalMinor {
		return quote, fmt.Errorf("invalid mock delivery fee")
	}
	quote.TotalMinor = quote.MerchandiseTotalMinor + m.DeliveryFeeMinor
	return quote, nil
}
