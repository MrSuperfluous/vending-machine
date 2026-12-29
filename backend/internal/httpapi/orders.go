package httpapi

import (
	"net/http"

	"vending/internal/service"
)

func (api *api) placeOrder(w http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	body, err := decodeBody[service.OrderRequest](w, r)
	if err != nil {
		return nil, err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return nil, err
	}
	order, err := api.service.PlaceOrder(r.Context(), key, *body)
	if err != nil {
		return nil, err
	}
	info.orderID, info.runID, info.outcome = order.ID, order.RunID, string(order.Status)
	return order, nil
}

func (api *api) order(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	order, err := api.service.Order(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	info.orderID, info.runID, info.outcome = order.ID, order.RunID, string(order.Status)
	return order, nil
}
