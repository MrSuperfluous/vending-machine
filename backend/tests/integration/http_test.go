package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vending/internal/httpapi"
	"vending/internal/service"
)

const waterPurchase = `{"slot_id":"slot-1","password":"2468","expected_price_minor":3000}`

func callAPI(t *testing.T, handler http.Handler, method, path, key, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body.String())
	}
	if response.Header().Get("X-Request-ID") == "" || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("missing API response headers: %v", response.Header())
	}
	return response
}

func expectAPIError(t *testing.T, response *httptest.ResponseRecorder, code string) {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	requireOK(t, json.Unmarshal(response.Body.Bytes(), &body))
	if body.Error.Code != code {
		t.Fatalf("response error = %q, want %q", body.Error.Code, code)
	}
}

func TestHTTPPurchaseValidationAndReplay(t *testing.T) {
	f := newBusinessFixture(t)
	var logs bytes.Buffer
	handler := httpapi.New(f.manager(service.DispenseSuccess), slog.New(slog.NewJSONHandler(&logs, nil)))
	const path = "/api/purchases"

	missing := callAPI(t, handler, http.MethodPost, path, "purchase", `{"slot_id":"slot-1","password":"2468"}`, 400)
	expectAPIError(t, missing, "invalid_request")
	unkeyed := callAPI(t, handler, http.MethodPost, path, "", waterPurchase, 400)
	expectAPIError(t, unkeyed, "invalid_idempotency_key")

	created := callAPI(t, handler, http.MethodPost, path, "purchase", waterPurchase, 201)
	var reservation service.PurchaseView
	requireOK(t, json.Unmarshal(created.Body.Bytes(), &reservation))
	if reservation.DispenseStatus != "PENDING" || reservation.ChargedMinor != 0 || reservation.RunID != "" {
		t.Fatalf("Buy should create a reservation without dispensing or recognizing a sale: %+v", reservation)
	}
	wrong := strings.Replace(waterPurchase, "2468", "never-log-this-password", 1)
	unauthorized := callAPI(t, handler, http.MethodPost, path, "purchase", wrong, 401)
	expectAPIError(t, unauthorized, "invalid_password")
	changed := strings.Replace(waterPurchase, "3000", "2999", 1)
	conflict := callAPI(t, handler, http.MethodPost, path, "purchase", changed, 409)
	expectAPIError(t, conflict, "idempotency_conflict")
	stale := callAPI(t, handler, http.MethodPost, path, "fresh-key", changed, 409)
	expectAPIError(t, stale, "price_changed")

	replayed := callAPI(t, handler, http.MethodPost, path, "purchase", waterPurchase, 201)
	var purchase service.PurchaseView
	requireOK(t, json.Unmarshal(created.Body.Bytes(), &purchase))
	if purchase.ID == "" || purchase.RunID != "" || !bytes.Equal(created.Body.Bytes(), replayed.Body.Bytes()) {
		t.Fatalf("unexpected purchase replay: %s / %s", created.Body.String(), replayed.Body.String())
	}
	fetched := callAPI(t, handler, http.MethodGet, path+"/"+purchase.ID, "", "", 200)
	if !bytes.Equal(created.Body.Bytes(), fetched.Body.Bytes()) {
		t.Fatalf("purchase lookup differs from the committed response: %s", fetched.Body.String())
	}
	salePath := path + "/" + purchase.ID + "/dispense"
	sold := callAPI(t, handler, http.MethodPost, salePath, "dispense", "", 200)
	saleReplay := callAPI(t, handler, http.MethodPost, salePath, "dispense", "", 200)
	if !bytes.Equal(sold.Body.Bytes(), saleReplay.Body.Bytes()) {
		t.Fatalf("dispense replay differs from the original response: %s / %s", sold.Body, saleReplay.Body)
	}
	var result service.DispenseView
	requireOK(t, json.Unmarshal(sold.Body.Bytes(), &result))
	if result.Purchase.DispenseStatus != "COMPLETED" || result.Purchase.RunID == "" || result.Purchase.ChargedMinor != 3000 || result.Attempt == nil {
		t.Fatalf("unexpected completed purchase: %+v", result)
	}
	current := callAPI(t, handler, http.MethodGet, path+"/"+purchase.ID, "", "", 200)
	requireOK(t, json.Unmarshal(current.Body.Bytes(), &purchase))
	if purchase != result.Purchase {
		t.Fatalf("lookup did not return the current purchase: %+v", purchase)
	}
	already := callAPI(t, handler, http.MethodPost, salePath, "second-key", "", 409)
	expectAPIError(t, already, "already_dispensed")
	if strings.Contains(logs.String(), "never-log-this-password") || strings.Contains(logs.String(), waterPurchase) {
		t.Fatal("HTTP logs include credentials or a raw request body")
	}
}

func TestHTTPRunPaginationAndDetail(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	const path = "/api/evaluation-runs"
	empty := callAPI(t, handler, http.MethodGet, path, "", "", 200)
	if empty.Body.String() != `{"runs":[]}` {
		t.Fatalf("unexpected empty run list: %s", empty.Body.String())
	}
	for index := range 2 {
		key := fmt.Sprintf("purchase-%d", index)
		buy := callAPI(t, handler, http.MethodPost, "/api/purchases", key, waterPurchase, 201)
		var reserved service.PurchaseView
		requireOK(t, json.Unmarshal(buy.Body.Bytes(), &reserved))
		callAPI(t, handler, http.MethodPost, "/api/purchases/"+reserved.ID+"/dispense", key+"-dispense", "", 200)
	}

	firstResponse := callAPI(t, handler, http.MethodGet, path+"?limit=1", "", "", 200)
	var first service.RunList
	requireOK(t, json.Unmarshal(firstResponse.Body.Bytes(), &first))
	if len(first.Runs) != 1 || first.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	secondResponse := callAPI(t, handler, http.MethodGet, path+"?limit=1&cursor="+url.QueryEscape(first.NextCursor), "", "", 200)
	var second service.RunList
	requireOK(t, json.Unmarshal(secondResponse.Body.Bytes(), &second))
	if len(second.Runs) != 1 || second.NextCursor != "" || second.Runs[0].ID == first.Runs[0].ID {
		t.Fatalf("unexpected second page: %+v", second)
	}
	detailResponse := callAPI(t, handler, http.MethodGet, path+"/"+first.Runs[0].ID, "", "", 200)
	var detail service.RunDetails
	requireOK(t, json.Unmarshal(detailResponse.Body.Bytes(), &detail))
	if detail.Run.Status != "queued" || detail.Run.ProviderMode != "groq" ||
		detail.Attempts == nil || len(detail.Attempts) != 0 || !bytes.Contains(detail.TriggerPayload, []byte(`"sku-water"`)) {
		t.Fatalf("unexpected queued run detail: %s", detailResponse.Body.String())
	}
	badCursor := callAPI(t, handler, http.MethodGet, path+"?cursor=%21", "", "", 400)
	expectAPIError(t, badCursor, "invalid_cursor")
	badLimit := callAPI(t, handler, http.MethodGet, path+"?limit=101", "", "", 400)
	expectAPIError(t, badLimit, "invalid_limit")
}

func TestHTTPOrderRejectsClientPricingAndReturnsDeliveryRun(t *testing.T) {
	f := newBusinessFixture(t)
	handler := httpapi.New(f.manager(service.DispenseSuccess), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	const path = "/api/purchase-orders"
	withPrice := `{"items":[{"sku_id":"sku-water","qty":1,"unit_cost_minor":1}]}`
	unknown := callAPI(t, handler, http.MethodPost, path, "order", withPrice, 400)
	expectAPIError(t, unknown, "invalid_request")

	orderResponse := callAPI(t, handler, http.MethodPost, path, "order", `{"items":[{"sku_id":"sku-water","qty":1}]}`, 201)
	var order service.OrderView
	requireOK(t, json.Unmarshal(orderResponse.Body.Bytes(), &order))
	if len(order.Items) != 1 || order.Items[0].UnitCostMinor != 1200 || order.TotalMinor != 2200 || order.RunID == "" {
		t.Fatalf("unexpected server quote: %s", orderResponse.Body.String())
	}
	deliveryBody, err := json.Marshal(service.DeliveryRequest{
		Items: []service.DeliveryRequestItem{
			{OrderItemID: order.Items[0].ID, Qty: 1, ExpiresAt: f.now.AddDate(0, 1, 0)},
		},
	})
	requireOK(t, err)
	deliveryPath := path + "/" + order.ID + "/delivery"
	deliveryResponse := callAPI(t, handler, http.MethodPost, deliveryPath, "receive", string(deliveryBody), 200)
	var delivered service.OrderView
	requireOK(t, json.Unmarshal(deliveryResponse.Body.Bytes(), &delivered))
	if delivered.RunID != order.RunID || delivered.DeliveryRunID == "" || delivered.Status != "delivered" {
		t.Fatalf("unexpected delivery: %s", deliveryResponse.Body.String())
	}
	replayed := callAPI(t, handler, http.MethodPost, deliveryPath, "receive", string(deliveryBody), 200)
	if !bytes.Equal(deliveryResponse.Body.Bytes(), replayed.Body.Bytes()) {
		t.Fatalf("delivery replay changed: %s / %s", deliveryResponse.Body.String(), replayed.Body.String())
	}
}
