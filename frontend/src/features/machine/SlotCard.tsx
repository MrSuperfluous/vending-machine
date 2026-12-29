import type { Slot } from "../../api/types";
import { money } from "../../components/format";

const reasonLabels: Record<string, string> = {
  slot_disabled: "Disabled",
  slot_blocked: "Blocked",
  slot_locked: "Locked after repeated faults",
  slot_empty: "Sold out",
};

export function SlotCard({
  slot,
  retry,
  onBuy,
}: {
  slot: Slot;
  retry: boolean;
  onBuy: () => void;
}) {
  const reason = reasonLabels[slot.availability_reason ?? ""] ?? "Unavailable";
  const mrp = slot.mrp_minor;

  return (
    <article className="slot">
      <div className="slot-code" aria-label={`Slot ${slot.code}`}>
        {slot.code}
      </div>
      <div className="slot-product">
        <h3>{slot.sku_name}</h3>
        <p>
          <span>{slot.sellable_qty} in stock</span>
          <span aria-hidden="true"> · </span>
          <span>{slot.reserved_qty} reserved</span>
        </p>
      </div>
      <div className="slot-sale">
        <div className="slot-prices">
          {mrp != null && mrp > slot.effective_price_minor && (
            <del aria-label={`Printed MRP ${money(mrp)}`}>{money(mrp)}</del>
          )}
          <strong>{money(slot.effective_price_minor)}</strong>
        </div>
        {retry && !slot.available && (
          <span className="slot-reason">{reason}</span>
        )}
        <button
          type="button"
          disabled={!retry && !slot.available}
          onClick={onBuy}
          aria-label={
            retry
              ? `Retry purchase of ${slot.sku_name}`
              : `Buy ${slot.sku_name}`
          }
        >
          {retry ? "Retry purchase" : slot.available ? "Buy" : reason}
        </button>
      </div>
    </article>
  );
}
