# Testing

- `make test` covers purchase rules, gate thresholds, specialist eligibility and handoffs, backend-supplied inventory, structured output, and UI behavior.
- `make test-integration` uses real migrations and separate temporary SQLite databases. It covers checkout and concurrent dispense retries, maintenance triggers and both repair outcomes, delivery, worker lease recovery, approval replay, feedback, and profit attribution.
- `make test-e2e` starts the application with a fresh database and a deterministic provider. It exercises the purchase and evaluation UI and the procurement decision and delivery controls. Install Chromium with `cd frontend && npx playwright install chromium`. Set `E2E_CHROME_EXECUTABLE` to use an installed Chrome executable.
- `make check` runs Go formatting, vet, race tests, frontend lint, typechecking and tests, and both builds. CI also runs the standalone integration and browser commands.

## Live provider smoke tests

From `backend/`, run the opt-in tests with the existing `GROQ_API_KEY` in your shell.

```sh
VENDING_LLM_SMOKE=1 go test -count=1 -run '^TestGroq.*Smoke$' -v ./internal/evaluation
```

The smoke tests use synthetic data to verify backend-supplied inventory, strict structured feedback, and real specialist proposals with pricing and procurement handoffs. They do not create a purchase, apply a commercial action, or change the database.

## Functional checklist

- Buy two units with password `2468`. The slot shows two reserved units and revenue stays the same. Dispense one unit and check that its charge and evaluation appear and the other item remains reserved.
- Receive a different batch of an in-stock SKU. The customer card shows one price, crosses out the applicable printed MRP when higher, and shows the reserved quantity without batch expiry dates.
- In **Instrumentation**, expand a recent evaluation and inspect queue wait, consumer timing, and the nested waterfall. Concurrent agent spans share one time axis. Failed and skipped attempts retain their status, and fixture runs report no model calls.
- Expand a run and inspect the gate deltas. When it runs the specialists, inspect final recommendations, handoffs, corrections, validation, and action results.
- Set `VENDING_DISPENSE_OUTCOME=jam` and dispense three times, using the latest failed attempt for each retry. The slot stays available after the first two failures and blocks on the third. Rejecting maintenance keeps it blocked.
- Force each repair outcome with `VENDING_MAINTENANCE_OUTCOME`. Approve and execute the repair. A repaired slot resets its failure window. Removing stuck stock cancels failed reservations, preserves other pending purchases, and deducts the removed stock’s cost once.
- Approve a procurement proposal twice with the same key and verify one order appears. Rejecting a proposal prevents an order. Approval rechecks the original quote and remaining capacity.
- Deliver an accepted order and verify that stock increases once and delivered freight is deducted once.
- After an executed pricing strategy, buy and dispense a unit from the affected SKU to verify realized profit attribution.
- Trigger a feedback bucket with historical observations and verify the persisted lesson includes its observations and source IDs. The next commercial context includes the lesson.
- Restart with a queued evaluation and verify it still completes. A stale lease cannot write over the later attempt.
