package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"vending/internal/observability"
)

func (a *CommercialAgents) Feedback(ctx context.Context, input json.RawMessage, emit func(AgentEvidence) error) (lessons []Lesson, err error) {
	ctx, execution := observability.StartAgentSpan(ctx, AgentFeedback, "agent_execution")
	defer func() {
		metadata := observability.SpanMetadata{Operation: "feedback"}
		if err != nil {
			metadata.ErrorCode = "feedback_response_failed"
		}
		execution.EndError(err, metadata)
	}()
	started := time.Now()
	payload, err := userMessage(map[string]any{"historical_metrics": input})
	if err != nil {
		return nil, err
	}
	messages := []LanguageMessage{{Role: "system", Content: a.prompts[AgentFeedback]}, payload}
	var response struct {
		Lessons []Lesson `json:"lessons"`
	}
	ev := AgentEvidence{StepType: "agent_execution", Agent: AgentFeedback, Input: map[string]any{"phase": "feedback"}}
	err = a.structured(ctx, AgentFeedback, "feedback", messages, &response, emit)
	if err == nil {
		err = verifyLessons(response.Lessons)
	}
	if err != nil {
		ev.ErrorCode = "feedback_response_failed"
		ev.ErrorMessage = agentFailureMessage(AgentFeedback, "feedback", err, "The model did not produce valid feedback lessons.")
	} else {
		ev.Output = response
	}
	ev.DurationMS = time.Since(started).Milliseconds()
	if recordErr := emit(ev); recordErr != nil {
		return nil, recordErr
	}
	return response.Lessons, err
}

func verifyLessons(lessons []Lesson) error {
	if len(lessons) == 0 || len(lessons) > 6 {
		return errors.New("feedback must contain a machine lesson and no more than five SKU lessons")
	}
	seen := make(map[string]bool, len(lessons))
	for _, lesson := range lessons {
		if seen[lesson.SKUID] || len(lesson.SKUID) > 100 || strings.TrimSpace(lesson.Text) == "" || len(lesson.Text) > 900 {
			return errors.New("feedback returned an invalid lesson scope or text")
		}
		seen[lesson.SKUID] = true
	}
	if !seen[""] {
		return errors.New("feedback is missing a machine-level lesson")
	}
	return nil
}
