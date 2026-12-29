package evaluation

import (
	"context"
	"time"
)

type LLMConfig struct {
	Provider, Model, BaseURL, JSONMode string
	Timeout                            time.Duration
	TokensPerMinute                    *int
}

type LanguageProvider interface {
	Mode() string
	Version() string
	Complete(context.Context, LanguageRequest) (LanguageResponse, error)
}

type LanguageRequest struct {
	Messages []LanguageMessage
	Tools    []ReadOnlyTool
	Schema   *OutputSchema
}

type LanguageMessage struct {
	Role       string
	Content    string
	ToolCalls  []ToolRequest
	ToolCallID string
}

type ToolRequest struct {
	ID, Name  string
	Arguments string
}

type ReadOnlyTool struct {
	Name        string
	Description string
}

type LanguageResponse struct {
	Text              string
	ToolCalls         []ToolRequest
	InputTokens       int64
	OutputTokens      int64
	TokenUsageOK      bool
	CachedInputTokens *int64
	TokenWait         time.Duration
	ReservedTokens    int64
}

type OutputSchema struct {
	Name  string
	Shape outputShape
}

type outputShape struct {
	Type                 string                 `json:"type"`
	Properties           map[string]outputShape `json:"properties,omitempty"`
	Required             []string               `json:"required,omitempty"`
	AdditionalProperties *bool                  `json:"additionalProperties,omitempty"`
	Items                *outputShape           `json:"items,omitempty"`
}

type responseEvidence struct {
	InputTokens       *int64 `json:"input_tokens,omitempty"`
	OutputTokens      *int64 `json:"output_tokens,omitempty"`
	CachedInputTokens *int64 `json:"cached_input_tokens,omitempty"`
	ReservedTokens    int64  `json:"reserved_tokens,omitempty"`
	HTTPStatus        int    `json:"status,omitempty"`
}

func (r LanguageResponse) evidence() responseEvidence {
	value := responseEvidence{ReservedTokens: r.ReservedTokens}
	if !r.TokenUsageOK {
		return value
	}
	value.InputTokens, value.OutputTokens, value.CachedInputTokens = &r.InputTokens, &r.OutputTokens, r.CachedInputTokens
	return value
}
