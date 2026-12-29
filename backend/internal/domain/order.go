package domain

import (
	"encoding/json"
	"time"
)

type OrderStatus string

const (
	OrderAccepted  OrderStatus = "accepted"
	OrderDelivered OrderStatus = "delivered"
)

type Order struct {
	ID                                          string
	Status                                      OrderStatus
	MerchandiseTotalMinor, DeliveryFeeMinor     int64
	TotalMinor                                  int64
	AcceptedQuoteJSON                           json.RawMessage
	ExpectedDeliveryAt                          time.Time
	DeliveredAt                                 *time.Time
	IdempotencyKey, RequestHash                 string
	ResponseJSON                                json.RawMessage
	DeliveryIdempotencyKey, DeliveryRequestHash string
	DeliveryResponseJSON                        json.RawMessage
	CreatedAt, UpdatedAt                        time.Time
	Items                                       []OrderItem
}

type OrderItem struct {
	ID, OrderID, SKUID                            string
	Qty, UnitCostMinor, AllocatedDeliveryFeeMinor int64
	ReceivedExpiry                                *time.Time
}
