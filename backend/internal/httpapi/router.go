package httpapi

import (
	"log/slog"
	"net/http"

	"vending/internal/domain"
	"vending/internal/service"
)

type api struct {
	service *service.Service
	logger  *slog.Logger
}

func New(svc *service.Service, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	api := &api{service: svc, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", api.route(http.MethodGet, "machine_state", http.StatusOK,
		func(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
			return svc.State(r.Context())
		}))
	mux.HandleFunc("/api/inventory", api.route(http.MethodGet, "owner_inventory", http.StatusOK,
		func(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
			return svc.Inventory(r.Context())
		}))
	mux.HandleFunc("/api/purchases", api.route(http.MethodPost, "create_purchase", http.StatusCreated, api.buy))
	mux.HandleFunc("/api/purchases/pending", api.route(http.MethodGet, "list_pending_purchases", http.StatusOK, api.pendingPurchases))
	mux.HandleFunc("/api/purchases/{id}", api.route(http.MethodGet, "get_purchase", http.StatusOK, api.purchase))
	mux.HandleFunc("/api/purchases/{id}/dispense", api.route(http.MethodPost, "dispense_purchase", http.StatusOK, api.dispense))
	mux.HandleFunc("/api/maintenance-requests", api.route(http.MethodGet, "list_maintenance_requests", http.StatusOK, api.maintenanceRequests))
	mux.HandleFunc("/api/maintenance-requests/{id}/approve", api.route(http.MethodPost, "approve_maintenance", http.StatusOK, api.maintenanceDecision("approve")))
	mux.HandleFunc("/api/maintenance-requests/{id}/reject", api.route(http.MethodPost, "reject_maintenance", http.StatusOK, api.maintenanceDecision("reject")))
	mux.HandleFunc("/api/maintenance-requests/{id}/execute", api.route(http.MethodPost, "execute_maintenance", http.StatusOK, api.maintenanceDecision("execute")))
	mux.HandleFunc("GET /api/purchase-orders", api.route(http.MethodGet, "list_pending_orders", http.StatusOK, api.pendingOrders))
	mux.HandleFunc("POST /api/purchase-orders", api.route(http.MethodPost, "place_order", http.StatusCreated, api.placeOrder))
	mux.HandleFunc("/api/purchase-orders", api.route("", "purchase_orders_method", http.StatusMethodNotAllowed,
		func(w http.ResponseWriter, _ *http.Request, _ *requestInfo) (any, error) {
			w.Header().Set("Allow", "GET, POST")
			return nil, domain.NewError("method_not_allowed", "This method is unavailable for the requested resource")
		}))
	mux.HandleFunc("/api/purchase-orders/{id}", api.route(http.MethodGet, "get_order", http.StatusOK, api.order))
	mux.HandleFunc("/api/purchase-orders/{id}/delivery", api.route(http.MethodPost, "receive_delivery", http.StatusOK, api.delivery))
	mux.HandleFunc("/api/purchase-orders/{id}/mock-delivery", api.route(http.MethodPost, "mock_delivery", http.StatusOK, api.mockDelivery))
	mux.HandleFunc("/api/evaluation-actions/pending", api.route(http.MethodGet, "pending_approvals", http.StatusOK, api.pendingApprovals))
	mux.HandleFunc("/api/evaluation-actions/{id}/approve", api.route(http.MethodPost, "approve_procurement", http.StatusOK, api.procurementDecision(true)))
	mux.HandleFunc("/api/evaluation-actions/{id}/reject", api.route(http.MethodPost, "reject_procurement", http.StatusOK, api.procurementDecision(false)))
	mux.HandleFunc("/api/evaluation-runs", api.route(http.MethodGet, "list_evaluations", http.StatusOK, api.runs))
	mux.HandleFunc("/api/evaluation-runs/{id}", api.route(http.MethodGet, "get_evaluation", http.StatusOK, api.run))
	mux.HandleFunc("/api/instrumentation/summary", api.route(http.MethodGet, "instrumentation_summary", http.StatusOK, api.instrumentationSummary))
	mux.HandleFunc("/api/instrumentation/runs/{id}", api.route(http.MethodGet, "instrumentation_run", http.StatusOK, api.instrumentationRun))
	mux.HandleFunc("/", api.route("", "unknown_api_route", http.StatusNotFound, func(http.ResponseWriter, *http.Request, *requestInfo) (any, error) {
		return nil, domain.ErrNotFound
	}))
	return mux
}
