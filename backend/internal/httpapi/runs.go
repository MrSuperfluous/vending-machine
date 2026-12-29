package httpapi

import (
	"net/http"
	"strconv"

	"vending/internal/domain"
)

func (api *api) runs(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	query := r.URL.Query()
	limit := 20
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil {
			return nil, domain.NewError("invalid_limit", "limit must be from 1 to 100")
		}
	}
	return api.service.EvaluationRuns(r.Context(), query.Get("cursor"), limit)
}

func (api *api) run(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	details, err := api.service.EvaluationRun(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	info.runID, info.attempt, info.outcome = details.Run.ID, details.Run.AttemptCount, details.Run.Status
	return details, nil
}
