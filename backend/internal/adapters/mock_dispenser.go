package adapters

import (
	"context"
	"fmt"
	"math/rand/v2"

	"vending/internal/service"
)

type MockDispenser struct {
	Outcome               service.DispenseOutcome
	RandomIntN            func(int) int
	FailureProbabilityBPS *int
}

func (m MockDispenser) Dispense(ctx context.Context, _, _, _ string) (service.DispenseOutcome, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch m.Outcome {
	case "", service.DispenseSuccess:
		return service.DispenseSuccess, nil
	case service.DispenseJam:
		return service.DispenseJam, nil
	case "random":
		random := m.RandomIntN
		if random == nil {
			random = rand.IntN
		}
		probability := 1000
		if m.FailureProbabilityBPS != nil {
			probability = *m.FailureProbabilityBPS
		}
		if random(10000) < probability {
			return service.DispenseJam, nil
		}
		return service.DispenseSuccess, nil
	default:
		return "", fmt.Errorf("invalid dispenser configuration")
	}
}
