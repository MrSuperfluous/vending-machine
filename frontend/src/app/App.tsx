import { useState } from "react";

import { ApiError, outcomeIsUncertain } from "../api/client";
import type { Slot } from "../api/types";
import { ProfitSummary } from "../features/evaluations/ProfitSummary";
import { RunHistory } from "../features/evaluations/RunHistory";
import { InstrumentationView } from "../features/instrumentation/InstrumentationView";
import { MachinePanel } from "../features/machine/MachinePanel";
import { PurchaseDialog } from "../features/machine/PurchaseDialog";
import type { PurchaseIntent } from "../features/machine/PurchaseDialog";
import { PurchasedItems } from "../features/machine/PurchasedItems";
import { MaintenancePanel } from "../features/manager/MaintenancePanel";
import { ManagerQueues } from "../features/manager/ManagerQueues";
import { useMaintenance } from "../hooks/useMaintenance";
import { useManagerQueues } from "../hooks/useManagerQueues";
import { useMachineState } from "../hooks/useMachineState";
import { usePurchasedItems } from "../hooks/usePurchasedItems";

const tabs = [
  { id: "dashboard", label: "Dashboard" },
  { id: "instrumentation", label: "Instrumentation" },
] as const;

type View = (typeof tabs)[number]["id"];

function Navigation({
  view,
  onSelect,
}: {
  view: View;
  onSelect: (view: View) => void;
}) {
  return (
    <div className="app-tabs" role="tablist" aria-label="Vending machine views">
      {tabs.map(({ id, label }, index) => (
        <button
          key={id}
          type="button"
          id={`${id}-tab`}
          role="tab"
          aria-selected={view === id}
          aria-controls={`${id}-view`}
          tabIndex={view === id ? 0 : -1}
          onClick={() => onSelect(id)}
          onKeyDown={(event) => {
            const destinations = {
              ArrowLeft: (index + tabs.length - 1) % tabs.length,
              ArrowRight: (index + 1) % tabs.length,
              Home: 0,
              End: tabs.length - 1,
            };
            const destination =
              destinations[event.key as keyof typeof destinations];
            const next = tabs[destination];
            if (!next) return;
            event.preventDefault();
            onSelect(next.id);
            const buttons =
              event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>(
                "[role=tab]",
              );
            buttons?.[destination]?.focus();
          }}
        >
          {label}
        </button>
      ))}
    </div>
  );
}

function newIntent(slot: Slot): PurchaseIntent {
  return {
    slotId: slot.id,
    product: slot.sku_name,
    priceMinor: slot.effective_price_minor,
    key: crypto.randomUUID(),
  };
}

export function App() {
  const [view, setView] = useState<View>("dashboard");
  const [selectedRun, setSelectedRun] = useState<string>();
  const [intent, setIntent] = useState<PurchaseIntent>();
  const [interrupted, setInterrupted] = useState(
    new Map<string, PurchaseIntent>(),
  );
  const {
    machine,
    history,
    detail,
    errors,
    loadingOlder,
    refresh,
    refreshDetail,
    loadOlder,
    buy,
  } = useMachineState(selectedRun);
  const queues = useManagerQueues(() => {
    void refresh(true);
    refreshDetail();
  });
  const maintenance = useMaintenance(() => {
    void refresh(true);
    void items.refresh(true);
  });
  const items = usePurchasedItems(
    () => {
      void refresh(true);
      void maintenance.refresh(true);
      refreshDetail();
    },
    (purchase) => {
      if (purchase.run_id) setSelectedRun(purchase.run_id);
    },
  );
  const skuNames = new Map(
    machine?.slots.map((slot) => [slot.sku_id, slot.sku_name]),
  );

  function showRun(id: string) {
    setSelectedRun(id);
    document.getElementById("history-heading")?.focus();
  }

  function selectSlot(slot: Slot) {
    setIntent(interrupted.get(slot.id) ?? newIntent(slot));
  }

  function removeInterrupted(slotId: string) {
    setInterrupted((previous) => {
      if (!previous.has(slotId)) return previous;
      const next = new Map(previous);
      next.delete(slotId);
      return next;
    });
  }

  async function reviewPrice(slotId: string) {
    const latest = await refresh(true);
    if (!latest) {
      throw new ApiError(
        "The current price could not be loaded. Try again.",
        "price_unavailable",
        0,
      );
    }
    const slot = latest.slots.find((entry) => entry.id === slotId);
    if (!slot?.available) {
      throw new ApiError(
        "This slot is currently unavailable.",
        "slot_unavailable",
        409,
      );
    }
    setIntent(newIntent(slot));
  }

  async function completePurchase(
    currentIntent: PurchaseIntent,
    password: string,
  ) {
    const { slotId, priceMinor, key } = currentIntent;
    try {
      const purchase = await buy(
        { slot_id: slotId, password, expected_price_minor: priceMinor },
        key,
      );
      removeInterrupted(slotId);
      items.remember(purchase);
      setIntent(undefined);
    } catch (error) {
      if (outcomeIsUncertain(error)) {
        setInterrupted((previous) =>
          new Map(previous).set(slotId, currentIntent),
        );
      } else if (
        error instanceof ApiError &&
        error.code !== "invalid_password"
      ) {
        removeInterrupted(slotId);
      }
      throw error;
    }
  }

  return (
    <main className="app-shell">
      <header className="app-header">
        <h1>Vending machine</h1>
        <span
          className={`connection ${errors.machineError ? "disconnected" : ""}`}
        >
          <span aria-hidden="true" />
          {errors.machineError
            ? "Connection issue"
            : machine
              ? "Connected"
              : "Connecting"}
        </span>
      </header>
      <Navigation view={view} onSelect={setView} />
      <div
        id="dashboard-view"
        role="tabpanel"
        aria-labelledby="dashboard-tab"
        hidden={view !== "dashboard"}
      >
        <div className="dashboard">
          <div className="dashboard-manager">
            <ProfitSummary profit={machine?.profit} />
            <ManagerQueues
              queues={queues}
              skuNames={skuNames}
              onShowRun={showRun}
            />
            <MaintenancePanel
              maintenance={maintenance}
              slots={machine?.slots}
            />
            <RunHistory
              runs={history?.runs}
              selectedRun={selectedRun}
              detail={detail}
              skuNames={skuNames}
              error={errors.historyError}
              detailError={errors.detailError}
              olderError={errors.olderError}
              hasOlder={!!history?.nextCursor}
              loadingOlder={loadingOlder}
              onSelect={setSelectedRun}
              onLoadOlder={() => void loadOlder()}
            />
          </div>
          <div className="dashboard-customer">
            <MachinePanel
              slots={machine?.slots}
              retryableSlots={interrupted}
              error={errors.machineError}
              onBuy={selectSlot}
              onRefresh={() => {
                void refresh(true);
                void items.refresh(true);
                void maintenance.refresh(true);
              }}
            />
            <PurchasedItems
              items={items}
              slots={machine?.slots}
              onShowRun={showRun}
            />
          </div>
        </div>
        {intent && (
          <PurchaseDialog
            key={intent.key}
            intent={intent}
            retry={interrupted.has(intent.slotId)}
            onReviewPrice={() => reviewPrice(intent.slotId)}
            onClose={() => setIntent(undefined)}
            onPurchase={completePurchase}
          />
        )}
      </div>
      <div
        id="instrumentation-view"
        role="tabpanel"
        aria-labelledby="instrumentation-tab"
        hidden={view !== "instrumentation"}
      >
        {view === "instrumentation" && <InstrumentationView />}
      </div>
    </main>
  );
}
