import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";

import type { MaintenanceRequest, Purchase } from "../api/types";
import { App } from "./App";
import { reservedWater, serve, stamp, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

test("keeps a rejected slot blocked and clears only the stuck purchase after approved repair", async () => {
  const user = userEvent.setup();
  const metrics = {
    attempt_count: 3,
    failed_count: 3,
    failure_rate_bps: 10_000,
    consecutive_failures: 3,
  };
  let request: MaintenanceRequest = {
    ...{ id: "maintenance-1", slot_id: water.id, metrics },
    status: "AWAITING_APPROVAL",
    trigger_reason: "consecutive_failures",
    inventory_loss_minor: 0,
    inventory_loss_qty: 0,
    refunded_minor: 0,
    created_at: stamp,
    updated_at: stamp,
  };
  let stuck: Purchase = {
    ...reservedWater,
    dispense_status: "FAILED",
    last_attempt_id: "attempt-3",
  };
  const unaffected: Purchase = { ...reservedWater, id: "purchase-2" };
  const calls: string[] = [];
  serve(
    (url, init) => {
      const repaired = request.status === "COMPLETED";
      switch (url.pathname) {
        case "/api/state": {
          const machine = state({
            ...water,
            qty: repaired ? 7 : 8,
            sellable_qty: 6,
            reserved_qty: repaired ? 1 : 2,
            health: repaired ? "healthy" : "blocked",
            available: repaired,
            availability_reason: repaired ? undefined : "slot_blocked",
          });
          return Response.json({
            ...machine,
            profit: {
              ...machine.profit,
              inventory_loss_minor: repaired ? 1000 : 0,
            },
          });
        }
        case "/api/purchases/pending":
          return Response.json({
            purchases: repaired ? [unaffected] : [stuck, unaffected],
          });
        case "/api/purchases/purchase-1":
          return Response.json(stuck);
        case "/api/maintenance-requests":
          return Response.json({
            requests: [request],
            slots: [
              {
                slot_id: water.id,
                health: repaired ? "healthy" : "blocked",
                ...(repaired
                  ? {
                      attempt_count: 0,
                      failed_count: 0,
                      failure_rate_bps: 0,
                      consecutive_failures: 0,
                    }
                  : metrics),
              },
            ],
          });
        case "/api/maintenance-requests/maintenance-1/reject":
        case "/api/maintenance-requests/maintenance-1/approve":
        case "/api/maintenance-requests/maintenance-1/execute": {
          const action = url.pathname.split("/").at(-1)!;
          expect(init?.method).toBe("POST");
          expect(
            new Headers(init?.headers).get("Idempotency-Key"),
          ).toBeTruthy();
          calls.push(action);
          if (action === "execute") {
            request = {
              ...request,
              status: "COMPLETED",
              repair_outcome: "REMOVED_STUCK_INVENTORY",
              inventory_loss_qty: 1,
              inventory_loss_minor: 1000,
            };
            stuck = {
              ...stuck,
              dispense_status: "CANCELED",
              reservation_status: "released",
            };
          } else {
            request = {
              ...request,
              status: action === "approve" ? "APPROVED" : "REJECTED",
            };
          }
          return Response.json(request);
        }
        default:
          return Response.json({ runs: [] });
      }
    },
    false,
    "both",
  );

  render(<App />);
  const maintenance = screen.getByRole("region", { name: "Maintenance" });
  const items = screen.getByRole("region", { name: "Purchased items" });
  const repair = await within(maintenance).findByRole("button", {
    name: "Maintenance for Water",
  });
  expect(repair).toBeDisabled();
  expect(within(maintenance).getByText("100%")).toBeVisible();
  expect(within(maintenance).getByText("Awaiting approval")).toBeVisible();
  expect(
    within(items).getByRole("button", { name: "Retry dispense Water" }),
  ).toBeDisabled();

  await user.click(
    within(maintenance).getByRole("button", {
      name: "Reject maintenance for Water",
    }),
  );
  expect(
    await within(maintenance).findByText("The safety block remains in place."),
  ).toBeVisible();
  expect(screen.getByRole("button", { name: "Buy Water" })).toBeDisabled();
  expect(repair).toBeDisabled();

  await user.click(
    within(maintenance).getByRole("button", {
      name: "Approve maintenance for Water",
    }),
  );
  expect(await within(maintenance).findByText("Approved")).toBeVisible();
  expect(repair).toBeEnabled();
  await user.click(repair);
  expect(
    await within(maintenance).findByText(
      "Repair completed. Removed 1 stuck unit.",
    ),
  ).toBeVisible();
  expect(
    within(maintenance).getByText("Inventory loss ₹10.00 · Refunded ₹0.00"),
  ).toBeVisible();
  expect(
    await within(items).findByText(
      "Water purchase canceled. Payment released.",
    ),
  ).toBeVisible();
  expect(
    within(items).getByRole("button", { name: "Dispense Water" }),
  ).toBeEnabled();
  expect(
    within(items).queryByRole("button", { name: "Retry dispense Water" }),
  ).not.toBeInTheDocument();
  expect(calls).toEqual(["reject", "approve", "execute"]);
});
