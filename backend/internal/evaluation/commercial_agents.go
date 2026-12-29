package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"vending/internal/observability"
	"vending/skills"
)

type CommercialAgents struct {
	provider LanguageProvider
	prompts  map[string]string
	weights  map[string]PriorityWeights
	version  string
}

func NewCommercialAgents(provider LanguageProvider, weights AgentWeights) (*CommercialAgents, error) {
	if provider == nil {
		return nil, errors.New("commercial LLM provider is required")
	}
	priorities, err := configuredWeights(weights)
	if err != nil {
		return nil, err
	}
	common, err := skills.Files.ReadFile("common.md")
	if err != nil {
		return nil, fmt.Errorf("load common commercial skill: %w", err)
	}
	prompts := make(map[string]string, 4)
	for _, role := range []string{AgentMargin, AgentPromotion, AgentProcurement, AgentFeedback} {
		skill, err := skills.Files.ReadFile(role + ".md")
		if err != nil {
			return nil, fmt.Errorf("load %s commercial skill: %w", role, err)
		}
		prompts[role] = string(skill)
		if role != AgentFeedback {
			prompts[role] = string(common) + "\n" + prompts[role]
		}
	}
	version, err := agentVersion(provider.Version(), prompts, priorities)
	if err != nil {
		return nil, err
	}
	return &CommercialAgents{provider: provider, prompts: prompts, weights: priorities, version: version}, nil
}

func DefaultAgentWeights() AgentWeights {
	return AgentWeights{
		Margin:      PriorityWeights{Profitability: 40, Demand: 30, Expiry: 15, Inventory: 10, History: 5},
		Promotion:   PriorityWeights{Profitability: 25, Demand: 25, Expiry: 35, Inventory: 10, History: 5},
		Procurement: PriorityWeights{Profitability: 25, Demand: 30, Expiry: 15, Inventory: 20, History: 10},
	}
}

func configuredWeights(weights AgentWeights) (map[string]PriorityWeights, error) {
	defaults := DefaultAgentWeights()
	result := map[string]PriorityWeights{
		AgentMargin: defaults.Margin, AgentPromotion: defaults.Promotion, AgentProcurement: defaults.Procurement,
	}
	for role, value := range map[string]PriorityWeights{
		AgentMargin: weights.Margin, AgentPromotion: weights.Promotion, AgentProcurement: weights.Procurement,
	} {
		if value == (PriorityWeights{}) {
			continue
		}
		asList := []int{value.Profitability, value.Demand, value.Expiry, value.Inventory, value.History}
		sum := 0
		for _, weight := range asList {
			if weight < 0 || weight > 100 {
				return nil, fmt.Errorf("each %s weight must be between 0 and 100", role)
			}
			sum += weight
		}
		if sum != 100 {
			return nil, fmt.Errorf("%s weights must sum to 100", role)
		}
		result[role] = value
	}
	return result, nil
}

func agentVersion(model string, prompts map[string]string, priorities map[string]PriorityWeights) (string, error) {
	content, err := json.Marshal(struct {
		Prompts    map[string]string
		Priorities map[string]PriorityWeights
		Version    string
	}{prompts, priorities, "commercial-v2"})
	if err != nil {
		return "", fmt.Errorf("encode commercial skill version: %w", err)
	}
	digest := sha256.Sum256(content)
	return model + "/" + hex.EncodeToString(digest[:8]), nil
}

func (a *CommercialAgents) Mode() string    { return a.provider.Mode() }
func (a *CommercialAgents) Version() string { return a.version }

func (a *CommercialAgents) Evaluate(ctx context.Context, input AgentInput, emit func(AgentEvidence) error) (Recommendations, error) {
	if err := verifyAgentInput(input); err != nil {
		return Recommendations{}, err
	}
	var requests []roleRequest
	if input.Eligibility == nil || input.Eligibility.Margin {
		requests = append(requests, roleRequest{Role: AgentMargin, Phase: "initial", Input: input})
	}
	if input.Eligibility == nil || input.Eligibility.Promotion {
		requests = append(requests, roleRequest{Role: AgentPromotion, Phase: "initial", Input: input})
	}
	pricing, err := a.runPricingRoles(ctx, requests, roleReply{}, emit)
	if err != nil {
		return Recommendations{}, err
	}
	if pricingOverlaps(input.CurrentPricing, pricing.Margin.SKUs, pricing.Promotion.SKUs) {
		review := []roleRequest{
			{Role: AgentMargin, Phase: "review_peer", Input: input, Own: pricing.Margin, Peer: pricing.Promotion},
			{Role: AgentPromotion, Phase: "review_peer", Input: input, Own: pricing.Promotion, Peer: pricing.Margin},
		}
		if err := recordHandoffs(ctx, review, emit); err != nil {
			return Recommendations{}, err
		}
		pricing, err = a.runPricingRoles(ctx, review, pricing, emit)
		if err != nil {
			return Recommendations{}, err
		}
	}
	rec, err := reconcile(ctx, input, pricing.Margin, pricing.Promotion, nil, emit)
	if err != nil || (input.Eligibility != nil && !input.Eligibility.Procurement) {
		return rec, err
	}
	return a.reviseProcurement(ctx, input, rec, nil, nil, emit)
}

func pricingOverlaps(current map[string]CurrentPrice, margin []marginAdvice, promotion []promoAdvice) bool {
	for _, price := range margin {
		if !price.ChangePrice || price.SellingPriceMinor == current[price.SKUID].SellingPriceMinor {
			continue
		}
		for _, promo := range promotion {
			if promo.SKUID == price.SKUID && promo.ChangePromotion {
				return true
			}
		}
	}
	return false
}

func (a *CommercialAgents) runPricingRoles(ctx context.Context, requests []roleRequest, previous roleReply, emit evidenceWriter) (roleReply, error) {
	if len(requests) == 0 {
		return previous, nil
	}
	replies, err := a.runRoles(ctx, requests, emit)
	if err != nil {
		return roleReply{}, err
	}
	for index, request := range requests {
		switch request.Role {
		case AgentMargin:
			previous.Margin = replies[index].Margin
		case AgentPromotion:
			previous.Promotion = replies[index].Promotion
		}
	}
	return previous, nil
}

func verifyAgentInput(input AgentInput) error {
	if len(input.SKUIDs) != 5 || !json.Valid(input.Context) {
		return errors.New("commercial agents require a complete five-SKU snapshot")
	}
	seen := make(map[string]bool, len(input.SKUIDs))
	for _, id := range input.SKUIDs {
		_, hasPrice := input.CurrentPricing[id]
		if id == "" || !hasPrice || seen[id] {
			return errors.New("commercial agents require distinct SKU identities with current prices")
		}
		seen[id] = true
	}
	return nil
}

type roleEvent struct {
	index int
	reply roleReply
	err   error
	step  *AgentEvidence
	saved chan error
}

func (a *CommercialAgents) runRoles(ctx context.Context, requests []roleRequest, emit evidenceWriter) (replies []roleReply, err error) {
	ctx, dispatch := observability.StartSpan(ctx, "parallel_agents")
	defer func() { dispatch.EndError(err, observability.SpanMetadata{}) }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan roleEvent)
	for index, request := range requests {
		go func(index int, request roleRequest) {
			saved := make(chan error)
			reply, err := a.callAgent(ctx, request, func(evidence AgentEvidence) error {
				events <- roleEvent{index: index, step: &evidence, saved: saved}
				return <-saved
			})
			events <- roleEvent{index: index, reply: reply, err: err}
		}(index, request)
	}
	replies = make([]roleReply, len(requests))
	var roleFailure, persistenceFailure error
	for remaining := len(requests); remaining > 0; {
		event := <-events
		if event.step != nil {
			if persistenceFailure == nil {
				persistenceFailure = emit(*event.step)
				if persistenceFailure != nil {
					cancel()
				}
			}
			event.saved <- persistenceFailure
			continue
		}
		remaining--
		replies[event.index] = event.reply
		if event.err != nil && roleFailure == nil {
			roleFailure = &agentFailure{role: requests[event.index].Role, phase: requests[event.index].Phase, cause: event.err}
		}
	}
	if persistenceFailure != nil {
		return nil, persistenceFailure
	}
	return replies, roleFailure
}

func recordHandoffs(ctx context.Context, requests []roleRequest, emit evidenceWriter) error {
	for _, request := range requests {
		_, handoff := observability.StartAgentSpan(ctx, request.Role, "agent_handoff")
		err := emit(AgentEvidence{StepType: "agent_handoff", Agent: request.Role,
			Input:  map[string]any{"phase": request.Phase},
			Output: map[string]any{"recommendation": request.Peer, "combined_pricing": request.Pricing}})
		handoff.EndError(err, observability.SpanMetadata{Operation: request.Phase})
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *CommercialAgents) reviseProcurement(ctx context.Context, input AgentInput, rec Recommendations,
	old *specialistResponse[OrderRecommendation], issues []ValidationIssue, emit evidenceWriter) (Recommendations, error) {
	request := roleRequest{Role: AgentProcurement, Phase: "review_combined_pricing", Input: input,
		Pricing: rec.Pricing, Validation: issues}
	if old != nil {
		request.Own = old
	}
	if len(issues) > 0 {
		request.Phase = "correct_validation"
	}
	if err := recordHandoffs(ctx, []roleRequest{request}, emit); err != nil {
		return Recommendations{}, err
	}
	final, err := a.callAgent(ctx, request, emit)
	if err != nil {
		return Recommendations{}, fmt.Errorf("final procurement recommendation: %w", err)
	}
	rec.ProcurementSummary = final.Procurement.Summary
	rec.Order = make([]OrderRecommendation, 0, len(final.Procurement.SKUs))
	for _, item := range final.Procurement.SKUs {
		if item.Qty != 0 {
			rec.Order = append(rec.Order, item)
		}
	}
	return rec, nil
}
