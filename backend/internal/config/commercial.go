package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"vending/internal/evaluation"
)

func parseCommercial(cfg *Config) error {
	var err error
	cfg.LLM, err = parseLLM()
	if err != nil {
		return err
	}
	cfg.AttemptTimeout, err = durationEnv("VENDING_ATTEMPT_TIMEOUT", "6m", time.Millisecond)
	if err != nil {
		return err
	}
	cfg.LeaseDuration, err = durationEnv("VENDING_LEASE_DURATION", "7m", time.Millisecond)
	if err != nil {
		return err
	}
	if cfg.LeaseDuration <= cfg.AttemptTimeout {
		return fmt.Errorf("VENDING_LEASE_DURATION must exceed VENDING_ATTEMPT_TIMEOUT")
	}
	cfg.Policy = evaluation.DefaultPolicy()
	if err := overrideJSON("VENDING_COMMERCIAL_POLICY_JSON", &cfg.Policy); err != nil {
		return err
	}
	if err := cfg.Policy.Validate(); err != nil {
		return fmt.Errorf("validate VENDING_COMMERCIAL_POLICY_JSON: %w", err)
	}
	cfg.Weights = evaluation.DefaultAgentWeights()
	return overrideJSON("VENDING_AGENT_WEIGHTS_JSON", &cfg.Weights)
}

func parseLLM() (evaluation.LLMConfig, error) {
	cfg := evaluation.LLMConfig{
		Provider: env("VENDING_DECISION_PROVIDER", "groq"),
		Model:    os.Getenv("VENDING_LLM_MODEL"),
		BaseURL:  os.Getenv("VENDING_LLM_BASE_URL"),
		JSONMode: env("VENDING_LLM_JSON_MODE", "strict"),
	}
	switch cfg.Provider {
	case "groq", "openai-compatible", "fixture":
	default:
		return cfg, fmt.Errorf("VENDING_DECISION_PROVIDER must be groq, openai-compatible, or fixture")
	}
	if cfg.JSONMode != "strict" && cfg.JSONMode != "object" {
		return cfg, fmt.Errorf("VENDING_LLM_JSON_MODE must be strict or object")
	}
	var err error
	cfg.Timeout, err = durationEnv("VENDING_LLM_TIMEOUT", "25s", time.Millisecond)
	if err != nil {
		return cfg, err
	}
	if raw, set := os.LookupEnv("VENDING_LLM_TOKENS_PER_MINUTE"); set {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 0 {
			return cfg, fmt.Errorf("VENDING_LLM_TOKENS_PER_MINUTE must be a nonnegative integer")
		}
		cfg.TokensPerMinute = &limit
	}
	return cfg, nil
}

func overrideJSON(name string, target any) error {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !strings.HasPrefix(raw, "{") || decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("%s must contain a single JSON object matching its documented fields", name)
	}
	return nil
}
