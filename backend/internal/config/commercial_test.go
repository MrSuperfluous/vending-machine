package config

import (
	"strings"
	"testing"
	"time"

	"vending/internal/evaluation"
)

func TestCommercialOverridesRetainDefaults(t *testing.T) {
	t.Setenv("VENDING_DECISION_PROVIDER", "fixture")
	t.Setenv("VENDING_LLM_JSON_MODE", "strict")
	t.Setenv("VENDING_LLM_TIMEOUT", "3s")
	t.Setenv("VENDING_ATTEMPT_TIMEOUT", "8s")
	t.Setenv("VENDING_LEASE_DURATION", "10s")
	t.Setenv("VENDING_COMMERCIAL_POLICY_JSON", `{"gate":{"inventory_units":1},"window_hours":48}`)
	t.Setenv("VENDING_AGENT_WEIGHTS_JSON", `{"margin":{"profitability":45,"history":0}}`)

	var cfg Config
	if err := parseCommercial(&cfg); err != nil {
		t.Fatal(err)
	}
	policy := evaluation.DefaultPolicy()
	policy.Gate.InventoryUnits, policy.WindowHours = 1, 48
	weights := evaluation.DefaultAgentWeights()
	weights.Margin.Profitability, weights.Margin.History = 45, 0

	if cfg.Policy != policy || cfg.Weights != weights {
		t.Fatalf("partial override changed unrelated settings: policy %+v, weights %+v", cfg.Policy, cfg.Weights)
	}
	if cfg.LLM.Provider != "fixture" || cfg.LLM.Timeout != 3*time.Second ||
		cfg.AttemptTimeout != 8*time.Second || cfg.LeaseDuration != 10*time.Second {
		t.Fatalf("unexpected provider or worker configuration: %+v", cfg)
	}
}

func TestOverrideRejectsUnknownFieldsAndTrailingValues(t *testing.T) {
	const name = "VENDING_COMMERCIAL_POLICY_JSON"
	for _, value := range []string{`{"gate":{"inventroy_units":1}}`, `{} {}`, `null`} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(name, value)
			policy := evaluation.DefaultPolicy()
			err := overrideJSON(name, &policy)
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("expected configuration error, got %v", err)
			}
		})
	}
}

func TestProviderTokenBudgetOverride(t *testing.T) {
	const name = "VENDING_LLM_TOKENS_PER_MINUTE"
	t.Setenv(name, "0")
	cfg, err := parseLLM()
	if err != nil || cfg.TokensPerMinute == nil || *cfg.TokensPerMinute != 0 {
		t.Fatalf("explicit disable was not retained: %v", err)
	}
	for _, value := range []string{"-1", "many"} {
		t.Setenv(name, value)
		if _, err := parseLLM(); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("invalid token budget accepted: %v", err)
		}
	}
}
