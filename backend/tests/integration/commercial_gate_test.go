package integration_test

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"vending/internal/domain"
	"vending/internal/evaluation"
	"vending/internal/service"
)

func TestWorkerSkipsCommercialRunWhenEverySlotIsDisabled(t *testing.T) {
	f := newBusinessFixture(t)
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		slots, err := repo.Slots(f.ctx)
		if err != nil {
			return err
		}
		for _, slot := range slots {
			slot.Enabled = false
			if err := repo.UpdateSlot(f.ctx, slot); err != nil {
				return err
			}
		}
		return nil
	}))
	worker := commercialWorker(f.db, evaluation.FixtureAgents{}, func() time.Time { return f.now })
	queueWorkerRun(t, f.ctx, f.db, "disabled-machine", "periodic", `{}`, f.now)
	processWorkerRun(t, f.ctx, worker)
	assertCommercialRunGate(t, f, "disabled-machine", false, "first_evaluation", "no_actionable_opportunity")
	if state := readWorkerSnapshot(t, f.ctx, f.db, f.now).Baseline; state.LastRunID != "disabled-machine" {
		t.Fatalf("deterministic first run did not establish a baseline: %+v", state)
	}

	f.now = f.now.Add(time.Minute)
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, "slot-1")
		if err != nil {
			return err
		}
		slot.Enabled = true
		if err := repo.UpdateSlot(f.ctx, slot); err != nil {
			return err
		}
		batch := slot.Batches[0]
		batch.Qty = 1
		return repo.UpdateBatch(f.ctx, batch)
	}))
	queueWorkerRun(t, f.ctx, f.db, "water-reenabled", "periodic", `{}`, f.now)
	processWorkerRun(t, f.ctx, worker)
	assertCommercialRunGate(t, f, "water-reenabled", true, "slot_available:sku-water")
}

func TestWorkerEvaluatesNewStockoutOnceAcrossPurchaseAndPeriodicTriggers(t *testing.T) {
	f := newBusinessFixture(t)
	requireOK(t, f.db.Write(f.ctx, func(repo service.Repository) error {
		slot, err := repo.Slot(f.ctx, "slot-1")
		if err != nil {
			return err
		}
		batch := slot.Batches[0]
		batch.Qty = 1
		return repo.UpdateBatch(f.ctx, batch)
	}))
	worker := commercialWorker(f.db, evaluation.FixtureAgents{}, func() time.Time { return f.now })
	queueWorkerRun(t, f.ctx, f.db, "before-stockout", "periodic", `{}`, f.now)
	processWorkerRun(t, f.ctx, worker)
	assertCommercialRunGate(t, f, "before-stockout", true, "first_evaluation")

	f.now = f.now.Add(time.Minute)
	purchase, err := buyAndDispense(f.manager(service.DispenseSuccess), f.ctx, "buy-last-water", buyWater())
	requireOK(t, err)
	processWorkerRun(t, f.ctx, worker)
	assertCommercialRunGate(t, f, purchase.RunID, true, "stockout:sku-water")
	baseline := readWorkerSnapshot(t, f.ctx, f.db, f.now).Baseline
	if baseline.LastRunID != purchase.RunID {
		t.Fatalf("new stockout did not establish a baseline: %+v", baseline)
	}

	f.now = f.now.Add(time.Minute)
	queued, err := f.db.EnqueueScheduled(f.ctx, "periodic:unchanged-stockout", "periodic", f.now)
	requireOK(t, err)
	if !queued {
		t.Fatal("periodic trigger did not queue")
	}
	processWorkerRun(t, f.ctx, worker)
	assertCommercialRunGate(t, f, "schedule-periodic:unchanged-stockout", false, "below_thresholds")
	if state := readWorkerSnapshot(t, f.ctx, f.db, f.now).Baseline; state.LastRunID != baseline.LastRunID {
		t.Fatalf("unchanged stockout moved the material baseline: %+v", state)
	}
}

func assertCommercialRunGate(t *testing.T, f *businessFixture, id string, required bool, reasons ...string) {
	t.Helper()
	run, steps := readWorkerRun(t, f.ctx, f.db, id)
	if run.Status != domain.RunCompleted {
		t.Fatalf("run %s status = %q, error = %s", id, run.Status, run.ErrorJSON)
	}
	assertWorkerGate(t, steps, required)
	for _, step := range steps {
		switch step.StepType {
		case "commercial_gate":
			var decision evaluation.GateDecision
			requireOK(t, json.Unmarshal(step.OutputJSON, &decision))
			for _, reason := range reasons {
				if !slices.Contains(decision.Reasons, reason) {
					t.Fatalf("gate reasons = %v, missing %q", decision.Reasons, reason)
				}
			}
		case "cache", "supplier_quote", "validation":
			if !required {
				t.Fatalf("gated run %s executed %q", id, step.StepType)
			}
		}
	}
}
