import type { Slot } from "../../api/types";
import { SlotCard } from "./SlotCard";

interface MachinePanelProps {
  slots?: Slot[];
  retryableSlots: { has(slotId: string): boolean };
  error?: string;
  onBuy: (slot: Slot) => void;
  onRefresh: () => void;
}

export function MachinePanel({
  slots,
  retryableSlots,
  error,
  onBuy,
  onRefresh,
}: MachinePanelProps) {
  return (
    <section className="panel machine-panel" aria-labelledby="machine-heading">
      <div className="panel-heading">
        <h2 id="machine-heading">Machine slots</h2>
        <button className="secondary small" type="button" onClick={onRefresh}>
          Refresh
        </button>
      </div>
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      {!slots && !error && (
        <p className="notice" role="status">
          Loading slots…
        </p>
      )}
      {slots?.length === 0 && (
        <p className="notice">No slots are configured.</p>
      )}
      {slots && (
        <div className="slots">
          {slots.map((slot) => (
            <SlotCard
              key={slot.id}
              slot={slot}
              retry={retryableSlots.has(slot.id)}
              onBuy={() => onBuy(slot)}
            />
          ))}
        </div>
      )}
    </section>
  );
}
