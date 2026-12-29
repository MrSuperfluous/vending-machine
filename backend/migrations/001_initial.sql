CREATE TABLE IF NOT EXISTS skus (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS slots (
    id TEXT PRIMARY KEY NOT NULL,
    code TEXT NOT NULL UNIQUE,
    sku_id TEXT NOT NULL UNIQUE REFERENCES skus(id),
    health TEXT NOT NULL CHECK (health IN ('healthy', 'blocked', 'locked')),
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    capacity INTEGER NOT NULL CHECK (capacity > 0),
    qty INTEGER NOT NULL CHECK (qty BETWEEN 0 AND capacity),
    reserved_qty INTEGER NOT NULL CHECK (reserved_qty BETWEEN 0 AND qty),
    mrp_minor INTEGER NOT NULL CHECK (mrp_minor >= 0),
    selling_price_minor INTEGER NOT NULL CHECK (selling_price_minor BETWEEN 0 AND mrp_minor),
    cost_price_minor INTEGER NOT NULL CHECK (cost_price_minor >= 0),
    expires_at TEXT CHECK (qty = 0 OR expires_at IS NOT NULL),
    discount_bps INTEGER NOT NULL CHECK (discount_bps BETWEEN 0 AND 10000),
    promotion_ends_at TEXT,
    fault_count INTEGER NOT NULL CHECK (fault_count >= 0),
    version INTEGER NOT NULL CHECK (version >= 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS purchases (
    id TEXT PRIMARY KEY NOT NULL,
    slot_id TEXT NOT NULL REFERENCES slots(id),
    sku_id TEXT NOT NULL REFERENCES skus(id),
    price_minor INTEGER NOT NULL CHECK (price_minor >= 0),
    cost_price_minor INTEGER NOT NULL CHECK (cost_price_minor >= 0),
    expires_at TEXT NOT NULL,
    charged_minor INTEGER NOT NULL CHECK (charged_minor BETWEEN 0 AND price_minor),
    payment_status TEXT NOT NULL,
    dispense_status TEXT NOT NULL,
    reservation_status TEXT NOT NULL,
    simulator_outcome TEXT NOT NULL,
    idempotency_key TEXT NOT NULL UNIQUE,
    request_hash TEXT NOT NULL,
    response_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS purchase_orders (
    id TEXT PRIMARY KEY NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('accepted', 'delivered')),
    merchandise_total_minor INTEGER NOT NULL CHECK (merchandise_total_minor >= 0),
    delivery_fee_minor INTEGER NOT NULL CHECK (delivery_fee_minor >= 0),
    total_minor INTEGER NOT NULL CHECK (total_minor = merchandise_total_minor + delivery_fee_minor),
    accepted_quote_json TEXT NOT NULL,
    expected_delivery_at TEXT NOT NULL,
    delivered_at TEXT,
    idempotency_key TEXT NOT NULL UNIQUE,
    request_hash TEXT NOT NULL,
    response_json TEXT NOT NULL,
    delivery_idempotency_key TEXT UNIQUE,
    delivery_request_hash TEXT,
    delivery_response_json TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK (
        (status = 'accepted' AND delivered_at IS NULL AND delivery_idempotency_key IS NULL)
        OR (status = 'delivered' AND delivered_at IS NOT NULL AND delivery_idempotency_key IS NOT NULL)
    )
);

CREATE TABLE IF NOT EXISTS purchase_order_items (
    id TEXT PRIMARY KEY NOT NULL,
    order_id TEXT NOT NULL REFERENCES purchase_orders(id),
    sku_id TEXT NOT NULL REFERENCES skus(id),
    qty INTEGER NOT NULL CHECK (qty > 0),
    unit_cost_minor INTEGER NOT NULL CHECK (unit_cost_minor >= 0),
    allocated_delivery_fee_minor INTEGER NOT NULL CHECK (allocated_delivery_fee_minor >= 0),
    received_expiry TEXT,
    UNIQUE (order_id, sku_id)
);

CREATE TABLE IF NOT EXISTS evaluation_runs (
    id TEXT PRIMARY KEY NOT NULL,
    trigger_key TEXT NOT NULL UNIQUE,
    trigger_type TEXT NOT NULL,
    trigger_payload TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    attempt_count INTEGER NOT NULL CHECK (attempt_count >= 0),
    next_attempt_at TEXT NOT NULL,
    lease_expires_at TEXT,
    provider_mode TEXT NOT NULL,
    outcome_json TEXT,
    error_json TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK ((status = 'running') = (lease_expires_at IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS evaluation_steps (
    id TEXT PRIMARY KEY NOT NULL,
    run_id TEXT NOT NULL REFERENCES evaluation_runs(id),
    attempt_number INTEGER NOT NULL CHECK (attempt_number > 0),
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    step_type TEXT NOT NULL,
    evaluation_type TEXT NOT NULL,
    input_json TEXT,
    output_json TEXT,
    status TEXT NOT NULL,
    duration_ms INTEGER NOT NULL CHECK (duration_ms >= 0),
    error_json TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (run_id, attempt_number, sequence)
);

CREATE TABLE IF NOT EXISTS evaluation_state (
    evaluation_type TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    input_fingerprint TEXT NOT NULL,
    policy_version TEXT NOT NULL,
    provider_mode TEXT NOT NULL,
    last_run_id TEXT NOT NULL REFERENCES evaluation_runs(id),
    evaluated_at TEXT NOT NULL,
    PRIMARY KEY (evaluation_type, scope_id)
);

CREATE INDEX IF NOT EXISTS purchases_slot ON purchases(slot_id, created_at);
CREATE INDEX IF NOT EXISTS purchase_orders_status ON purchase_orders(status);
CREATE INDEX IF NOT EXISTS evaluation_runs_queue ON evaluation_runs(status, next_attempt_at);
CREATE INDEX IF NOT EXISTS evaluation_runs_leases ON evaluation_runs(status, lease_expires_at);
CREATE INDEX IF NOT EXISTS evaluation_runs_history ON evaluation_runs(created_at DESC, id DESC);
