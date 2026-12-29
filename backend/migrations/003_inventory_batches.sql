CREATE TABLE slot_batches (
    id TEXT PRIMARY KEY NOT NULL,
    slot_id TEXT NOT NULL REFERENCES slots(id),
    qty INTEGER NOT NULL CHECK (qty >= 0),
    reserved_qty INTEGER NOT NULL CHECK (reserved_qty BETWEEN 0 AND qty),
    mrp_minor INTEGER NOT NULL CHECK (mrp_minor >= 0),
    cost_price_minor INTEGER NOT NULL CHECK (cost_price_minor >= 0),
    expires_at TEXT NOT NULL,
    received_order_item_id TEXT UNIQUE REFERENCES purchase_order_items(id)
);

CREATE INDEX slot_batches_inventory ON slot_batches(slot_id, expires_at, id) WHERE qty > 0;

INSERT INTO slot_batches (id, slot_id, qty, reserved_qty, mrp_minor, cost_price_minor, expires_at)
SELECT 'initial:' || id, id, qty, reserved_qty, mrp_minor, cost_price_minor, expires_at
FROM slots WHERE qty > 0;

-- The old selling price is constrained by one legacy MRP. The new SKU-wide
-- base is validated against the sellable batches when it is used or changed.
ALTER TABLE slots ADD COLUMN sku_price_minor INTEGER NOT NULL DEFAULT 0 CHECK (sku_price_minor >= 0);
UPDATE slots SET sku_price_minor = selling_price_minor;

ALTER TABLE purchases ADD COLUMN batch_id TEXT REFERENCES slot_batches(id);

UPDATE purchases SET batch_id = 'initial:' || slot_id
WHERE reservation_status = 'held' AND EXISTS (
    SELECT 1 FROM slot_batches AS batch
    WHERE batch.slot_id = purchases.slot_id
        AND batch.reserved_qty > 0
        AND batch.expires_at = purchases.expires_at
        AND batch.cost_price_minor = purchases.cost_price_minor
);
