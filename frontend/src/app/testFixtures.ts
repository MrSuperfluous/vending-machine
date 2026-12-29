import { vi } from "vitest";

import type { EvaluationRun, Purchase, Slot } from "../api/types";

export const stamp = "2026-12-08T08:10:00Z";

export const water: Slot = {
  id: "slot-1",
  code: "A1",
  sku_id: "sku-water",
  sku_name: "Water",
  health: "healthy",
  enabled: true,
  capacity: 10,
  qty: 8,
  reserved_qty: 0,
  sellable_qty: 8,
  selling_price_minor: 3000,
  effective_price_minor: 3000,
  discount_bps: 0,
  fault_count: 0,
  available: true,
};

export const run: EvaluationRun = {
  id: "run-1",
  trigger_type: "purchase",
  status: "queued",
  attempt_count: 0,
  provider_mode: "stub",
  created_at: stamp,
  updated_at: stamp,
};

export const reservedWater: Purchase = {
  id: "purchase-1",
  slot_id: water.id,
  sku_id: water.sku_id,
  price_minor: 3000,
  cost_minor: 1000,
  expires_at: "2027-01-18T08:00:00Z",
  charged_minor: 0,
  payment_status: "authorized",
  dispense_status: "PENDING",
  reservation_status: "held",
  simulator_outcome: "",
  created_at: stamp,
};

export function state(...slots: Slot[]) {
  return {
    slots,
    profit: {
      revenue_minor: 3000,
      merchandise_cogs_minor: 1000,
      freight_minor: 500,
      net_profit_minor: 1500,
    },
  };
}

export function serve(
  handler: (url: URL, init?: RequestInit) => Response | Promise<Response>,
  manager = false,
  operations?: "purchases" | "maintenance" | "both",
) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const parsed = new URL(url, "http://machine.test");
      if (!manager && parsed.pathname === "/api/evaluation-actions/pending")
        return Response.json({ actions: [] });
      if (!manager && parsed.pathname === "/api/purchase-orders")
        return Response.json({ orders: [] });
      if (
        operations !== "purchases" &&
        operations !== "both" &&
        parsed.pathname === "/api/purchases/pending"
      )
        return Response.json({ purchases: [] });
      if (
        operations !== "maintenance" &&
        operations !== "both" &&
        parsed.pathname === "/api/maintenance-requests"
      )
        return Response.json({ requests: [], slots: [] });
      return handler(parsed, init);
    }),
  );
}
