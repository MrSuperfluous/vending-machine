package integration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"vending/internal/evaluation"
)

func TestPersistedFeedbackReturnsLatestLessonsPerScope(t *testing.T) {
	f := newBusinessFixture(t)
	source := claimCommercialRun(t, f, "evaluated-source")
	requireOK(t, f.db.Finish(f.ctx, source.ID, source.AttemptCount, f.now, evaluation.Completion{}))

	for index := range 3 {
		f.now = f.now.Add(time.Second)
		run := claimCommercialRun(t, f, fmt.Sprintf("feedback-writer-%d", index))
		metrics := json.RawMessage(`{"causal_impact_measured":false,"observed_gross_minor":0}`)
		lessons := []evaluation.FeedbackLesson{
			{Text: fmt.Sprintf("machine lesson %d", index), Metrics: metrics, SourceIDs: []string{source.ID}},
			{SKUID: "sku-water", Text: fmt.Sprintf("water lesson %d", index), Metrics: metrics, SourceIDs: []string{source.ID}},
		}
		requireOK(t, f.db.Finish(f.ctx, run.ID, run.AttemptCount, f.now, evaluation.Completion{Lessons: lessons}))
	}

	context, err := f.db.ReadCommercial(f.ctx, f.now.Add(-time.Hour), f.now)
	requireOK(t, err)
	if len(context.Feedback) != 4 {
		t.Fatalf("want two recent lessons for each scope, got %+v", context.Feedback)
	}
	counts := map[string]int{}
	for _, lesson := range context.Feedback {
		counts[lesson.SKUID]++
		if strings.HasSuffix(lesson.Text, "0") || len(lesson.SourceIDs) != 1 || lesson.SourceIDs[0] != source.ID ||
			!json.Valid(lesson.Metrics) {
			t.Fatalf("stale or incomplete lesson: %+v", lesson)
		}
	}
	if counts[""] != 2 || counts["sku-water"] != 2 {
		t.Fatalf("latest lessons did not retain machine and SKU provenance: %+v", counts)
	}
}
