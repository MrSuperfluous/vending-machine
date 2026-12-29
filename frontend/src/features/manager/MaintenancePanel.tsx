import type {
  MaintenanceRequest,
  MaintenanceState,
  Slot,
} from "../../api/types";
import { money, words } from "../../components/format";
import type { useMaintenance } from "../../hooks/useMaintenance";

const percent = new Intl.NumberFormat("en-IN", {
  style: "percent",
  maximumFractionDigits: 2,
});

const triggerLabel: Record<string, string> = {
  failure_rate: "Dispense failure rate reached the threshold.",
  consecutive_failures: "Consecutive dispense failures reached the threshold.",
  legacy_safety_block: "This slot had an existing safety block.",
};

function RepairOutcome({ request }: { request: MaintenanceRequest }) {
  if (request.status !== "COMPLETED") return null;
  return (
    <div className="manager-date" role="status">
      <p>
        {request.repair_outcome === "REMOVED_STUCK_INVENTORY"
          ? `Repair completed. Removed ${request.inventory_loss_qty} stuck ${request.inventory_loss_qty === 1 ? "unit" : "units"}.`
          : "Repair completed without inventory loss."}
      </p>
      {request.inventory_loss_qty > 0 && (
        <p>
          Inventory loss {money(request.inventory_loss_minor)} · Refunded{" "}
          {money(request.refunded_minor)}
        </p>
      )}
    </div>
  );
}

function SlotMaintenance({
  slot,
  name,
  request,
  maintenance,
}: {
  slot: MaintenanceState["slots"][number];
  name: string;
  request?: MaintenanceRequest;
  maintenance: ReturnType<typeof useMaintenance>;
}) {
  const busy = maintenance.busy.has(slot.slot_id);
  const error = maintenance.failures.get(slot.slot_id);
  const awaiting = request?.status === "AWAITING_APPROVAL";
  const reconsider =
    request?.status === "REJECTED" && slot.health !== "healthy";
  const approval = request?.status === "APPROVED" ? request : undefined;

  return (
    <article className="manager-card">
      <div className="run-action-heading">
        <h3>{name}</h3>
        {request && (
          <span className={`run-status ${request.status.toLowerCase()}`}>
            {words(request.status.toLowerCase())}
          </span>
        )}
      </div>
      <dl className="manager-amounts">
        <div>
          <dt>Health</dt>
          <dd>{words(slot.health)}</dd>
        </div>
        <div>
          <dt>Recent failure rate</dt>
          <dd>
            {slot.attempt_count
              ? percent.format(slot.failure_rate_bps / 10_000)
              : "—"}
          </dd>
        </div>
        <div>
          <dt>Recent attempts</dt>
          <dd>{slot.attempt_count}</dd>
        </div>
      </dl>
      {request && request.status !== "COMPLETED" && (
        <p className="manager-date">
          {triggerLabel[request.trigger_reason] ??
            words(request.trigger_reason)}
        </p>
      )}
      {reconsider && (
        <p className="manager-date">The safety block remains in place.</p>
      )}
      {request && <RepairOutcome request={request} />}
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      <div className="manager-buttons">
        <button
          className="secondary small"
          type="button"
          aria-label={`Maintenance for ${name}`}
          disabled={!approval || busy}
          onClick={() => approval && void maintenance.act(approval, "execute")}
        >
          {busy && approval ? "Maintaining…" : "Maintenance"}
        </button>
        {request && (awaiting || reconsider) && (
          <button
            className="small"
            type="button"
            aria-label={`Approve maintenance for ${name}`}
            disabled={busy}
            onClick={() => void maintenance.act(request, "approve")}
          >
            {reconsider ? "Reconsider" : "Approve"}
          </button>
        )}
        {request && awaiting && (
          <button
            className="secondary small"
            type="button"
            aria-label={`Reject maintenance for ${name}`}
            disabled={busy}
            onClick={() => void maintenance.act(request, "reject")}
          >
            Reject
          </button>
        )}
      </div>
    </article>
  );
}

export function MaintenancePanel({
  slots,
  maintenance,
}: {
  slots?: Slot[];
  maintenance: ReturnType<typeof useMaintenance>;
}) {
  const names = new Map(slots?.map((slot) => [slot.id, slot.sku_name]));
  const latestBySlot = new Map<string, MaintenanceRequest>();
  for (const request of maintenance.state?.requests ?? []) {
    if (!latestBySlot.has(request.slot_id))
      latestBySlot.set(request.slot_id, request);
  }
  const awaitingCount = Array.from(latestBySlot.values()).filter(
    (request) => request.status === "AWAITING_APPROVAL",
  ).length;

  return (
    <section className="panel" aria-labelledby="maintenance-heading">
      <h2 id="maintenance-heading">Maintenance</h2>
      {awaitingCount > 0 && (
        <p className="notice" role="status">
          {awaitingCount} maintenance{" "}
          {awaitingCount === 1 ? "request" : "requests"} awaiting approval.
        </p>
      )}
      {maintenance.error && (
        <p className="notice error" role="alert">
          {maintenance.error}
        </p>
      )}
      {!maintenance.state && !maintenance.error && (
        <p className="notice">Loading maintenance status…</p>
      )}
      {maintenance.state?.slots.length === 0 && (
        <p className="notice">No slots are configured.</p>
      )}
      {maintenance.state?.slots.map((slot) => (
        <SlotMaintenance
          key={slot.slot_id}
          slot={slot}
          name={names.get(slot.slot_id) ?? slot.slot_id}
          request={latestBySlot.get(slot.slot_id)}
          maintenance={maintenance}
        />
      ))}
    </section>
  );
}
