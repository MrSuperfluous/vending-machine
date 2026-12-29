ALTER TABLE evaluation_state ADD COLUMN snapshot_json TEXT;
ALTER TABLE slots ADD COLUMN pricing_run_id TEXT REFERENCES evaluation_runs(id);
ALTER TABLE purchases ADD COLUMN pricing_run_id TEXT REFERENCES evaluation_runs(id);
ALTER TABLE purchases ADD COLUMN discount_bps INTEGER NOT NULL DEFAULT 0 CHECK (discount_bps BETWEEN 0 AND 10000);

CREATE TABLE evaluation_actions (
    id TEXT PRIMARY KEY NOT NULL,
    run_id TEXT NOT NULL REFERENCES evaluation_runs(id),
    attempt_number INTEGER NOT NULL CHECK (attempt_number > 0),
    sku_id TEXT REFERENCES skus(id),
    kind TEXT NOT NULL CHECK (kind IN ('pricing', 'promotion', 'procurement')),
    status TEXT NOT NULL CHECK (status IN ('COMPLETED', 'REJECTED', 'AWAITING_APPROVAL', 'APPROVED')),
    previous_json TEXT,
    proposed_json TEXT NOT NULL,
    validation_json TEXT,
    estimated_profit_minor INTEGER,
    basket_key TEXT,
    order_id TEXT UNIQUE REFERENCES purchase_orders(id),
    decision_key TEXT UNIQUE,
    decision_hash TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK ((kind = 'procurement' AND sku_id IS NULL)
        OR (kind <> 'procurement' AND (sku_id IS NOT NULL OR status = 'REJECTED'))),
    CHECK (status <> 'AWAITING_APPROVAL' OR (kind = 'procurement' AND basket_key IS NOT NULL)),
    CHECK ((status = 'APPROVED') = (order_id IS NOT NULL)),
    CHECK ((decision_key IS NULL) = (decision_hash IS NULL))
);

CREATE UNIQUE INDEX evaluation_actions_pending_basket
    ON evaluation_actions(basket_key) WHERE status = 'AWAITING_APPROVAL';
CREATE INDEX evaluation_actions_run ON evaluation_actions(run_id, attempt_number, created_at, id);
CREATE INDEX evaluation_actions_status ON evaluation_actions(status, created_at, id);
CREATE INDEX evaluation_actions_recent ON evaluation_actions(updated_at DESC, id);
CREATE INDEX purchases_pricing_run ON purchases(pricing_run_id, sku_id) WHERE dispense_status = 'dispensed';
CREATE INDEX purchases_observed_at ON purchases(created_at) WHERE dispense_status IN ('dispensed', 'jammed');
CREATE INDEX orders_delivered_at ON purchase_orders(delivered_at) WHERE status = 'delivered';
CREATE INDEX evaluation_runs_feedback_source ON evaluation_runs(updated_at DESC, id)
    WHERE trigger_type <> 'feedback' AND status IN ('completed', 'failed');

CREATE TABLE evaluation_feedback (
    id TEXT PRIMARY KEY NOT NULL,
    run_id TEXT NOT NULL REFERENCES evaluation_runs(id),
    scope_id TEXT NOT NULL,
    lesson TEXT NOT NULL,
    supporting_metrics_json TEXT NOT NULL,
    source_run_ids_json TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (run_id, scope_id)
);

CREATE INDEX evaluation_feedback_scope ON evaluation_feedback(scope_id, created_at DESC);
