# Architecture

```mermaid
flowchart LR
    Browser[React dashboard] --> API[Go HTTP API]
    API --> Services[Purchase, order, approval and delivery services]
    Services --> SQLite[SQLite in WAL mode]
    Services --> Mocks[Local payment, supplier and dispenser adapters]
    Scheduler[Scheduler] --> SQLite
    SQLite --> Worker[Leased evaluation worker]
    Worker --> Context[Shared evaluation context with inventory]
    Context --> Gate[Central commercial gate]
    Gate --> Specialists[Eligible pricing specialists]
    Gate --> SQLite
    Specialists --> Handoff[Review overlapping price and promotion changes]
    Specialists --> Reconcile
    Handoff --> Reconcile[Combined effective-price strategy]
    Reconcile --> Procurement[Final procurement review]
    Procurement --> Validate[Fresh deterministic validation]
    Validate --> SQLite
    SQLite --> Feedback[Scheduled historical feedback]
    Feedback --> SQLite
```

The Go application wires the API, worker, scheduler, commercial agents, and local adapters. Read workflows use a consistent SQLite snapshot. Write workflows acquire an immediate transaction. WAL allows readers to continue while a writer finishes. The durable queue stores committed work. A buffered wake signal improves latency. On startup the worker polls for pending jobs and reclaims expired leases. The attempt number fences each step and completion write.

## Inventory and finance

A SKU identifies a product and has one physical slot, one base selling price, and one active promotion. The slot can hold several batches with independent expiry, printed MRP, and unit cost. The current pre-promotion sale price is capped at the lowest MRP among unexpired, unreserved stock. The slot card uses that MRP as its price comparison. Active discounts use basis points and round to the nearest paisa, with halves rounded up.

Buy validates the effective price and authorizes payment in a write transaction. It records the purchase and reserves a unit from the earliest-expiring eligible batch. Dispense resolves the same batch, checks safety and expiry, and records an attempt. Success captures payment, consumes the physical unit and its reservation, and queues the commercial purchase evaluation in the same transaction. A failed dispense retains the authorization and reservation. A retry names the latest failed attempt so concurrent replays or requests with stale retry tokens cannot create additional attempts. An expired reservation on a healthy slot is released when dispensing is requested.

Physical inventory, including expired stock, and accepted pending supply share slot capacity. Each full delivery adds a batch per order item using the accepted unit cost and the received expiry and printed MRP. The mock supplier guarantees 30 days of shelf life and mock delivery creates fresh stock. Freight is allocated by merchandise value, with deterministic remainder handling, and is deducted exactly once at delivery. Machine revenue includes the authorized price as soon as Buy succeeds and uses the charged amount after capture. Net profit subtracts the corresponding merchandise cost, delivered freight, and the cost of stock removed during maintenance. Voiding a purchase removes its revenue and merchandise cost from the totals.

Executed pricing or promotion changes assign the run’s ID to the slot. An unchanged strategy preserves the existing ID. Each successful purchase copies the ID, effective price, discount, and cost of the strategy active at purchase time. Run gross profit sums the corresponding successful purchase snapshots, with a separate SKU breakdown. As new purchases arrive the realized totals can grow. They describe actual gross profit under the strategy, while the proposed impact is the model’s estimate. Historical sales remain attributed to their original strategy.

## Maintenance

Every actual dispense records a deterministic decision for its slot. The default rule considers the last 20 attempts since repair and creates a request after three consecutive failures, or a failure rate of at least 30% once five attempts are observed. A request blocks purchases and normal dispensing. SQLite allows one active request per slot. Approval and rejection are recorded as events. A rejection retains the block and the owner can reconsider the latest rejected request.

The approved local repair records `IN_PROGRESS` and `COMPLETED` in one write transaction. A repair can preserve all reservations or remove just the units held by failed dispenses. Removal cancels those purchases, voids uncaptured authorizations, and records inventory loss. Both outcomes restore slot health and reset the measurement window at the latest attempt sequence. Historical attempts and maintenance events are retained. Maintenance actions use idempotency keys and execute independently of commercial agents.

## Commercial evaluation

The worker builds a consistent context from one read snapshot of inventory, demand and supply observations, pending quantities, profit, prior baseline, and historical feedback. The gate compares it with the last successful baseline using inventory by batch, demand and velocity, pending supply, observed profit, effective margins, and expiry risk. New and resolved stockouts can open the gate. A specialist runs only when backend rules find an opportunity in its remit. When a material change leaves no opportunity, the worker records the reason and advances the baseline without a provider request. Smaller changes accumulate against the last baseline.

Eligible margin and promotion specialists draft proposals concurrently. When both drafts change the same SKU, they review the interaction before reconciliation. The worker combines base prices and discounts with the same integer rounding as a purchase. If procurement is eligible, it receives that strategy, the indicative supplier quote, and baskets awaiting approval in one request. A basket that relies on unresolved pricing is rejected with a validation reason.

Each structured request starts with current inventory, recent sales and profitability, pending supply, and historical feedback already in the prompt. The backend validates every structured response locally. The specialists share one cancellable rolling token budget per Groq client. Admission reserves estimated request and output tokens, then reconciles against reported usage. Each request has a timeout and can retry transient failures twice within the attempt deadline. A failed specialist leaves any concurrent peer running.

The backend reloads affected state before validation. It enforces effective price, MRP, change and discount limits, combined margin, duration, safety, capacity, supplier terms, shelf life, and nonduplication. Failed recommendations and validation issues are recorded. Relevant specialists can correct the same proposal up to twice. Procurement runs again when the pricing terms change or an order requires correction. Fenced completion commits validated pricing updates and the run outcome with its baseline. An awaiting order proposal becomes available immediately to the dashboard.

On approval the service reloads stock and accepted pending quantities inside its write transaction and obtains a fresh quote. It records a rejection if the basket no longer fits or supplier terms changed. An accepted decision places the order using the common order workflow. The decision and order commit together. Approval, rejection, and delivery retries use idempotency keys, and an order is received once. The loopback dashboard is a single-operator interface and trusts that operator to make these decisions.

## Feedback and scheduling

A separate scheduled job reads recent evaluations, validation breaches, actions, and successful sale observations. It asks the LLM for one machine lesson and one lesson per SKU, then commits them with supporting metrics and source run IDs. A SKU lesson can identify missing evidence. With no supporting machine history, the run records a skip. Subsequent runs load relevant lessons into their shared context. Sentences about price, promotion, sales, and profit distinguish observations from estimates and avoid claims of causality.

Periodic runs use UTC-aligned buckets every five minutes by default. The midnight job uses the civil date in Asia/Kolkata. Feedback uses a 24-hour UTC-aligned bucket by default. All three schedules can be enabled independently. A stable trigger key deduplicates each bucket across restarts. Startup enqueues the current enabled bucket or civil day and does not replay older missed buckets. The worker separately recovers already committed jobs.

## Dashboard and evidence

The Vite proxy and built UI use the same API. The shared state hook refreshes state, history, approvals, and orders, discards superseded responses, and preserves mutation keys for retries. Evaluation details include inputs, gate reasoning, specialist outputs, handoffs, tool results, validation and corrections, action status, estimated impact, and realized gross profit. The worker persists structured evidence and separately measures input preparation, caching, provider and tool calls, reconciliation, validation, and execution. Credentials and unrestricted provider reasoning stay out of logs and persisted responses.

## Instrumentation

The worker passes a trace through Go contexts. Each child span inherits its parent and agent, including across goroutines. Queue wait runs from the recorded queue timestamp through the claim. For scheduled work that timestamp is its due time. A retry waits from requeue, and recovery waits from the previous lease expiry. Consumer execution runs from claim completion through outcome and action persistence. Actual LLM requests have separate spans from token and rate-limit admission. Cache hit rate counts dispatched lookups, and validation failures count issues across correction rounds.

Completed spans are written to `evaluation_spans` in one best-effort SQLite transaction after the attempt. The existing `evaluation_steps` journal still records fenced business evidence. Timing rows carry structured counters and stable operation identifiers. Earlier runs can appear without timings. An interrupted attempt may have no timings if the process stopped before its batch was written.

The summary uses a recent-run window. Execution and queue durations use the union of measured intervals so overlapping work contributes elapsed time once. The latency sample includes terminal runs with a consumer span for every attempt. Average is the arithmetic mean and P95 uses nearest rank. Trigger and skip counts use the last recorded gate decision per run. Model call counts include attempted provider requests, even when a provider returns no usage.
