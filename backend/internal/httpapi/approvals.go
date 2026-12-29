package httpapi

import (
	"net/http"
)

func (api *api) pendingApprovals(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	return api.service.PendingApprovals(r.Context())
}

func (api *api) procurementDecision(approve bool) endpoint {
	return func(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
		key, err := idempotencyKey(r)
		if err != nil {
			return nil, err
		}
		action, err := api.service.DecideProcurement(r.Context(), r.PathValue("id"), key, approve)
		if err != nil {
			return nil, err
		}
		info.runID, info.orderID, info.outcome = action.RunID, action.OrderID, action.Status
		return action, nil
	}
}

func (api *api) pendingOrders(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	return api.service.PendingOrders(r.Context())
}

func (api *api) mockDelivery(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	key, err := idempotencyKey(r)
	if err != nil {
		return nil, err
	}
	order, err := api.service.MockDelivery(r.Context(), r.PathValue("id"), key)
	if err != nil {
		return nil, err
	}
	info.orderID, info.runID, info.outcome = order.ID, order.DeliveryRunID, string(order.Status)
	return order, nil
}
