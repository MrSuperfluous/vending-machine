package adapters

import (
	"context"
	"fmt"
	"math/rand/v2"

	"vending/internal/service"
)

type MockMaintenance struct {
	Outcome               service.RepairOutcome
	RandomIntN            func(int) int
	RemovalProbabilityBPS *int
}

func (m MockMaintenance) FixSlot(ctx context.Context, _ string) (service.RepairOutcome, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch m.Outcome {
	case service.RepairRestored, service.RepairRemovedInventory:
		return m.Outcome, nil
	case "":
		probability := 5000
		if m.RemovalProbabilityBPS != nil {
			probability = *m.RemovalProbabilityBPS
		}
		if probability < 0 || probability > 10_000 {
			return "", fmt.Errorf("invalid repair probability")
		}
		random := m.RandomIntN
		if random == nil {
			random = rand.IntN
		}
		if random(10_000) < probability {
			return service.RepairRemovedInventory, nil
		}
		return service.RepairRestored, nil
	default:
		return "", fmt.Errorf("invalid repair simulator configuration")
	}
}
