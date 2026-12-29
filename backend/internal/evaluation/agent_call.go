package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"vending/internal/observability"
)

type roleRequest struct {
	Role       string
	Phase      string
	Input      AgentInput
	Own        any
	Peer       any
	Pricing    []PriceRecommendation
	Validation []ValidationIssue
}

type roleReply struct {
	Margin      specialistResponse[marginAdvice]
	Promotion   specialistResponse[promoAdvice]
	Procurement specialistResponse[OrderRecommendation]
}

type evidenceWriter func(AgentEvidence) error

func userMessage(value any) (LanguageMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return LanguageMessage{}, fmt.Errorf("encode agent inputs: %w", err)
	}
	return LanguageMessage{Role: "user", Content: string(raw)}, nil
}

func (a *CommercialAgents) callAgent(ctx context.Context, request roleRequest, emit evidenceWriter) (reply roleReply, err error) {
	ctx, execution := observability.StartAgentSpan(ctx, request.Role, "agent_execution")
	started := time.Now()
	target := reply.target(request.Role)
	defer func() {
		evidence := AgentEvidence{StepType: "agent_execution", Agent: request.Role, DurationMS: time.Since(started).Milliseconds(),
			Input: map[string]any{"phase": request.Phase, "weights": a.weights[request.Role], "validation": request.Validation}}
		if err != nil {
			evidence.ErrorCode = "agent_response_failed"
			evidence.ErrorMessage = agentFailureMessage(request.Role, request.Phase, err, "The specialist could not produce a usable recommendation. See the preceding stage for details.")
		} else {
			evidence.Output = target
		}
		execution.EndError(err, observability.SpanMetadata{Operation: request.Phase, ErrorCode: evidence.ErrorCode})
		if recordErr := emit(evidence); recordErr != nil {
			err = recordErr
		}
	}()
	prompt := a.buildPrompt(request)
	message, err := userMessage(prompt)
	if err != nil {
		return reply, err
	}
	messages := []LanguageMessage{{Role: "system", Content: a.prompts[request.Role]}, message}
	err = a.structured(ctx, request.Role, request.Phase, messages, target, emit)
	if err == nil {
		err = verifyCoverage(request.Input.SKUIDs, reply.ids(request.Role))
	}
	return reply, err
}

func (a *CommercialAgents) buildPrompt(request roleRequest) any {
	var procurement json.RawMessage
	if request.Role == AgentProcurement {
		procurement = request.Input.ProcurementEvidence
	}
	pricing := slices.DeleteFunc(slices.Clone(request.Pricing), func(price PriceRecommendation) bool {
		return !price.ChangePrice && !price.ChangePromotion
	})
	return struct {
		Phase       string                `json:"phase"`
		SKUIDs      []string              `json:"evaluate_exactly_these_skus"`
		Priorities  PriorityWeights       `json:"priority_weights_percent"`
		Context     json.RawMessage       `json:"evaluation_context"`
		Procurement json.RawMessage       `json:"procurement_evidence,omitempty"`
		Own         any                   `json:"your_earlier_recommendation,omitempty"`
		Peer        any                   `json:"other_specialist_recommendation,omitempty"`
		Pricing     []PriceRecommendation `json:"combined_pricing_strategy,omitempty"`
		Validation  []ValidationIssue     `json:"correct_these_validation_issues,omitempty"`
	}{
		request.Phase, request.Input.SKUIDs, a.weights[request.Role], request.Input.Context, procurement,
		changedAdvice(request.Own), changedAdvice(request.Peer), pricing, request.Validation,
	}
}

func changedAdvice(value any) any {
	switch advice := value.(type) {
	case specialistResponse[marginAdvice]:
		advice.SKUs = slices.DeleteFunc(slices.Clone(advice.SKUs), func(sku marginAdvice) bool { return !sku.ChangePrice })
		return advice
	case specialistResponse[promoAdvice]:
		advice.SKUs = slices.DeleteFunc(slices.Clone(advice.SKUs), func(sku promoAdvice) bool { return !sku.ChangePromotion })
		return advice
	case *specialistResponse[OrderRecommendation]:
		if advice == nil {
			return nil
		}
		result := *advice
		result.SKUs = slices.DeleteFunc(slices.Clone(advice.SKUs), func(sku OrderRecommendation) bool { return sku.Qty == 0 })
		return result
	default:
		return value
	}
}

func (r *roleReply) target(role string) any {
	switch role {
	case AgentMargin:
		return &r.Margin
	case AgentPromotion:
		return &r.Promotion
	default:
		return &r.Procurement
	}
}

func (r roleReply) ids(role string) []string {
	var ids []string
	switch role {
	case AgentMargin:
		for _, sku := range r.Margin.SKUs {
			ids = append(ids, sku.SKUID)
		}
	case AgentPromotion:
		for _, sku := range r.Promotion.SKUs {
			ids = append(ids, sku.SKUID)
		}
	case AgentProcurement:
		for _, sku := range r.Procurement.SKUs {
			ids = append(ids, sku.SKUID)
		}
	}
	return ids
}

func verifyCoverage(required, actual []string) error {
	if len(required) != len(actual) {
		return errors.New("specialist did not evaluate each required SKU")
	}
	seen := make(map[string]bool, len(required))
	for _, id := range required {
		seen[id] = false
	}
	for _, id := range actual {
		visited, exists := seen[id]
		if !exists || visited {
			return errors.New("specialist returned an unknown or duplicate SKU")
		}
		seen[id] = true
	}
	return nil
}

func (a *CommercialAgents) structured(ctx context.Context, role, phase string, messages []LanguageMessage, target any, emit evidenceWriter) error {
	schema := schemaFor(role)
	const direct = "Return only the schema's JSON object."
	messages = append(messages, LanguageMessage{Role: "user", Content: direct})
	response, err := a.complete(ctx, role, phase, LanguageRequest{Messages: messages, Schema: &schema}, emit)
	if err != nil {
		return err
	}
	parseStarted := time.Now()
	_, parse := observability.StartAgentSpan(ctx, role, "structured_output")
	err = decodeStructured(response, schema, target)
	evidence := AgentEvidence{StepType: "structured_output", Agent: role, DurationMS: time.Since(parseStarted).Milliseconds(),
		Input: map[string]any{"phase": phase, "schema": schema.Name}}
	if err != nil {
		evidence.ErrorCode = "invalid_structured_response"
		evidence.ErrorMessage = fmt.Sprintf("%s (%s): The model response did not match the required %s schema.", role, phase, schema.Name)
	}
	parse.EndError(err, observability.SpanMetadata{Operation: phase, ErrorCode: evidence.ErrorCode})
	if recordErr := emit(evidence); recordErr != nil {
		return recordErr
	}
	return err
}

func (a *CommercialAgents) complete(ctx context.Context, role, phase string, request LanguageRequest, emit evidenceWriter) (LanguageResponse, error) {
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		response, err := a.callOnce(ctx, role, phase, request, attempt, emit)
		if attempt == maxAttempts || ctx.Err() != nil {
			return response, err
		}
		delay := requestRetryDelay(err, attempt)
		if delay <= 0 {
			return response, err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return response, err
		}

		waitCtx, wait := observability.StartAgentSpan(ctx, role, "llm_retry_wait")
		started := time.Now()
		waitErr := waitForRetry(waitCtx, delay)
		wait.EndError(waitErr, observability.SpanMetadata{Operation: phase})
		evidence := AgentEvidence{StepType: "llm_retry_wait", Agent: role, DurationMS: time.Since(started).Milliseconds(),
			Input: map[string]any{"phase": phase, "request_attempt": attempt + 1, "backoff_ms": delay.Milliseconds()}}
		if waitErr != nil {
			evidence.ErrorCode = "llm_wait_cancelled"
			evidence.ErrorMessage = agentFailureMessage(role, phase, waitErr, "The wait before retrying ended early.")
		}
		if err := emit(evidence); err != nil {
			return LanguageResponse{}, err
		}
		if waitErr != nil {
			return LanguageResponse{}, waitErr
		}
	}
}

func (a *CommercialAgents) callOnce(ctx context.Context, role, phase string, request LanguageRequest, attempt int,
	emit evidenceWriter) (LanguageResponse, error) {
	// The SDK traces the real transport inside Complete, after token admission.
	// Other providers use their Complete method as the call boundary.
	_, tracesTransport := a.provider.(*SDKProvider)
	step := "llm_call"
	if tracesTransport {
		step = "llm_request"
	}
	ctx, call := observability.StartAgentSpan(ctx, role, step)
	started := time.Now()
	response, err := a.provider.Complete(ctx, request)
	duration := time.Since(started)
	if tracesTransport {
		call.EndError(err, observability.SpanMetadata{Operation: phase})
	} else {
		finishLLMCall(call, response, err, observability.SpanMetadata{Operation: phase, Provider: a.Mode()})
	}
	if response.TokenWait > 0 {
		wait := AgentEvidence{StepType: "llm_token_budget_wait", Agent: role, DurationMS: response.TokenWait.Milliseconds(),
			Input: map[string]any{"phase": phase, "request_attempt": attempt}}
		cancelled := response.ReservedTokens == 0 && err != nil
		if cancelled {
			wait.ErrorCode = "llm_wait_cancelled"
			wait.ErrorMessage = agentFailureMessage(role, phase, err, "The wait for the local token budget ended early.")
		}
		if recordErr := emit(wait); recordErr != nil {
			return LanguageResponse{}, recordErr
		}
		if cancelled {
			return response, err
		}
	}
	ev := AgentEvidence{StepType: "llm_call", Agent: role, DurationMS: max(0, duration-response.TokenWait).Milliseconds(),
		Input: map[string]any{"phase": phase, "provider": a.Mode(), "provider_version": a.provider.Version(),
			"tools_enabled": len(request.Tools) > 0, "request_attempt": attempt}}
	usage := response.evidence()
	if err != nil {
		code, message := llmFailureDetails(err)
		ev.ErrorCode = code
		ev.ErrorMessage = fmt.Sprintf("%s (%s), %s: %s", role, phase, a.provider.Version(), message)
		var status *providerHTTPError
		if errors.As(err, &status) {
			usage.HTTPStatus = status.status
		}
	}
	ev.Output = usage
	if recordErr := emit(ev); recordErr != nil {
		return LanguageResponse{}, recordErr
	}
	return response, err
}

func finishLLMCall(span *observability.ActiveSpan, response LanguageResponse, err error, metadata observability.SpanMetadata) {
	metadata.ToolCalls = len(response.ToolCalls)
	if response.TokenUsageOK {
		metadata.InputTokens = response.InputTokens
		metadata.OutputTokens = response.OutputTokens
		if response.CachedInputTokens != nil {
			metadata.CachedInputTokens = *response.CachedInputTokens
		}
	}
	if err != nil {
		var status *providerHTTPError
		isHTTPError := errors.As(err, &status)
		if isHTTPError {
			metadata.HTTPStatus = status.status
		}
		switch {
		case isHTTPError && status.status == http.StatusTooManyRequests:
			metadata.ErrorCode = "llm_rate_limited"
		case errors.Is(err, context.DeadlineExceeded):
			metadata.ErrorCode = "llm_timeout"
		case errors.Is(err, context.Canceled):
			metadata.ErrorCode = "llm_cancelled"
		default:
			metadata.ErrorCode = "llm_request_failed"
		}
	}
	span.EndError(err, metadata)
}
