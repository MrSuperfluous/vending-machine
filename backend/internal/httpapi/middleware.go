package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"vending/internal/domain"
)

const requestTimeout = 8 * time.Second
const maxRequestBytes = 64 << 10

type endpoint func(http.ResponseWriter, *http.Request, *requestInfo) (any, error)

type requestInfo struct {
	purchaseID        string
	slotID            string
	dispenseAttemptID string
	maintenanceID     string
	orderID           string
	runID             string
	attempt           int
	outcome           string
}

type publicError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorBody struct {
	Error publicError `json:"error"`
}

func (api *api) route(method, operation string, status int, handle endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		r = r.WithContext(ctx)
		requestID := rand.Text()
		w.Header().Set("X-Request-ID", requestID)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")

		info := &requestInfo{outcome: "ok"}
		var result any
		responseStatus := status
		var routeErr error
		if method != "" && r.Method != method {
			w.Header().Set("Allow", method)
			routeErr = domain.NewError("method_not_allowed", "This method is unavailable for the requested resource")
		} else {
			result, routeErr = handle(w, r, info)
		}
		body, responseStatus, outcome, level := encodeResponse(result, responseStatus, info.outcome, routeErr)
		w.WriteHeader(responseStatus)
		_, writeErr := w.Write(body)

		attrs := []slog.Attr{
			slog.String("operation", operation), slog.String("request_id", requestID),
			slog.Int("status", responseStatus), slog.String("outcome", outcome),
			slog.Int64("duration_ms", time.Since(started).Milliseconds()),
		}
		if info.purchaseID != "" {
			attrs = append(attrs, slog.String("purchase_id", info.purchaseID))
		}
		if info.slotID != "" {
			attrs = append(attrs, slog.String("slot_id", info.slotID))
		}
		if info.dispenseAttemptID != "" {
			attrs = append(attrs, slog.String("dispense_attempt_id", info.dispenseAttemptID))
		}
		if info.maintenanceID != "" {
			attrs = append(attrs, slog.String("maintenance_id", info.maintenanceID))
		}
		if info.orderID != "" {
			attrs = append(attrs, slog.String("order_id", info.orderID))
		}
		if info.runID != "" {
			attrs = append(attrs, slog.String("run_id", info.runID))
		}
		if info.attempt > 0 {
			attrs = append(attrs, slog.Int("attempt", info.attempt))
		}
		if level == slog.LevelError && routeErr != nil {
			attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", routeErr)))
		}
		if writeErr != nil {
			attrs = append(attrs, slog.Bool("response_write_failed", true))
		}
		api.logger.LogAttrs(ctx, level, "http.request", attrs...)
	}
}

func encodeResponse(value any, status int, outcome string, err error) ([]byte, int, string, slog.Level) {
	if err == nil {
		data, encodingErr := json.Marshal(value)
		if encodingErr == nil {
			return data, status, outcome, slog.LevelInfo
		}
		err = encodingErr
	}
	status, response := mapError(err)
	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelError
	}
	body, _ := json.Marshal(errorBody{Error: response})
	return body, status, response.Code, level
}

func mapError(err error) (int, publicError) {
	var typed *domain.Error
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound, publicError{"not_found", "The requested resource was not found"}
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, publicError{"request_timeout", "The request timed out"}
	case errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout, publicError{"request_canceled", "The request was canceled"}
	case errors.As(err, &typed):
		return domainStatus(typed.Code), publicError{typed.Code, typed.Message}
	default:
		return http.StatusInternalServerError, publicError{"internal_error", "The request could not be completed"}
	}
}

func domainStatus(code string) int {
	switch code {
	case "invalid_password":
		return http.StatusUnauthorized
	case "method_not_allowed":
		return http.StatusMethodNotAllowed
	case "unsupported_media_type":
		return http.StatusUnsupportedMediaType
	case "request_too_large":
		return http.StatusRequestEntityTooLarge
	case "idempotency_conflict", "price_changed", "slot_disabled", "slot_locked", "slot_blocked", "slot_empty", "slot_expired",
		"capacity_exceeded", "already_delivered", "incomplete_delivery", "approval_decided",
		"already_dispensed", "retry_required", "reservation_unavailable", "maintenance_not_awaiting_approval", "maintenance_not_approved", "maintenance_conflict":
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func decodeBody[T any](w http.ResponseWriter, r *http.Request) (*T, error) {
	if header := r.Header.Get("Content-Type"); header != "" {
		mediaType, _, err := mime.ParseMediaType(header)
		if err != nil || mediaType != "application/json" {
			return nil, domain.NewError("unsupported_media_type", "Expected an application/json request")
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var decoded *T
	if err := decoder.Decode(&decoded); err != nil {
		return nil, bodyError(err)
	}
	if decoded == nil {
		return nil, bodyError(nil)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, bodyError(err)
	}
	return decoded, nil
}

func bodyError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return domain.NewError("request_too_large", "The request exceeds the 64 KiB limit")
	}
	return domain.NewError("invalid_request", "The body must match the endpoint's JSON request schema")
}

func idempotencyKey(r *http.Request) (string, error) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) != 1 {
		return "", domain.NewError("invalid_idempotency_key", "Exactly one Idempotency-Key header is required")
	}
	return values[0], nil
}
