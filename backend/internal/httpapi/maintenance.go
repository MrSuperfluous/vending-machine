package httpapi

import "net/http"

func (api *api) maintenanceRequests(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	return api.service.MaintenanceRequests(r.Context())
}

func (api *api) maintenanceDecision(action string) endpoint {
	return func(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
		info.maintenanceID = r.PathValue("id")
		key, err := idempotencyKey(r)
		if err != nil {
			return nil, err
		}
		request, err := api.service.DecideMaintenance(r.Context(), info.maintenanceID, key, action)
		if err != nil {
			return nil, err
		}
		info.slotID, info.outcome = request.SlotID, request.Status
		return request, nil
	}
}
