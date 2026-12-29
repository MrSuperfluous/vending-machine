import type {
  DispenseResult,
  EvaluationAction,
  InstrumentationRunDetail,
  InstrumentationSummary,
  MachineState,
  MaintenanceOperation,
  MaintenanceRequest,
  MaintenanceState,
  PendingOrder,
  Purchase,
  PurchaseRequest,
  RunDetail,
  RunPage,
} from "./types";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly code: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

function hasError(body: unknown): body is {
  error: { code: string; message: string };
} {
  if (!body || typeof body !== "object" || !("error" in body)) return false;
  const error = body.error;
  return (
    !!error &&
    typeof error === "object" &&
    "code" in error &&
    typeof error.code === "string" &&
    "message" in error &&
    typeof error.message === "string"
  );
}

async function request<T>(path: string, options: RequestInit): Promise<T> {
  const timeout = AbortSignal.timeout(12_000);
  const signal = options.signal
    ? AbortSignal.any([options.signal, timeout])
    : timeout;

  try {
    const response = await fetch(`/api${path}`, { ...options, signal });
    const body: unknown = await response.json().catch((error: unknown) => {
      if (signal.aborted) throw error;
      return undefined;
    });
    if (!response.ok) {
      if (hasError(body)) {
        throw new ApiError(
          body.error.message,
          body.error.code,
          response.status,
        );
      }
      throw new ApiError(
        "The machine could not complete the request.",
        "http",
        response.status,
      );
    }
    if (body === undefined) {
      throw new ApiError(
        "The machine sent an unreadable response.",
        "invalid_response",
        response.status,
      );
    }
    return body as T;
  } catch (error) {
    if (options.signal?.aborted || error instanceof ApiError) throw error;
    if (timeout.aborted) {
      throw new ApiError(
        "The machine took too long to respond. Try again.",
        "timeout",
        0,
      );
    }
    throw new ApiError(
      "The machine could not be reached. Try again.",
      "network",
      0,
    );
  }
}

export const api = {
  getState: (signal: AbortSignal) =>
    request<MachineState>("/state", { signal }),
  getPendingPurchases: (signal: AbortSignal) =>
    request<{ purchases: Purchase[] }>("/purchases/pending", { signal }),
  getPurchase: (id: string, signal: AbortSignal) =>
    request<Purchase>(`/purchases/${encodeURIComponent(id)}`, { signal }),
  dispense: (
    id: string,
    key: string,
    signal: AbortSignal,
    retryAttemptId?: string,
  ) =>
    request<DispenseResult>(`/purchases/${encodeURIComponent(id)}/dispense`, {
      signal,
      method: "POST",
      headers: retryAttemptId
        ? { "Idempotency-Key": key, "Content-Type": "application/json" }
        : { "Idempotency-Key": key },
      body: retryAttemptId
        ? JSON.stringify({ retry_attempt_id: retryAttemptId })
        : undefined,
    }),
  getMaintenance: (signal: AbortSignal) =>
    request<MaintenanceState>("/maintenance-requests", { signal }),
  maintain: (
    id: string,
    operation: MaintenanceOperation,
    key: string,
    signal: AbortSignal,
  ) =>
    request<MaintenanceRequest>(
      `/maintenance-requests/${encodeURIComponent(id)}/${operation}`,
      {
        signal,
        method: "POST",
        headers: { "Idempotency-Key": key },
      },
    ),
  getRuns: (signal: AbortSignal, cursor?: string) => {
    const query = new URLSearchParams({ limit: "20" });
    if (cursor) query.set("cursor", cursor);
    return request<RunPage>(`/evaluation-runs?${query}`, { signal });
  },
  getRun: (id: string, signal: AbortSignal) =>
    request<RunDetail>(`/evaluation-runs/${encodeURIComponent(id)}`, {
      signal,
    }),
  getInstrumentationSummary: (signal: AbortSignal) =>
    request<InstrumentationSummary>("/instrumentation/summary?limit=50", {
      signal,
    }),
  getInstrumentationRun: (id: string, signal: AbortSignal) =>
    request<InstrumentationRunDetail>(
      `/instrumentation/runs/${encodeURIComponent(id)}`,
      { signal },
    ),
  getPendingActions: (signal: AbortSignal) =>
    request<{ actions: EvaluationAction[] }>("/evaluation-actions/pending", {
      signal,
    }),
  decideAction: (
    id: string,
    decision: "approve" | "reject",
    key: string,
    signal: AbortSignal,
  ) =>
    request<EvaluationAction>(
      `/evaluation-actions/${encodeURIComponent(id)}/${decision}`,
      {
        signal,
        method: "POST",
        headers: { "Idempotency-Key": key },
      },
    ),
  getPendingOrders: (signal: AbortSignal) =>
    request<{ orders: PendingOrder[] }>("/purchase-orders", { signal }),
  deliverOrder: (id: string, key: string, signal: AbortSignal) =>
    request<PendingOrder>(
      `/purchase-orders/${encodeURIComponent(id)}/mock-delivery`,
      {
        signal,
        method: "POST",
        headers: { "Idempotency-Key": key },
      },
    ),
  buy: (purchase: PurchaseRequest, key: string, signal: AbortSignal) =>
    request<Purchase>("/purchases", {
      signal,
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Idempotency-Key": key,
      },
      body: JSON.stringify(purchase),
    }),
};

export function errorMessage(error: unknown): string {
  return error instanceof ApiError
    ? error.message
    : "Something went wrong. Try again.";
}

export function outcomeIsUncertain(error: unknown): boolean {
  return (
    !(error instanceof ApiError) ||
    error.status === 0 ||
    error.status === 408 ||
    error.status >= 500 ||
    error.code === "invalid_response"
  );
}
