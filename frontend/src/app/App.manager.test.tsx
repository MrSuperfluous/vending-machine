import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";

import type { EvaluationAction, PendingOrder, RunDetail } from "../api/types";
import { App } from "./App";
import { run, serve, stamp, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

const procurementAction: EvaluationAction = {
  id: "proposal-1",
  run_id: run.id,
  kind: "procurement",
  status: "AWAITING_APPROVAL",
  proposed: {
    items: [{ sku_id: water.sku_id, qty: 1 }],
    quote: {
      merchandise_total_minor: 1000,
      delivery_fee_minor: 300,
      total_minor: 1300,
      expected_delivery_at: stamp,
    },
  },
  estimated_profit_minor: 1100,
  attempt: 1,
  created_at: stamp,
  updated_at: stamp,
};

const acceptedOrder: PendingOrder = {
  id: "order-1",
  status: "accepted",
  items: [
    {
      id: "item-1",
      sku_id: water.sku_id,
      qty: 1,
      unit_cost_minor: 1000,
      allocated_delivery_fee_minor: 300,
    },
  ],
  merchandise_total_minor: 1000,
  delivery_fee_minor: 300,
  total_minor: 1300,
  expected_delivery_at: stamp,
  run_id: run.id,
};

test("renders agent stages, recorded actions and API-attributed profit", async () => {
  const user = userEvent.setup();
  const liveRun = {
    ...run,
    status: "completed",
    provider_mode: "groq",
    attempt_count: 1,
    outcome: { gate_required: true, estimated_profit_impact_minor: 2345 },
  };
  const steps = [
    {
      step_type: "input_preparation",
      output: {
        machine_profit: 5070,
        inventory: [{ batches: [{ expires_at: "2026-12-31T17:00:00Z" }] }],
        expiry_risk: "near",
      },
    },
    {
      step_type: "commercial_gate",
      output: { reasons: ["shelf demand changed"] },
    },
    { step_type: "agent_handoff", output: { specialist: "pricing" } },
    {
      step_type: "agent_execution",
      output: { agent: "manager", response: "Adjust price" },
    },
    { step_type: "tool_call", output: { slot_count: 5 } },
    { step_type: "correction", output: { corrected: true } },
    { step_type: "validation", output: { valid: true } },
  ];
  const detail: RunDetail = {
    run: liveRun,
    trigger_payload: { sku_id: water.sku_id },
    actions: [
      procurementAction,
      {
        ...procurementAction,
        id: "pricing-1",
        kind: "pricing",
        sku_id: water.sku_id,
        status: "COMPLETED",
        previous: { selling_price_minor: 3000 },
        proposed: {
          combined: { selling_price_minor: 3100 },
          recommendation: { rationale: "More demand" },
        },
      },
      {
        ...procurementAction,
        id: "promo-1",
        kind: "promotion",
        sku_id: water.sku_id,
        status: "REJECTED",
        proposed: { discount_bps: 800 },
      },
    ],
    realized_gross_profit: {
      gross_profit_minor: 2346,
      merchandise_cogs_minor: 1500,
      revenue_minor: 3846,
      units: 3,
      skus: [
        {
          sku_id: water.sku_id,
          gross_profit_minor: 2346,
          revenue_minor: 3846,
          merchandise_cogs_minor: 1500,
          units: 3,
        },
      ],
    },
    attempts: [
      {
        number: 1,
        steps: steps.map((step, index) => ({
          ...step,
          sequence: index + 1,
          status: "completed",
          duration_ms: 15 + index,
          created_at: stamp,
        })),
      },
    ],
  };

  serve((url) => {
    if (url.pathname === "/api/state") return Response.json(state(water));
    if (url.pathname === "/api/evaluation-runs")
      return Response.json({ runs: [liveRun] });
    return Response.json(detail);
  });
  render(<App />);

  const history = screen.getByRole("region", { name: "Evaluation history" });
  await user.click(
    await within(history).findByRole("button", {
      name: /^Purchase,.*Completed/,
    }),
  );
  expect(await within(history).findByText("Groq")).toBeVisible();
  expect(
    within(history).getByText("Commercial evaluation required"),
  ).toBeVisible();
  expect(within(history).getByText("₹23.45")).toBeVisible();
  expect(within(history).getByText("₹30.00 → ₹31.00")).toBeVisible();
  expect(within(history).getByText("More demand")).toBeVisible();
  const row = within(history).getByRole("row", { name: /Water/ });
  expect(within(row).getByText("₹23.46")).toBeVisible();
  expect(within(history).getByText("Awaiting approval")).toBeVisible();
  expect(within(history).getByText("Rejected")).toBeVisible();
  expect(within(history).getByText("Completed · 18 ms")).toBeVisible();

  await user.click(
    within(history).getByText("Machine state and input metrics"),
  );
  expect(within(history).getByText(/"machine_profit": 5070/)).toBeVisible();
  expect(within(history).getByText(/"expiry_risk": "near"/)).toBeVisible();
  expect(within(history).queryByText(/2026-12-31/)).not.toBeInTheDocument();
  await user.click(within(history).getByText("Gate decision and reasons"));
  expect(within(history).getByText(/shelf demand changed/)).toBeVisible();
  await user.click(within(history).getByText("Final agent response"));
  expect(within(history).getByText(/Adjust price/)).toBeVisible();
  await user.click(within(history).getByText("Tool result"));
  expect(within(history).getByText(/"slot_count": 5/)).toBeVisible();
  expect(within(history).getByText("Validation result")).toBeVisible();
  expect(within(history).getByText("Corrected response")).toBeVisible();
});

test("approves a procurement action with the same retry key and mock-delivers the order", async () => {
  const user = userEvent.setup();
  const approvalKeys: (string | null)[] = [];
  let approved = false;
  let delivered = false;
  serve((url, init) => {
    switch (url.pathname) {
      case "/api/state": {
        const qty = delivered ? 9 : 8;
        return Response.json(state({ ...water, qty, sellable_qty: qty }));
      }
      case "/api/evaluation-runs":
        return Response.json({ runs: [] });
      case "/api/evaluation-actions/pending":
        return Response.json({ actions: approved ? [] : [procurementAction] });
      case "/api/purchase-orders":
        return Response.json({
          orders: approved && !delivered ? [acceptedOrder] : [],
        });
      case "/api/evaluation-actions/proposal-1/approve":
        expect(init?.method).toBe("POST");
        approvalKeys.push(new Headers(init?.headers).get("Idempotency-Key"));
        if (approvalKeys.length === 1)
          throw new TypeError("connection dropped");
        approved = true;
        return Response.json({
          ...procurementAction,
          status: "APPROVED",
          order_id: acceptedOrder.id,
        });
      case "/api/purchase-orders/order-1/mock-delivery":
        expect(init?.method).toBe("POST");
        expect(new Headers(init?.headers).get("Idempotency-Key")).toBeTruthy();
        delivered = true;
        return Response.json({ ...acceptedOrder, status: "delivered" });
      default:
        throw new Error(`Unexpected path ${url.pathname}`);
    }
  }, true);
  render(<App />);

  const approvals = screen.getByRole("region", { name: "Pending approvals" });
  const deliveries = screen.getByRole("region", { name: "Pending deliveries" });
  expect(await within(approvals).findByText("1 × Water")).toBeVisible();
  expect(within(approvals).getByText("₹13.00")).toBeVisible();
  await user.click(within(approvals).getByRole("button", { name: "Approve" }));
  expect(await within(approvals).findByRole("alert")).toHaveTextContent(
    "could not be reached",
  );
  await user.click(within(approvals).getByRole("button", { name: "Approve" }));
  expect(await within(approvals).findByText("Action approved.")).toBeVisible();
  expect(approvalKeys).toEqual([expect.any(String), approvalKeys[0]]);

  await user.click(
    await within(deliveries).findByRole("button", { name: "Mock deliver" }),
  );
  expect(await within(deliveries).findByText("Order delivered.")).toBeVisible();
  expect(await screen.findByText("9 in stock")).toBeVisible();
});

test.each(["reject", "approve"] as const)(
  "shows a rejected %s decision and creates no pending delivery",
  async (decision) => {
    const user = userEvent.setup();
    let rejected = false;
    serve((url, init) => {
      switch (url.pathname) {
        case "/api/state":
          return Response.json(state(water));
        case "/api/evaluation-runs":
          return Response.json({ runs: [] });
        case "/api/evaluation-actions/pending":
          return Response.json({
            actions: rejected ? [] : [procurementAction],
          });
        case "/api/purchase-orders":
          return Response.json({ orders: [] });
        case `/api/evaluation-actions/proposal-1/${decision}`:
          expect(
            new Headers(init?.headers).get("Idempotency-Key"),
          ).toBeTruthy();
          rejected = true;
          return Response.json({
            ...procurementAction,
            status: "REJECTED",
            validation:
              decision === "approve"
                ? {
                    approval_issues: [
                      {
                        code: "capacity",
                        message: "The slot has no free capacity.",
                      },
                    ],
                  }
                : undefined,
          });
        default:
          throw new Error(`Unexpected path ${url.pathname}`);
      }
    }, true);
    render(<App />);
    const approvals = screen.getByRole("region", { name: "Pending approvals" });
    await user.click(
      await within(approvals).findByRole("button", {
        name: decision === "approve" ? "Approve" : "Reject",
      }),
    );
    if (decision === "approve") {
      expect(await within(approvals).findByRole("alert")).toHaveTextContent(
        "The slot has no free capacity.",
      );
    } else {
      expect(
        await within(approvals).findByText("Action rejected."),
      ).toBeVisible();
    }
    expect(screen.getByText("No orders awaiting delivery.")).toBeVisible();
  },
);
