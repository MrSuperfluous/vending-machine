package httpapi

import (
	"net/http"
	"strconv"

	"vending/internal/domain"
)

func (api *api) instrumentationSummary(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	limit := 50
	query := r.URL.Query()
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil {
			return nil, domain.NewError("invalid_limit", "limit must be from 1 to 100")
		}
	}
	return api.service.InstrumentationSummary(r.Context(), limit)
}

func (api *api) instrumentationRun(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	detail, err := api.service.InstrumentationRun(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	info.runID, info.attempt, info.outcome = detail.Run.RunID, detail.Run.AttemptCount, detail.Run.Status
	return detail, nil
}
