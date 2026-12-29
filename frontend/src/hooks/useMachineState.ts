import { useCallback, useEffect, useRef, useState } from "react";

import { api, errorMessage } from "../api/client";
import type {
  EvaluationRun,
  MachineState,
  PurchaseRequest,
  RunDetail,
} from "../api/types";

const pollInterval = 2_000;

interface History {
  runs: EvaluationRun[];
  nextCursor?: string;
  hasOlderPages: boolean;
}

function mergeRuns(preferred: EvaluationRun[], fallback: EvaluationRun[]) {
  const seen = new Set(preferred.map((run) => run.id));
  return [...preferred, ...fallback.filter((run) => !seen.has(run.id))];
}

function useRunDetail(runId: string | undefined) {
  const [detail, setDetail] = useState<RunDetail>();
  const [detailVersion, setDetailVersion] = useState(0);
  const [error, setError] = useState<{ runId: string; message: string }>();

  useEffect(() => {
    if (!runId) return;
    const controller = new AbortController();
    let busy = false;

    async function refresh(id: string) {
      if (busy) return;
      busy = true;
      try {
        const result = await api.getRun(id, controller.signal);
        if (!controller.signal.aborted) {
          setDetail(result);
          setError(undefined);
        }
      } catch (cause) {
        if (!controller.signal.aborted)
          setError({ runId: id, message: errorMessage(cause) });
      } finally {
        busy = false;
      }
    }

    void refresh(runId);
    const interval = window.setInterval(
      () => void refresh(runId),
      pollInterval,
    );
    return () => {
      controller.abort();
      window.clearInterval(interval);
    };
  }, [runId, detailVersion]);

  return {
    detail: detail?.run.id === runId ? detail : undefined,
    detailError: error?.runId === runId ? error?.message : undefined,
    refreshDetail: () => setDetailVersion((previous) => previous + 1),
  };
}

export function useMachineState(runId?: string) {
  const [machine, setMachine] = useState<MachineState>();
  const [history, setHistory] = useState<History>();
  const [machineError, setMachineError] = useState<string>();
  const [historyError, setHistoryError] = useState<string>();
  const [olderError, setOlderError] = useState<string>();
  const [loadingOlder, setLoadingOlder] = useState(false);
  const activeRefresh = useRef<AbortController | null>(null);
  const activePage = useRef<AbortController | null>(null);
  const activePurchase = useRef<AbortController | null>(null);
  const { detail, detailError, refreshDetail } = useRunDetail(runId);

  const refresh = useCallback(async (force = false) => {
    if (activeRefresh.current && !force) return;
    activeRefresh.current?.abort();
    const controller = new AbortController();
    activeRefresh.current = controller;

    const [stateResult, runsResult] = await Promise.allSettled([
      api.getState(controller.signal),
      api.getRuns(controller.signal),
    ]);
    if (controller.signal.aborted || activeRefresh.current !== controller)
      return;
    activeRefresh.current = null;

    if (stateResult.status === "fulfilled") {
      setMachine(stateResult.value);
      setMachineError(undefined);
    } else {
      setMachineError(errorMessage(stateResult.reason));
    }

    if (runsResult.status === "fulfilled") {
      const page = runsResult.value;
      setHistory((previous) => ({
        runs: mergeRuns(page.runs, previous?.runs ?? []),
        nextCursor: previous?.hasOlderPages
          ? previous.nextCursor
          : page.next_cursor,
        hasOlderPages: previous?.hasOlderPages ?? false,
      }));
      setHistoryError(undefined);
    } else {
      setHistoryError(errorMessage(runsResult.reason));
    }
    return stateResult.status === "fulfilled" ? stateResult.value : undefined;
  }, []);

  useEffect(() => {
    void refresh();
    const interval = window.setInterval(() => void refresh(), pollInterval);
    const reconnect = () => void refresh(true);
    window.addEventListener("online", reconnect);
    return () => {
      window.clearInterval(interval);
      window.removeEventListener("online", reconnect);
      activeRefresh.current?.abort();
      activeRefresh.current = null;
      activePage.current?.abort();
      activePurchase.current?.abort();
    };
  }, [refresh]);

  async function loadOlder() {
    const cursor = history?.nextCursor;
    if (!cursor || activePage.current) return;
    const controller = new AbortController();
    activePage.current = controller;
    setLoadingOlder(true);
    setOlderError(undefined);
    try {
      const page = await api.getRuns(controller.signal, cursor);
      if (!controller.signal.aborted) {
        setHistory((previous) => ({
          runs: mergeRuns(previous?.runs ?? [], page.runs),
          nextCursor: page.next_cursor,
          hasOlderPages: true,
        }));
      }
    } catch (cause) {
      if (!controller.signal.aborted) setOlderError(errorMessage(cause));
    } finally {
      activePage.current = null;
      if (!controller.signal.aborted) setLoadingOlder(false);
    }
  }

  async function buy(request: PurchaseRequest, key: string) {
    const controller = new AbortController();
    activePurchase.current = controller;
    try {
      return await api.buy(request, key, controller.signal);
    } finally {
      if (!controller.signal.aborted) {
        activePurchase.current = null;
        void refresh(true);
      }
    }
  }

  return {
    machine,
    history,
    detail,
    refreshDetail,
    errors: { machineError, historyError, olderError, detailError },
    loadingOlder,
    refresh,
    loadOlder,
    buy,
  };
}
