package evaluation

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"vending/internal/observability"
)

func TestGroqCommercialSmoke(t *testing.T) {
	if os.Getenv("VENDING_LLM_SMOKE") != "1" {
		t.Skip("enable the opt-in Groq network smoke test with VENDING_LLM_SMOKE=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	trace := observability.NewTrace("live-provider-smoke", 1)
	ctx = trace.Context(ctx)
	provider, err := NewGroqProvider(LLMConfig{Model: os.Getenv("VENDING_LLM_MODEL")})
	if err != nil {
		t.Fatal(err)
	}
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	collect := func(AgentEvidence) error { return nil }
	input := inventoryPromptFixture(t, &AgentEligibility{Procurement: true})
	result, err := agents.Evaluate(ctx, input, collect)
	if err != nil || len(result.Pricing) != 5 {
		t.Fatalf("Groq structured procurement with backend-supplied inventory failed: %v", err)
	}
	lessons, err := agents.Feedback(ctx, json.RawMessage(`{"machine":{"successful_purchases":3,"observed_profit_minor":1200},"sku_observations":[]}`), collect)
	if err != nil || len(lessons) == 0 || lessons[0].SKUID != "" {
		t.Fatalf("Groq strict feedback request did not produce machine evidence: %v", err)
	}
	usageByRole := make(map[string]int64)
	for _, span := range trace.Spans() {
		if span.StepName == "llm_call" && span.Status == observability.SpanCompleted && span.ParentSpanID != "" && span.Metadata.OutputTokens > 0 {
			if span.Metadata.AvailableTools != 0 || span.Metadata.ToolCalls != 0 {
				t.Fatal("commercial request unexpectedly used tool discovery")
			}
			usageByRole[span.AgentName] += span.Metadata.InputTokens
		}
	}
	if usageByRole[AgentProcurement] == 0 || usageByRole[AgentFeedback] == 0 {
		t.Fatalf("Groq request spans missed token usage for a role: %+v", usageByRole)
	}
	t.Logf("observed input tokens by role: %+v", usageByRole)
}

func TestGroqSpecialistPipelineSmoke(t *testing.T) {
	if os.Getenv("VENDING_LLM_SMOKE") != "1" {
		t.Skip("enable the opt-in Groq network smoke test with VENDING_LLM_SMOKE=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 210*time.Second)
	defer cancel()
	provider, err := NewGroqProvider(LLMConfig{Model: os.Getenv("VENDING_LLM_MODEL")})
	if err != nil {
		t.Fatal(err)
	}
	agents, err := NewCommercialAgents(provider, AgentWeights{})
	if err != nil {
		t.Fatal(err)
	}
	input := inventoryPromptFixture(t, nil)
	counts := make(map[string]int)
	inputTokens, outputTokens, cachedTokens := int64(0), int64(0), int64(0)
	result, err := agents.Evaluate(ctx, input, func(ev AgentEvidence) error {
		counts[ev.StepType]++
		usage, ok := ev.Output.(responseEvidence)
		if ok && usage.InputTokens != nil {
			inputTokens += *usage.InputTokens
			outputTokens += *usage.OutputTokens
		}
		if ok && usage.CachedInputTokens != nil {
			cachedTokens += *usage.CachedInputTokens
		}
		return nil
	})
	t.Logf("stage counts %v, input tokens %d, output tokens %d, cached input tokens %d", counts, inputTokens, outputTokens, cachedTokens)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Pricing) != 5 || (counts["agent_handoff"] != 1 && counts["agent_handoff"] != 3) ||
		counts["reconciliation"] != 1 || counts["tool_call"] != 0 {
		t.Fatal("Groq completed without the expected combined plan and handoffs")
	}
}
