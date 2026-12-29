import { useCallback, useRef } from "react";

import { api } from "../api/client";
import type { Purchase } from "../api/types";
import {
  useIdempotentOperations,
  useOperationalQueue,
} from "./useOperationalQueue";

export function hasReservation(purchase: Purchase) {
  return (
    purchase.dispense_status === "PENDING" ||
    purchase.dispense_status === "FAILED"
  );
}

export function usePurchasedItems(
  onChange: () => void,
  onDispensed: (purchase: Purchase) => void,
) {
  const known = useRef(new Map<string, Purchase>());

  const load = useCallback(async (signal: AbortSignal) => {
    const { purchases } = await api.getPendingPurchases(signal);
    const pendingIDs = new Set(purchases.map((purchase) => purchase.id));
    // A reservation can end in another tab or during repair. Read its terminal
    // state so the customer keeps the outcome in the current session.
    const missing = [...known.current.values()].filter(
      (purchase) => hasReservation(purchase) && !pendingIDs.has(purchase.id),
    );
    const finished = await Promise.allSettled(
      missing.map((purchase) => api.getPurchase(purchase.id, signal)),
    );
    signal.throwIfAborted();
    for (const purchase of purchases) known.current.set(purchase.id, purchase);
    for (const result of finished) {
      if (result.status === "fulfilled")
        known.current.set(result.value.id, result.value);
    }
    return [...known.current.values()];
  }, []);
  const queue = useOperationalQueue(load);

  function record(purchase: Purchase) {
    known.current.set(purchase.id, purchase);
    queue.setData([...known.current.values()]);
  }

  const operations = useIdempotentOperations(
    (purchase: Purchase, key, signal) =>
      api.dispense(
        purchase.id,
        key,
        signal,
        purchase.dispense_status === "FAILED"
          ? purchase.last_attempt_id
          : undefined,
      ),
    (result) => {
      record(result.purchase);
      onDispensed(result.purchase);
    },
    () => {
      void queue.refresh(true);
      onChange();
    },
  );

  return {
    purchases: queue.data,
    error: queue.error,
    refresh: queue.refresh,
    remember: (purchase: Purchase) => {
      // A Buy replay contains the original reservation, even if it was dispensed elsewhere.
      if (!known.current.has(purchase.id)) record(purchase);
      void queue.refresh(true);
    },
    dispense: (purchase: Purchase) =>
      operations.run(purchase.id, "dispense", purchase),
    busy: operations.busy,
    failures: operations.failures,
  };
}
