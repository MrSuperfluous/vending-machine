package evaluation

import (
	"context"
	"errors"
	"net/http"
	"time"
)

func requestRetryDelay(err error, attempt int) time.Duration {
	backoff := time.Second << (attempt - 1)
	var provider *providerHTTPError
	switch {
	case errors.As(err, &provider):
		switch provider.status {
		case http.StatusTooManyRequests:
			return max(backoff, provider.retryAfter)
		case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return backoff
		}
	case errors.Is(err, context.DeadlineExceeded):
		return backoff
	}
	return 0
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
