import { useCallback, useEffect, useRef, useState } from "react";

import { errorMessage, outcomeIsUncertain } from "../api/client";

export function useOperationalQueue<T>(
  load: (signal: AbortSignal) => Promise<T>,
) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<string>();
  const active = useRef<AbortController | null>(null);

  const refresh = useCallback(
    async (force = false) => {
      if (active.current && !force) return;
      active.current?.abort();
      const controller = new AbortController();
      active.current = controller;
      try {
        const result = await load(controller.signal);
        if (active.current === controller) {
          setData(result);
          setError(undefined);
        }
      } catch (cause) {
        if (active.current === controller) setError(errorMessage(cause));
      } finally {
        if (active.current === controller) active.current = null;
      }
    },
    [load],
  );

  useEffect(() => {
    void refresh();
    const reconnect = () => void refresh(true);
    const interval = window.setInterval(() => void refresh(), 2_000);
    window.addEventListener("online", reconnect);
    return () => {
      window.clearInterval(interval);
      window.removeEventListener("online", reconnect);
      active.current?.abort();
      active.current = null;
    };
  }, [refresh]);

  return { data, error, refresh, setData };
}

export function useIdempotentOperations<Input, Result>(
  submit: (intent: Input, key: string, signal: AbortSignal) => Promise<Result>,
  onComplete: (result: Result) => void,
  onSettled: () => void,
) {
  const [busy, setBusy] = useState<ReadonlySet<string>>(new Set());
  const [failures, setFailures] = useState<ReadonlyMap<string, string>>(
    new Map(),
  );
  const active = useRef(new Map<string, AbortController>());
  const retained = useRef(new Map<string, { intent: Input; key: string }>());

  useEffect(() => {
    const controllers = active.current;
    return () => {
      controllers.forEach((controller) => controller.abort());
      controllers.clear();
    };
  }, []);

  async function run(id: string, operation: string, intent: Input) {
    if (active.current.has(id)) return;
    const operationID = `${operation}:${id}`;
    const request = retained.current.get(operationID) ?? {
      intent,
      key: crypto.randomUUID(),
    };
    const controller = new AbortController();
    retained.current.set(operationID, request);
    active.current.set(id, controller);
    setBusy(new Set(active.current.keys()));
    setFailures((previous) => {
      const next = new Map(previous);
      next.delete(id);
      return next;
    });

    try {
      const result = await submit(
        request.intent,
        request.key,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      retained.current.delete(operationID);
      onComplete(result);
    } catch (cause) {
      if (controller.signal.aborted) return;
      if (!outcomeIsUncertain(cause)) retained.current.delete(operationID);
      setFailures((previous) => new Map(previous).set(id, errorMessage(cause)));
    } finally {
      if (!controller.signal.aborted) {
        active.current.delete(id);
        setBusy(new Set(active.current.keys()));
        onSettled();
      }
    }
  }

  return { busy, failures, run };
}
