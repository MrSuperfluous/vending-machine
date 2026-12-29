package evaluation

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

func TestTokenBudgetExpiresReservationsOnRollingWindow(t *testing.T) {
	budget := newTokenBudget(100, time.Minute)
	now := time.Now()
	first, _, _ := budget.tryReserve(75, now)
	if first == nil {
		t.Fatal("first reservation was unexpectedly blocked")
	}
	second, _, delay := budget.tryReserve(50, now.Add(59*time.Second))
	if second != nil || delay != time.Second {
		t.Fatalf("second reservation=%v delay=%s", second, delay)
	}
	third, _, _ := budget.tryReserve(100, now.Add(time.Minute))
	if third == nil || third.tokens != 100 {
		t.Fatal("rolling window capacity was not released")
	}
}

func TestTokenBudgetReconcilesUsageAndWakesWaiters(t *testing.T) {
	budget := newTokenBudget(100, time.Minute)
	now := time.Now()
	first, _, _ := budget.tryReserve(90, now)
	second, changed, _ := budget.tryReserve(50, now)
	if second != nil {
		t.Fatal("admitted a request before the outstanding reservation was reconciled")
	}
	budget.settleUsage(first, 85, 10, 70)
	select {
	case <-changed:
	default:
		t.Fatal("waiters were not notified of returned tokens")
	}
	second, _, _ = budget.tryReserve(75, now)
	if second == nil {
		t.Fatal("unused and cached tokens were not credited")
	}
}

func TestTokenBudgetAllowsOversizedEstimateAloneAndHonorsCancellation(t *testing.T) {
	budget := newTokenBudget(100, time.Minute)
	first, _, err := budget.reserve(context.Background(), 1000)
	if err != nil || first == nil || first.tokens != 100 {
		t.Fatalf("oversize reservation=%v error=%v", first, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	next, waited, err := budget.reserve(ctx, 1)
	if next != nil || waited == 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("reservation=%v wait=%s error=%v", next, waited, err)
	}
}

type chatTransport func(*http.Request) (*http.Response, error)

func (f chatTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestSDKProviderReleases429AndUsesReportedUsage(t *testing.T) {
	calls := 0
	provider := SDKProvider{
		config: LLMConfig{Provider: "groq", Model: "fixture", JSONMode: "strict"},
		budget: newTokenBudget(1600, time.Minute),
		service: openai.NewChatCompletionService(option.WithBaseURL("https://example.invalid/"),
			option.WithMaxRetries(0), option.WithHTTPClient(&http.Client{Transport: chatTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				header := http.Header{"Content-Type": {"application/json"}}
				status, body := http.StatusOK, `{
					"id":"fixture","model":"fixture","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}],
					"usage":{"prompt_tokens":120,"completion_tokens":20,"total_tokens":140,"prompt_tokens_details":{"cached_tokens":95}}
				}`
				if calls == 1 {
					status, body = http.StatusTooManyRequests, `{"error":{"message":"Rate limit reached on tokens per minute. synthetic private provider text"}}`
				}
				return &http.Response{
					StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: request,
				}, nil
			})})),
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request := LanguageRequest{Messages: []LanguageMessage{{Role: "user", Content: "small test"}}}
	failed, err := provider.Complete(ctx, request)
	var apiErr *providerHTTPError
	if !errors.As(err, &apiErr) || apiErr.status != http.StatusTooManyRequests ||
		strings.Contains(err.Error(), "synthetic private") || failed.ReservedTokens <= 1200 {
		t.Fatalf("unexpected sanitized 429 response: %v %v", err, failed.ReservedTokens)
	}
	code, message := llmFailureDetails(err)
	if code != "llm_rate_limited" || !strings.Contains(message, "tokens per minute") || strings.Contains(message, "synthetic private") {
		t.Fatalf("unexpected public rate-limit details: %q %q", code, message)
	}
	for range 2 {
		response, err := provider.Complete(ctx, request)
		if err != nil || response.TokenWait != 0 || response.CachedInputTokens == nil || *response.CachedInputTokens != 95 {
			t.Fatalf("request was not immediately admitted after usage accounting: %+v %v", response.evidence(), err)
		}
	}
	var total int64
	for _, debit := range provider.budget.recent {
		total += debit.tokens
	}
	if calls != 3 || total != 90 {
		t.Fatalf("provider calls=%d counted tokens=%d", calls, total)
	}
}

func TestSDKProviderTokenBudgetDefaultsAndDisable(t *testing.T) {
	t.Setenv("GROQ_API_KEY", "fixture")
	groq, err := NewGroqProvider(LLMConfig{})
	if err != nil || groq.budget == nil || groq.budget.limit != 7500 {
		t.Fatalf("Groq default token budget was not configured: %v", err)
	}
	disabled := 0
	groq, err = NewGroqProvider(LLMConfig{TokensPerMinute: &disabled})
	if err != nil || groq.budget != nil {
		t.Fatalf("explicit zero did not disable token admission: %v", err)
	}
	alternate, err := NewGroqProvider(LLMConfig{Provider: "openai-compatible"})
	if err != nil || alternate.budget != nil {
		t.Fatalf("alternate provider should have no default limiter: %v", err)
	}
}
