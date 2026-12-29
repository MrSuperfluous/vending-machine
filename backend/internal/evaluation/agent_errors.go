package evaluation

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type agentFailure struct {
	role, phase string
	cause       error
}

func (e *agentFailure) Error() string {
	return fmt.Sprintf("%s specialist: %v", e.role, e.cause)
}

func (e *agentFailure) Unwrap() error { return e.cause }

func commercialFailureMessage(err error) string {
	const fallback = "The commercial agents could not finish. See the failed stage for details."
	var agent *agentFailure
	if errors.As(err, &agent) {
		return agentFailureMessage(agent.role, agent.phase, agent.cause, fallback)
	}
	return fallback
}

func agentFailureMessage(role, phase string, err error, fallback string) string {
	code, message := llmFailureDetails(err)
	if code == "llm_request_failed" {
		message = fallback
	}
	return fmt.Sprintf("%s (%s): %s", role, phase, message)
}

func llmFailureDetails(err error) (code, message string) {
	var provider *providerHTTPError
	switch {
	case errors.As(err, &provider):
		switch provider.status {
		case http.StatusTooManyRequests:
			message = "The LLM provider rate-limited the request (HTTP 429)."
			if provider.quota != "" {
				message += fmt.Sprintf(" The provider reported a limit on %s.", provider.quota)
			}
			return "llm_rate_limited", message
		case http.StatusUnauthorized:
			return "llm_http_error", "The LLM provider rejected authentication (HTTP 401)."
		case http.StatusForbidden:
			return "llm_http_error", "The LLM provider denied access (HTTP 403)."
		case http.StatusBadRequest:
			return "llm_http_error", "The LLM provider rejected the request parameters (HTTP 400)."
		default:
			return "llm_http_error", fmt.Sprintf("The LLM provider returned HTTP %d.", provider.status)
		}
	case errors.Is(err, context.DeadlineExceeded):
		return "llm_timeout", "The request or evaluation exceeded its time limit."
	case errors.Is(err, context.Canceled):
		return "llm_cancelled", "The request was canceled before it finished."
	default:
		return "llm_request_failed", "The LLM request failed before a usable response was available."
	}
}

func rateLimitQuota(message string) string {
	// Return only fixed labels. Provider error text can contain request data.
	message = strings.ToLower(message)
	for _, quota := range []string{
		"input tokens per minute", "output tokens per minute",
		"tokens per minute", "tokens per day", "requests per minute", "requests per day",
	} {
		if strings.Contains(message, "on "+quota) {
			return quota
		}
	}
	return ""
}
