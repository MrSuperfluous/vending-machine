import { useCallback, useEffect, useRef, useState } from "react";

import { api, errorMessage } from "../api/client";
import type { EvaluationAction, PendingOrder } from "../api/types";
import { evidenceObject } from "../components/Evidence";

type Operation = "approve" | "reject" | "deliver";
type Queue = "actions" | "orders";

interface ManagerFeedback {
  message: string;
  error?: boolean;
}

interface Queues {
  actions?: EvaluationAction[];
  orders?: PendingOrder[];
  actionsError?: string;
  ordersError?: string;
}

function actionFeedback(
  action: EvaluationAction,
  operation: Operation,
): ManagerFeedback {
  const status = action.status.toLowerCase().replaceAll("_", " ");
  if (operation !== "approve" || action.status !== "REJECTED")
    return { message: `Action ${status}.` };

  const approvalIssues = evidenceObject(action.validation).approval_issues;
  const reasons = Array.isArray(approvalIssues)
    ? approvalIssues.flatMap((issue: unknown) => {
        const reason = evidenceObject(issue).message;
        return typeof reason === "string" ? [reason] : [];
      })
    : [];
  return {
    message: ["Approval was rejected.", ...reasons].join(" "),
    error: true,
  };
}

export function useManagerQueues(onChange: () => void) {
  const [queues, setQueues] = useState<Queues>({});
  const [busy, setBusy] = useState<ReadonlySet<string>>(new Set());
  const [feedback, setFeedback] = useState<
    Partial<Record<Queue, ManagerFeedback>>
  >({});
  const activeRefresh = useRef<AbortController | null>(null);
  const running = useRef(new Map<string, AbortController>());
  const keys = useRef(new Map<string, string>());

  const refresh = useCallback(async (force = false) => {
    if (activeRefresh.current && !force) return;
    activeRefresh.current?.abort();
    const controller = new AbortController();
    activeRefresh.current = controller;
    const [actions, orders] = await Promise.allSettled([
      api.getPendingActions(controller.signal),
      api.getPendingOrders(controller.signal),
    ]);
    if (controller.signal.aborted || activeRefresh.current !== controller)
      return;
    activeRefresh.current = null;
    setQueues((previous) => ({
      actions:
        actions.status === "fulfilled"
          ? actions.value.actions
          : previous.actions,
      orders:
        orders.status === "fulfilled" ? orders.value.orders : previous.orders,
      actionsError:
        actions.status === "rejected"
          ? errorMessage(actions.reason)
          : undefined,
      ordersError:
        orders.status === "rejected" ? errorMessage(orders.reason) : undefined,
    }));
  }, []);

  useEffect(() => {
    const mutations = running.current;
    const reconnect = () => void refresh(true);
    const interval = window.setInterval(() => void refresh(), 2_000);
    window.addEventListener("online", reconnect);
    void refresh();
    return () => {
      window.removeEventListener("online", reconnect);
      window.clearInterval(interval);
      activeRefresh.current?.abort();
      activeRefresh.current = null;
      mutations.forEach((controller) => controller.abort());
      mutations.clear();
    };
  }, [refresh]);

  async function act(id: string, operation: Operation) {
    const queue = operation === "deliver" ? "orders" : "actions";
    const item = `${queue}:${id}`;
    if (running.current.has(item)) return;
    const controller = new AbortController();
    const operationKey = `${operation}:${id}`;
    const key = keys.current.get(operationKey) ?? crypto.randomUUID();
    running.current.set(item, controller);
    keys.current.set(operationKey, key);
    setBusy(new Set(running.current.keys()));
    setFeedback((previous) => ({ ...previous, [queue]: undefined }));

    try {
      let result: ManagerFeedback;
      if (operation === "deliver") {
        const order = await api.deliverOrder(id, key, controller.signal);
        if (controller.signal.aborted) return;
        result = { message: `Order ${order.status}.` };
        if (order.status === "delivered") {
          setQueues((previous) => ({
            ...previous,
            orders: previous.orders?.filter((entry) => entry.id !== id),
          }));
        }
      } else {
        const action = await api.decideAction(
          id,
          operation,
          key,
          controller.signal,
        );
        if (controller.signal.aborted) return;
        result = actionFeedback(action, operation);
        if (action.status !== "AWAITING_APPROVAL") {
          setQueues((previous) => ({
            ...previous,
            actions: previous.actions?.filter((entry) => entry.id !== id),
          }));
        }
      }
      keys.current.delete(operationKey);
      setFeedback((previous) => ({ ...previous, [queue]: result }));
    } catch (cause) {
      if (!controller.signal.aborted) {
        setFeedback((previous) => ({
          ...previous,
          [queue]: { message: errorMessage(cause), error: true },
        }));
      }
    } finally {
      if (!controller.signal.aborted) {
        running.current.delete(item);
        setBusy(new Set(running.current.keys()));
        void refresh(true);
        onChange();
      }
    }
  }

  return { ...queues, busy, feedback, act };
}
