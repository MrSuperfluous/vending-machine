package httpapi

import (
	"net/http"

	"vending/internal/service"
)

func (api *api) delivery(w http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	body, err := decodeBody[service.DeliveryRequest](w, r)
	if err != nil {
		return nil, err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return nil, err
	}
	order, err := api.service.ReceiveDelivery(r.Context(), r.PathValue("id"), key, *body)
	if err != nil {
		return nil, err
	}
	info.orderID, info.runID, info.outcome = order.ID, order.DeliveryRunID, string(order.Status)
	return order, nil
}
