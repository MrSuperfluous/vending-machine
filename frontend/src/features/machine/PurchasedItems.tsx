import type { Purchase, Slot } from "../../api/types";
import { money } from "../../components/format";
import {
  hasReservation,
  type usePurchasedItems,
} from "../../hooks/usePurchasedItems";

function purchaseStatus(purchase: Purchase, name: string) {
  switch (purchase.dispense_status) {
    case "PENDING":
      return "Ready to dispense";
    case "FAILED":
      return "Dispense failed. Item remains reserved.";
    case "CANCELED":
      return `${name} purchase canceled. Payment released.`;
    case "COMPLETED":
      return `${name} dispensed. Paid ${money(purchase.charged_minor)}.`;
  }
}

function PurchasedItem({
  purchase,
  slot,
  onShowRun,
  items,
}: {
  purchase: Purchase;
  slot?: Slot;
  onShowRun: (id: string) => void;
  items: ReturnType<typeof usePurchasedItems>;
}) {
  const name = slot?.sku_name ?? purchase.sku_id;
  const busy = items.busy.has(purchase.id);
  const error = items.failures.get(purchase.id);
  const runID = purchase.run_id;
  const action =
    purchase.dispense_status === "FAILED" ? "Retry dispense" : "Dispense";
  const canDispense =
    slot?.enabled &&
    slot.health === "healthy" &&
    (purchase.dispense_status !== "FAILED" || !!purchase.last_attempt_id);

  return (
    <article className="manager-card purchased-item">
      <div className="run-action-heading">
        <h3>{name}</h3>
        <strong>{money(purchase.price_minor)}</strong>
      </div>
      <p className="manager-date" role="status">
        {purchaseStatus(purchase, name)}
      </p>
      {hasReservation(purchase) && !canDispense && slot && (
        <p className="manager-date">Dispensing is unavailable for this slot.</p>
      )}
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      <div className="manager-buttons">
        {hasReservation(purchase) && (
          <button
            className="small"
            type="button"
            disabled={busy || !canDispense}
            aria-label={`${action} ${name}`}
            onClick={() => void items.dispense(purchase)}
          >
            {busy ? "Dispensing…" : action}
          </button>
        )}
        {runID && (
          <button
            className="secondary small"
            type="button"
            onClick={() => onShowRun(runID)}
          >
            Show evaluation
          </button>
        )}
      </div>
    </article>
  );
}

export function PurchasedItems({
  items,
  slots,
  onShowRun,
}: {
  items: ReturnType<typeof usePurchasedItems>;
  slots?: Slot[];
  onShowRun: (id: string) => void;
}) {
  const bySlot = new Map(slots?.map((slot) => [slot.id, slot]));
  return (
    <section className="panel" aria-labelledby="purchased-items-heading">
      <h2 id="purchased-items-heading">Purchased items</h2>
      {items.error && (
        <p className="notice error" role="alert">
          {items.error}
        </p>
      )}
      {!items.purchases && !items.error && (
        <p className="notice">Loading purchases…</p>
      )}
      {items.purchases?.length === 0 && (
        <p className="notice">No purchased items yet.</p>
      )}
      {items.purchases?.map((purchase) => (
        <PurchasedItem
          key={purchase.id}
          purchase={purchase}
          slot={bySlot.get(purchase.slot_id)}
          items={items}
          onShowRun={onShowRun}
        />
      ))}
    </section>
  );
}
