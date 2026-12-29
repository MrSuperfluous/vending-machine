CREATE TABLE dispense_attempts (
    sequence INTEGER PRIMARY KEY AUTOINCREMENT,
    id TEXT NOT NULL UNIQUE,
    purchase_id TEXT NOT NULL REFERENCES purchases(id),
    slot_id TEXT NOT NULL REFERENCES slots(id),
    status TEXT NOT NULL CHECK (status IN ('COMPLETED', 'FAILED')),
    failure_reason TEXT CHECK ((status = 'FAILED') = (failure_reason IS NOT NULL)),
    idempotency_key TEXT UNIQUE,
    request_hash TEXT NOT NULL,
    response_json TEXT NOT NULL CHECK (json_valid(response_json)),
    created_at TEXT NOT NULL,
    completed_at TEXT NOT NULL CHECK (completed_at >= created_at)
);

CREATE INDEX dispense_attempts_slot_window ON dispense_attempts(slot_id, sequence DESC);
CREATE INDEX dispense_attempts_purchase ON dispense_attempts(purchase_id, sequence DESC);

ALTER TABLE purchases ADD COLUMN run_id TEXT REFERENCES evaluation_runs(id);
ALTER TABLE purchases ADD COLUMN last_attempt_id TEXT REFERENCES dispense_attempts(id);

UPDATE purchases SET run_id = (
    SELECT id FROM evaluation_runs
    WHERE id = CASE WHEN json_valid(purchases.response_json) THEN json_extract(purchases.response_json, '$.run_id') END
);

INSERT INTO dispense_attempts(id, purchase_id, slot_id, status, failure_reason, request_hash,
                              response_json, created_at, completed_at)
SELECT 'legacy:' || id, id, slot_id, CASE dispense_status WHEN 'dispensed' THEN 'COMPLETED' ELSE 'FAILED' END,
       CASE WHEN dispense_status = 'jammed' THEN 'jam' END, 'legacy',
       '{}', created_at, MAX(created_at, updated_at)
FROM purchases WHERE dispense_status IN ('dispensed', 'jammed')
ORDER BY MAX(created_at, updated_at), rowid;

UPDATE purchases SET last_attempt_id = 'legacy:' || id,
    dispense_status = CASE dispense_status WHEN 'dispensed' THEN 'COMPLETED' ELSE 'FAILED' END
WHERE dispense_status IN ('dispensed', 'jammed');

DROP INDEX purchases_pricing_run;
DROP INDEX purchases_observed_at;
CREATE INDEX purchases_pricing_run ON purchases(pricing_run_id, sku_id) WHERE dispense_status = 'COMPLETED';
CREATE INDEX purchases_observed_at ON purchases(updated_at) WHERE dispense_status IN ('COMPLETED', 'FAILED');
CREATE INDEX purchases_held ON purchases(slot_id, created_at, id) WHERE reservation_status = 'held';

CREATE TABLE maintenance_requests (
    id TEXT PRIMARY KEY NOT NULL,
    slot_id TEXT NOT NULL REFERENCES slots(id),
    status TEXT NOT NULL CHECK (status IN ('AWAITING_APPROVAL', 'APPROVED', 'IN_PROGRESS', 'COMPLETED', 'REJECTED')),
    trigger_reason TEXT NOT NULL,
    attempt_count INTEGER NOT NULL CHECK (attempt_count >= 0),
    failed_count INTEGER NOT NULL CHECK (failed_count BETWEEN 0 AND attempt_count),
    consecutive_failures INTEGER NOT NULL CHECK (consecutive_failures BETWEEN 0 AND failed_count),
    failure_rate_bps INTEGER NOT NULL CHECK (failure_rate_bps BETWEEN 0 AND 10000),
    repair_outcome TEXT,
    repair_attempt_sequence INTEGER NOT NULL DEFAULT 0 CHECK (repair_attempt_sequence >= 0),
    inventory_loss_qty INTEGER NOT NULL DEFAULT 0 CHECK (inventory_loss_qty >= 0),
    inventory_loss_minor INTEGER NOT NULL DEFAULT 0 CHECK (inventory_loss_minor >= 0),
    refunded_minor INTEGER NOT NULL DEFAULT 0 CHECK (refunded_minor >= 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT,
    CHECK ((status = 'COMPLETED') = (completed_at IS NOT NULL))
);

CREATE UNIQUE INDEX maintenance_one_active_per_slot ON maintenance_requests(slot_id)
    WHERE status IN ('AWAITING_APPROVAL', 'APPROVED', 'IN_PROGRESS');
CREATE INDEX maintenance_latest_repair ON maintenance_requests(slot_id, repair_attempt_sequence DESC)
    WHERE status = 'COMPLETED';

CREATE TABLE maintenance_evaluations (
    id TEXT PRIMARY KEY NOT NULL,
    slot_id TEXT NOT NULL REFERENCES slots(id),
    dispense_attempt_id TEXT NOT NULL UNIQUE REFERENCES dispense_attempts(id),
    request_id TEXT REFERENCES maintenance_requests(id),
    trigger_reason TEXT,
    attempt_count INTEGER NOT NULL CHECK (attempt_count > 0),
    failed_count INTEGER NOT NULL CHECK (failed_count BETWEEN 0 AND attempt_count),
    consecutive_failures INTEGER NOT NULL CHECK (consecutive_failures BETWEEN 0 AND failed_count),
    failure_rate_bps INTEGER NOT NULL CHECK (failure_rate_bps BETWEEN 0 AND 10000),
    created_at TEXT NOT NULL
);

CREATE TABLE maintenance_events (
    id TEXT PRIMARY KEY NOT NULL,
    request_id TEXT NOT NULL REFERENCES maintenance_requests(id),
    kind TEXT NOT NULL,
    idempotency_key TEXT UNIQUE,
    response_json TEXT CHECK (response_json IS NULL OR json_valid(response_json)),
    created_at TEXT NOT NULL
);

CREATE INDEX maintenance_events_history ON maintenance_events(request_id, created_at, id);

-- Legacy jam logic already blocked these slots. Give each block an owner-approved recovery path.
WITH ranked AS (
    SELECT slot_id, status, ROW_NUMBER() OVER (PARTITION BY slot_id ORDER BY sequence DESC) AS position
    FROM dispense_attempts
)
INSERT INTO maintenance_requests(id, slot_id, status, trigger_reason, attempt_count, failed_count,
                                 consecutive_failures, failure_rate_bps, created_at, updated_at)
SELECT 'legacy:' || slots.id, slots.id, 'AWAITING_APPROVAL', 'legacy_safety_block', COUNT(ranked.position),
       SUM(CASE WHEN ranked.status = 'FAILED' THEN 1 ELSE 0 END),
       COALESCE(MIN(CASE WHEN ranked.status = 'COMPLETED' THEN ranked.position END) - 1, COUNT(ranked.position)),
       COALESCE(10000 * SUM(CASE WHEN ranked.status = 'FAILED' THEN 1 ELSE 0 END) / NULLIF(COUNT(ranked.position), 0), 0),
       slots.updated_at, slots.updated_at
FROM slots LEFT JOIN ranked ON ranked.slot_id = slots.id AND ranked.position <= 20
WHERE slots.health IN ('blocked', 'locked')
GROUP BY slots.id;
