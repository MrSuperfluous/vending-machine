# Vending machine

One Go process runs the vending HTTP API, SQLite-backed evaluation worker, and scheduler. The React dashboard shows the five slots, current profit, evaluation evidence, procurement approvals, and pending deliveries.

## Run locally

From the `vending` directory, use Go 1.24+, a C compiler with CGO enabled, Node.js 24.15+ with npm, GNU Make, and curl. On macOS the Xcode Command Line Tools provide the compiler. The live provider reads `GROQ_API_KEY` from the launching shell.

```sh
make dev
```

Open the [local dashboard](http://127.0.0.1:5173) and buy a unit using the demo password `2468`. Buy reserves the unit and authorizes payment. Select **Dispense** under **Purchased items** to receive it and complete the charge. A successful sale appears in **Evaluation history**, with gate results, agent handoffs, validation, actions, and profit attribution.

Each slot can stock several batches of its SKU. The slot card shows sellable and reserved quantities, one checkout price, and a crossed-out printed MRP when it exceeds that price. Buy reserves from the earliest-expiring eligible batch. Expired stock cannot be dispensed.

Open **Instrumentation** to compare queue wait and execution latency for recent evaluations. Expand a run to see which agents overlapped, which LLM and tool calls they made, and where validation or action execution spent time. The summary shows average and P95 execution latency, model token usage, cache hit rate, gate skip rate, and validation failures by reason.

- **Pending approvals** shows the baskets proposed by procurement. Approve or reject a basket there. The backend rechecks capacity and supplier terms at approval time.
- **Pending deliveries** lists accepted orders. **Deliver** invokes the mock full-order receiving flow.
- **Maintenance** shows each slot’s health and recent failure rate. Approve a request and use that slot’s **Maintenance** button to repair it. Rejection keeps the safety block in place. The owner can reconsider the latest rejected request for a slot that is still blocked.

`make dev` installs the locked frontend dependencies as needed, builds the backend, runs incremental migrations, seeds the five slots, and starts the Go and Vite servers. Repeat seeding preserves existing inventory and purchases. To run the built frontend from Go on port 8080:

```sh
make migrate
make seed
make build
VENDING_STATIC_DIR=frontend/dist ./bin/vending serve
```

`serve` applies pending migrations. The SQLite database and its WAL and SHM files live in gitignored `data/`.

## Configuration

Copy `.env.example` if you want a local configuration file. The executable consumes exported shell variables.

```sh
cp .env.example .env
set -a
. ./.env
set +a
make dev
```

- `VENDING_DECISION_PROVIDER` defaults to `groq`. Set `openai-compatible` to select the compatible transport for an alternate endpoint, or `fixture` to run deterministic automated scenarios without network calls.
- `VENDING_LLM_MODEL` defaults to `openai/gpt-oss-120b`. `VENDING_LLM_BASE_URL` defaults to `https://api.groq.com/openai/v1`. The transport uses the shell’s `GROQ_API_KEY` directly.
- `VENDING_LLM_JSON_MODE` defaults to `strict`. The `object` option supports compatible providers with JSON object mode and still validates the response schema locally. `VENDING_LLM_TIMEOUT` defaults to `25s` per request.
- `VENDING_LLM_TOKENS_PER_MINUTE` defaults to a rolling budget of 7,500 for Groq. Alternate endpoints have no local token budget unless configured. Set it to `0` to disable the budget or match it to your provider limit. Token admission delays appear separately in run evidence.
- `VENDING_ATTEMPT_TIMEOUT` and `VENDING_LEASE_DURATION` default to `6m` and `7m`. The lease must outlast the evaluation attempt.
- `VENDING_COMMERCIAL_POLICY_JSON` merges overrides into the gate, pricing, procurement, and history-window defaults. `VENDING_AGENT_WEIGHTS_JSON` merges overrides for `margin`, `promotion`, and `procurement`. Each role’s five weights must sum to 100. See the [policy defaults](backend/internal/evaluation/commercial_policy.go) and [weight defaults](backend/internal/evaluation/commercial_agents.go).
- `VENDING_PERIODIC_ENABLED`, `VENDING_MIDNIGHT_ENABLED`, and `VENDING_FEEDBACK_ENABLED` all default to `true`. Periodic and feedback intervals default to `5m` and `24h`, configured by `VENDING_PERIODIC_INTERVAL` and `VENDING_FEEDBACK_INTERVAL`. Midnight uses Asia/Kolkata.
- `VENDING_ADDR` defaults to `127.0.0.1:8080`. `VENDING_DB_PATH` defaults to `data/vending.sqlite`. The Go CLI also accepts `-addr` and `-db`.
- `VENDING_LOG_LEVEL` defaults to `INFO`. Logs are JSON. `VENDING_DISPENSE_OUTCOME` defaults to `random`. `VENDING_DISPENSE_FAILURE_BPS` defaults to `1000` (10%). Set the outcome to `success` or `jam` for deterministic testing.
- `VENDING_MAINTENANCE_WINDOW_ATTEMPTS`, `VENDING_MAINTENANCE_MIN_ATTEMPTS`, `VENDING_MAINTENANCE_FAILURE_RATE_BPS`, and `VENDING_MAINTENANCE_CONSECUTIVE_FAILURES` default to `20`, `5`, `3000` (30%), and `3`.
- `VENDING_MAINTENANCE_OUTCOME` defaults to `random`. `VENDING_MAINTENANCE_REMOVAL_BPS` defaults to `5000` (50%). Set the outcome to `repaired` or `removed_stuck_inventory` to force either repair result.
- `VENDING_STATIC_DIR` or `-static` enables built frontend serving. `VITE_API_TARGET` overrides the Vite proxy target, which `make dev` derives from the backend address by default.

The gate uses a 24-hour observation window by default. The default thresholds are two units of inventory or demand, two units per day of velocity, one unit of pending supply, ₹50 of profit, and three percentage points of effective margin. Expiry risk becomes near at 72 hours and critical at 24 hours. Default limits include a 10% price change, 20% discount, 15% effective gross margin, and promotion durations of 15 minutes to 72 hours. A live evaluation can span several provider token windows. The run remains visible while it waits.

The gate detects new and resolved stockouts and calls only specialists with a viable opportunity. For an established baseline, healthy stock with multiple fresh units, no recent demand, and adequate pricing margins can settle without a model request. The backend includes current inventory in each specialist's input, with supplier terms and pending proposals supplied directly to procurement. Pricing specialists review each other's proposals when both propose changes to the same SKU. Procurement evaluates the resulting plan once before backend validation.

Payment, dispensing, repairs, supplier quotes, and delivery are local simulations. The live provider handles commercial proposals after a completed sale or an existing scheduled evaluation. Maintenance evaluates recorded dispense outcomes with deterministic thresholds. A failed dispense keeps its authorization and reservation. An approved repair may release failed reservations by removing their stock and recording its cost as inventory loss. Payment is captured only after successful dispensing.

## API examples

Read the current state for the slot’s `effective_price_minor` before buying. API money values use integer paise.

```sh
curl -fsS http://127.0.0.1:8080/api/state

curl -fsS http://127.0.0.1:8080/api/purchases \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-sale-1' \
  -d '{"slot_id":"slot-1","password":"2468","expected_price_minor":3000}'

curl -fsS http://127.0.0.1:8080/api/purchases/pending
curl -fsS -X POST "http://127.0.0.1:8080/api/purchases/${purchase_id}/dispense" \
  -H 'Idempotency-Key: demo-dispense-1'

curl -fsS http://127.0.0.1:8080/api/maintenance-requests
curl -fsS -X POST "http://127.0.0.1:8080/api/maintenance-requests/${maintenance_id}/approve" \
  -H 'Idempotency-Key: demo-maintenance-approve-1'
curl -fsS -X POST "http://127.0.0.1:8080/api/maintenance-requests/${maintenance_id}/execute" \
  -H 'Idempotency-Key: demo-maintenance-execute-1'

curl -fsS 'http://127.0.0.1:8080/api/evaluation-runs?limit=10'
curl -fsS "http://127.0.0.1:8080/api/evaluation-runs/${run_id}"
curl -fsS 'http://127.0.0.1:8080/api/instrumentation/summary?limit=20'
curl -fsS "http://127.0.0.1:8080/api/instrumentation/runs/${run_id}"
curl -fsS http://127.0.0.1:8080/api/evaluation-actions/pending

curl -fsS -X POST "http://127.0.0.1:8080/api/evaluation-actions/${action_id}/approve" \
  -H 'Idempotency-Key: demo-approval-1'

curl -fsS http://127.0.0.1:8080/api/purchase-orders
curl -fsS -X POST "http://127.0.0.1:8080/api/purchase-orders/${order_id}/mock-delivery" \
  -H 'Idempotency-Key: demo-delivery-1'
```

Use the returned IDs in detail and action paths. Reuse the original idempotency key and payload if a response was interrupted. To retry a recorded failed dispense, use a new key and send `{"retry_attempt_id":"<last_attempt_id>"}` as JSON. Authenticate Buy replays with the demo password. The [OpenAPI contract](docs/openapi.yaml) covers all endpoints.

## Checks

```sh
make test
make test-integration
make lint
make build
make check
(cd frontend && npx playwright install chromium)
make test-e2e

(cd backend && VENDING_LLM_SMOKE=1 go test -count=1 -run '^TestGroq.*Smoke$' -v ./internal/evaluation)
```

The default suite uses deterministic agents and temporary SQLite databases. The opt-in Groq smoke tests send synthetic examples through the configured provider, covering backend-supplied inventory, structured output, and all three specialist roles. On Linux, use `npx playwright install --with-deps chromium` when browser system dependencies are also needed.

## Walkthrough

- [Application wiring](backend/internal/app/app.go) starts the services, schedules, and worker.
- [Purchase](backend/internal/service/purchase.go) authorizes payment and reserves batch inventory. [Dispensing](backend/internal/service/dispensing.go) commits stock, payment, attempt history, and the sale’s evaluation queue entry.
- [Maintenance](backend/internal/service/maintenance.go) evaluates recent attempts and applies owner-approved repairs.
- [Central gate](backend/internal/evaluation/commercial_gate.go) compares the current commercial snapshot with the prior successful evaluation.
- [Specialist orchestration](backend/internal/evaluation/commercial_agents.go) runs eligible pricing roles concurrently, reviews overlapping proposals, and hands the reconciled plan to procurement. The prompts live in [backend/skills](backend/skills).
- [Procurement approval](backend/internal/service/approvals.go) revalidates and places approved orders within the shared transaction.
- [Architecture](docs/architecture.md) describes execution, feedback, and attribution. [Testing](docs/testing.md) has the functional checklist.
