package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"

	"vending/internal/observability"
)

const (
	groqEndpoint      = "https://api.groq.com/openai/v1"
	defaultModel      = "openai/gpt-oss-120b"
	defaultLLMTimeout = 25 * time.Second
)

type SDKProvider struct {
	service openai.ChatCompletionService
	config  LLMConfig
	budget  *tokenBudget
}

type providerHTTPError struct {
	status     int
	retryAfter time.Duration
	quota      string
}

func (err *providerHTTPError) Error() string {
	return fmt.Sprintf("commercial LLM returned HTTP status %d", err.status)
}

func NewGroqProvider(config LLMConfig) (*SDKProvider, error) {
	var err error
	config, err = providerDefaults(config)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(os.Getenv("GROQ_API_KEY"))
	if key == "" {
		return nil, errors.New("Groq API credential is unavailable")
	}
	service := openai.NewChatCompletionService(option.WithAPIKey(key),
		option.WithBaseURL(config.BaseURL), option.WithMaxRetries(0),
		option.WithRequestTimeout(config.Timeout), option.WithHTTPClient(&http.Client{
			Timeout: config.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}))
	limit := 0
	if config.TokensPerMinute != nil {
		limit = *config.TokensPerMinute
	} else if config.Provider == "groq" {
		limit = defaultGroqTokensPerMinute
	}
	return &SDKProvider{service: service, config: config, budget: newTokenBudget(int64(limit), time.Minute)}, nil
}

func providerDefaults(config LLMConfig) (LLMConfig, error) {
	if config.Provider == "" {
		config.Provider = "groq"
	}
	if config.Provider != "groq" && config.Provider != "openai-compatible" {
		return LLMConfig{}, errors.New("unsupported commercial LLM provider")
	}
	if config.Model == "" {
		config.Model = defaultModel
	}
	if config.BaseURL == "" {
		config.BaseURL = groqEndpoint
	}
	endpoint, err := url.Parse(config.BaseURL)
	if err != nil || endpoint.User != nil || endpoint.Hostname() == "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return LLMConfig{}, errors.New("invalid commercial LLM endpoint")
	}
	local := endpoint.Hostname() == "localhost" || endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1"
	if endpoint.Scheme != "https" && !(local && endpoint.Scheme == "http") {
		return LLMConfig{}, errors.New("commercial LLM endpoint requires HTTPS outside localhost")
	}
	if config.JSONMode == "" {
		config.JSONMode = "strict"
	}
	if config.JSONMode != "strict" && config.JSONMode != "object" {
		return LLMConfig{}, errors.New("commercial LLM JSON mode must be strict or object")
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultLLMTimeout
	}
	if config.TokensPerMinute != nil && *config.TokensPerMinute < 0 {
		return LLMConfig{}, errors.New("commercial LLM token budget cannot be negative")
	}
	return config, nil
}

func (p *SDKProvider) Mode() string { return p.config.Provider }

func (p *SDKProvider) Version() string { return p.config.Model + "/" + p.config.JSONMode }

func (p *SDKProvider) Complete(ctx context.Context, request LanguageRequest) (LanguageResponse, error) {
	if request.Schema != nil && len(request.Tools) > 0 {
		return LanguageResponse{}, errors.New("structured responses and tool research require separate requests")
	}
	messages := request.Messages
	if request.Schema != nil && p.config.JSONMode == "object" {
		schema, err := userMessage(map[string]any{"output_schema": request.Schema.Shape})
		if err != nil {
			return LanguageResponse{}, err
		}
		messages = append(messages[:len(messages):len(messages)], schema)
	}
	maxTokens := int64(1200)
	if len(request.Tools) > 0 {
		maxTokens = 384
	}
	if request.Schema != nil && request.Schema.Name == "commercial_feedback" {
		maxTokens = 1800
	}
	params := openai.ChatCompletionNewParams{
		Model:               shared.ChatModel(p.config.Model),
		MaxCompletionTokens: openai.Int(maxTokens),
	}
	var opts []option.RequestOption
	if p.config.Provider == "groq" && strings.HasPrefix(p.config.Model, "openai/gpt-oss-") {
		params.ReasoningEffort = shared.ReasoningEffortLow
		opts = append(opts, option.WithJSONSet("include_reasoning", false))
	}
	params.Messages = sdkMessages(messages)
	if request.Schema != nil {
		params.ResponseFormat = p.responseFormat(*request.Schema)
	}
	for _, tool := range request.Tools {
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{
			Name: tool.Name, Description: openai.String(tool.Description),
			Parameters: openai.FunctionParameters{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		}))
	}
	return p.send(ctx, params, maxTokens, opts...)
}

func (p *SDKProvider) send(ctx context.Context, params openai.ChatCompletionNewParams, completionCap int64,
	opts ...option.RequestOption) (LanguageResponse, error) {
	var estimate int64
	if p.budget != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return LanguageResponse{}, errors.New("commercial LLM request could not be encoded")
		}
		estimate = (int64(len(encoded))+2)/3 + 64 + completionCap
	}
	budgetCtx, admission := observability.StartSpan(ctx, "llm_token_budget_admission")
	debit, waited, err := p.budget.reserve(budgetCtx, estimate)
	admission.EndError(err, observability.SpanMetadata{})
	evidence := LanguageResponse{TokenWait: waited}
	if err != nil {
		return evidence, fmt.Errorf("admit commercial LLM request: %w", err)
	}
	if debit != nil {
		evidence.ReservedTokens = debit.tokens
	}
	if err := ctx.Err(); err != nil {
		p.budget.settle(debit, 0)
		return evidence, fmt.Errorf("commercial LLM request: %w", err)
	}
	metadata := observability.SpanMetadata{
		Operation: "chat_completion", Provider: p.Mode(), Model: p.config.Model,
		MessageCount: len(params.Messages), AvailableTools: len(params.Tools),
	}
	callCtx, call := observability.StartSpanWithMetadata(ctx, "llm_call", metadata)
	var rawResponse *http.Response
	reply, err := p.service.New(callCtx, params, append(opts, option.WithResponseInto(&rawResponse))...)
	if rawResponse != nil {
		metadata.HTTPStatus = rawResponse.StatusCode
	}
	if err != nil {
		var apiError *openai.Error
		if errors.As(err, &apiError) && apiError.StatusCode == http.StatusTooManyRequests {
			p.budget.settle(debit, 0)
		}
		err = safeProviderError(ctx, err)
		finishLLMCall(call, evidence, err, metadata)
		return evidence, err
	}
	response := usageEvidence(reply)
	response.TokenWait, response.ReservedTokens = evidence.TokenWait, evidence.ReservedTokens
	if response.TokenUsageOK {
		cached := int64(0)
		if p.config.Provider == "groq" && response.CachedInputTokens != nil {
			cached = *response.CachedInputTokens
		}
		p.budget.settleUsage(debit, response.InputTokens, response.OutputTokens, cached)
	}
	response, err = languageResponse(reply, response)
	finishLLMCall(call, response, err, metadata)
	return response, err
}

func (p *SDKProvider) responseFormat(schema OutputSchema) openai.ChatCompletionNewParamsResponseFormatUnion {
	if p.config.JSONMode == "object" {
		return openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONObject: &shared.ResponseFormatJSONObjectParam{}}
	}
	return openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
		JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
			Name: schema.Name, Strict: openai.Bool(true), Schema: schema.Shape,
		},
	}}
}

func sdkMessages(messages []LanguageMessage) []openai.ChatCompletionMessageParamUnion {
	converted := make([]openai.ChatCompletionMessageParamUnion, 0, len(messages))
	for _, source := range messages {
		switch source.Role {
		case "system":
			converted = append(converted, openai.SystemMessage(source.Content))
		case "assistant":
			message := openai.AssistantMessage(source.Content)
			for _, call := range source.ToolCalls {
				message.OfAssistant.ToolCalls = append(message.OfAssistant.ToolCalls,
					openai.ChatCompletionMessageToolCallUnionParam{OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
						ID: call.ID, Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: call.Name, Arguments: call.Arguments},
					}})
			}
			converted = append(converted, message)
		case "tool":
			converted = append(converted, openai.ToolMessage(source.Content, source.ToolCallID))
		default:
			converted = append(converted, openai.UserMessage(source.Content))
		}
	}
	return converted
}

func usageEvidence(reply *openai.ChatCompletion) LanguageResponse {
	response := LanguageResponse{
		InputTokens: reply.Usage.PromptTokens, OutputTokens: reply.Usage.CompletionTokens,
		TokenUsageOK: reply.Usage.JSON.PromptTokens.Valid() && reply.Usage.JSON.CompletionTokens.Valid(),
	}
	if usage := reply.Usage.PromptTokensDetails; usage.JSON.CachedTokens.Valid() {
		response.CachedInputTokens = &usage.CachedTokens
	}
	return response
}

func languageResponse(reply *openai.ChatCompletion, response LanguageResponse) (LanguageResponse, error) {
	if len(reply.Choices) != 1 {
		return response, errors.New("commercial LLM returned an unexpected number of choices")
	}
	choice := reply.Choices[0]
	if choice.Message.Refusal != "" || (choice.FinishReason != "stop" && choice.FinishReason != "tool_calls") {
		return response, errors.New("commercial LLM did not complete its response")
	}
	response.Text = choice.Message.Content
	for _, tool := range choice.Message.ToolCalls {
		if tool.Type != "function" {
			return response, errors.New("commercial LLM returned an unsupported tool type")
		}
		f := tool.AsFunction()
		response.ToolCalls = append(response.ToolCalls, ToolRequest{ID: f.ID, Name: f.Function.Name, Arguments: f.Function.Arguments})
	}
	return response, nil
}

func safeProviderError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("commercial LLM request: %w", ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("commercial LLM request: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("commercial LLM request: %w", context.Canceled)
	}
	var apiError *openai.Error
	if errors.As(err, &apiError) {
		httpError := &providerHTTPError{status: apiError.StatusCode}
		if apiError.StatusCode == http.StatusTooManyRequests {
			httpError.quota = rateLimitQuota(apiError.Message)
			httpError.retryAfter = 5 * time.Second
			if apiError.Response != nil {
				httpError.retryAfter = parseRetryAfter(apiError.Response.Header.Get("Retry-After"), time.Now())
			}
		}
		return httpError
	}
	return errors.New("commercial LLM transport failed")
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
		return max(500*time.Millisecond, time.Duration(min(seconds, float64((1<<63-1)/time.Second))*float64(time.Second)))
	}
	if stamp, err := http.ParseTime(value); err == nil {
		return max(500*time.Millisecond, stamp.Sub(now))
	}
	return 5 * time.Second
}
