package integration_test

import (
	"context"
	"testing"
	"time"

	"vending/internal/evaluation"
	"vending/internal/service"
	"vending/internal/storage/sqlite"
)

func TestSchedulerDeduplicatesPersistedBucketsAfterReopen(t *testing.T) {
	ctx := context.Background()
	now := workerTestTime()
	db, path := newWorkerDatabase(t, ctx, now)
	config := evaluation.SchedulerConfig{PeriodicEnabled: true, Now: func() time.Time { return now }}
	if err := evaluation.NewScheduler(db, config, nil, workerTestLogger()).Tick(ctx); err != nil {
		t.Fatal(err)
	}
	db.Close()

	reopened, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	now = now.Add(4 * time.Minute)
	if err := evaluation.NewScheduler(reopened, config, nil, workerTestLogger()).Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Read(ctx, func(repo service.Repository) error {
		runs, err := repo.Runs(ctx, time.Time{}, "", 10)
		if err == nil && (len(runs) != 2 || runs[0].TriggerType != "periodic" || runs[1].TriggerType != "midnight") {
			t.Fatalf("persisted scheduled runs = %+v", runs)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
