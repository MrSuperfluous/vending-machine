package evaluation

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

type scheduledRecord struct {
	kind string
	at   time.Time
}

type scheduleRecorder map[string]scheduledRecord

func (recorder scheduleRecorder) EnqueueScheduled(_ context.Context, key, kind string, at time.Time) (bool, error) {
	if _, exists := recorder[key]; exists {
		return false, nil
	}
	recorder[key] = scheduledRecord{kind: kind, at: at}
	return true, nil
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestSchedulerRestartAndMidnight(t *testing.T) {
	ctx := context.Background()
	recorder := make(scheduleRecorder)
	now := time.Date(2026, 12, 7, 18, 29, 59, 0, time.UTC)
	wakes := 0
	config := SchedulerConfig{PeriodicEnabled: true, Now: func() time.Time { return now }}
	for range 2 {
		scheduler := NewScheduler(recorder, config, func() { wakes++ }, discardLogger())
		if err := scheduler.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if wakes != 2 || len(recorder) != 2 {
		t.Fatalf("got %d records and %d wakes after restart, want 2 each", len(recorder), wakes)
	}
	if got := recorder["periodic:2026-12-07T18:25:00Z"].kind; got != triggerPeriodic {
		t.Fatalf("periodic trigger kind = %q", got)
	}

	now = now.Add(time.Second)
	config.PeriodicEnabled = false
	scheduler := NewScheduler(recorder, config, nil, discardLogger())
	if err := scheduler.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	midnight := recorder["midnight:2026-12-08:Asia/Kolkata"]
	if len(recorder) != 3 || midnight.kind != triggerMidnight || !midnight.at.Equal(now) {
		t.Fatalf("scheduler at local midnight = %+v", recorder)
	}
}

func TestFeedbackScheduleUsesUTCBucketsAndSurvivesRestart(t *testing.T) {
	recorder := make(scheduleRecorder)
	now := time.Date(2026, 12, 8, 23, 59, 59, 0, time.UTC)
	config := SchedulerConfig{
		DisableMidnight: true,
		FeedbackEnabled: true,
		Now:             func() time.Time { return now },
	}
	for range 2 {
		if err := NewScheduler(recorder, config, nil, discardLogger()).Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := recorder["feedback:2026-12-08T00:00:00Z"]; len(recorder) != 1 || got.kind != triggerFeedback {
		t.Fatalf("expected one current feedback occurrence after restart, got %+v", recorder)
	}

	now = now.Add(time.Second)
	if err := NewScheduler(recorder, config, nil, discardLogger()).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := recorder["feedback:2026-12-09T00:00:00Z"]; len(recorder) != 2 || got.kind != triggerFeedback || !got.at.Equal(now) {
		t.Fatalf("expected a new occurrence at UTC midnight, got %+v", recorder)
	}
}
