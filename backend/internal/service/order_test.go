package service

import (
	"math"
	"reflect"
	"testing"
	"time"
)

func TestAllocateFreight(t *testing.T) {
	cases := []struct {
		name     string
		items    []QuoteItem
		subtotal int64
		fee      int64
		want     []int64
	}{
		{
			name: "proportional to merchandise value",
			items: []QuoteItem{
				{SKUID: "a", Qty: 2, UnitCostMinor: 100},
				{SKUID: "b", Qty: 1, UnitCostMinor: 300},
			},
			subtotal: 500, fee: 83, want: []int64{33, 50},
		},
		{
			name: "equal remainders favor the first SKU ID",
			items: []QuoteItem{
				{SKUID: "b", Qty: 1, UnitCostMinor: 100},
				{SKUID: "a", Qty: 1, UnitCostMinor: 100},
				{SKUID: "c", Qty: 1, UnitCostMinor: 100},
			},
			subtotal: 300, fee: 2, want: []int64{1, 1, 0},
		},
		{
			name:     "merchandise times fee can exceed integer range",
			items:    []QuoteItem{{SKUID: "a", Qty: 1, UnitCostMinor: math.MaxInt64 - 1000}},
			subtotal: math.MaxInt64 - 1000, fee: 1000, want: []int64{1000},
		},
		{
			name:     "free merchandise is weighted by quantity",
			items:    []QuoteItem{{SKUID: "a", Qty: 1}, {SKUID: "b", Qty: 3}},
			subtotal: 0, fee: 100, want: []int64{25, 75},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := allocateFreight(test.items, test.subtotal, test.fee); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("fees = %v, want %v", got, test.want)
			}
		})
	}
}

func TestValidateSupplierQuoteCanonicalizesUnorderedLLMBasket(t *testing.T) {
	now := time.Date(2026, time.December, 9, 8, 0, 0, 0, time.UTC)
	basket := []QuoteRequestItem{
		{SKUID: "sku-water", Qty: 2},
		{SKUID: "sku-chips", Qty: 1},
	}
	quote := SupplierQuote{
		Items: []QuoteItem{
			{SKUID: "sku-water", Qty: 2, UnitCostMinor: 1200},
			{SKUID: "sku-chips", Qty: 1, UnitCostMinor: 2100},
		},
		MerchandiseTotalMinor: 4500, DeliveryFeeMinor: 1000, TotalMinor: 5500, ExpectedDeliveryAt: now.Add(time.Hour),
	}
	if err := ValidateSupplierQuote(&quote, basket, now); err != nil {
		t.Fatal(err)
	}
	if quote.Items[0].SKUID != "sku-chips" || basket[0].SKUID != "sku-water" {
		t.Fatalf("quote did not canonicalize independently from input: %+v / %+v", quote.Items, basket)
	}
}
