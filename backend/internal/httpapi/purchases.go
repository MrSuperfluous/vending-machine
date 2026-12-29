package httpapi

import (
	"net/http"

	"vending/internal/domain"
	"vending/internal/service"
)

type purchaseBody struct {
	SlotID             string `json:"slot_id"`
	Password           string `json:"password"`
	ExpectedPriceMinor *int64 `json:"expected_price_minor"`
}

func (api *api) buy(w http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	body, err := decodeBody[purchaseBody](w, r)
	if err != nil {
		return nil, err
	}
	if body.SlotID == "" || body.Password == "" || body.ExpectedPriceMinor == nil {
		return nil, domain.NewError("invalid_request", "slot_id, password and expected_price_minor are required")
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return nil, err
	}
	purchase, err := api.service.Buy(r.Context(), key, service.PurchaseRequest{
		SlotID: body.SlotID, Password: body.Password, ExpectedPriceMinor: *body.ExpectedPriceMinor,
	})
	if err != nil {
		return nil, err
	}
	info.purchaseID, info.runID, info.outcome = purchase.ID, purchase.RunID, purchase.DispenseStatus
	info.slotID = purchase.SlotID
	return purchase, nil
}

func (api *api) pendingPurchases(_ http.ResponseWriter, r *http.Request, _ *requestInfo) (any, error) {
	return api.service.PendingPurchases(r.Context())
}

func (api *api) dispense(w http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	var request service.DispenseRequest
	if r.ContentLength != 0 && r.Body != http.NoBody {
		body, err := decodeBody[service.DispenseRequest](w, r)
		if err != nil {
			return nil, err
		}
		request = *body
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return nil, err
	}
	info.purchaseID = r.PathValue("id")
	result, err := api.service.Dispense(r.Context(), info.purchaseID, key, request)
	if err != nil {
		return nil, err
	}
	info.slotID, info.runID, info.outcome = result.Purchase.SlotID, result.Purchase.RunID, result.Purchase.DispenseStatus
	if result.Attempt != nil {
		info.dispenseAttemptID = result.Attempt.ID
	}
	return result, nil
}

func (api *api) purchase(_ http.ResponseWriter, r *http.Request, info *requestInfo) (any, error) {
	purchase, err := api.service.Purchase(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	info.purchaseID, info.runID, info.outcome = purchase.ID, purchase.RunID, purchase.DispenseStatus
	return purchase, nil
}
