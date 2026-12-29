import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";

import type { Purchase, RunDetail } from "../api/types";
import { App } from "./App";
import { reservedWater, run, serve, stamp, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

test("displays blocked slots and backend profit", async () => {
  serve((url) =>
    Response.json(
      url.pathname === "/api/state"
        ? state({
            ...water,
            reserved_qty: 1,
            sellable_qty: 7,
            available: false,
            availability_reason: "slot_blocked",
          })
        : { runs: [] },
    ),
  );
  render(<App />);

  const button = await screen.findByRole("button", { name: "Buy Water" });
  expect(button).toBeDisabled();
  expect(button).toHaveTextContent("Blocked");
  expect(screen.getByText("1 reserved")).toBeVisible();
  expect(screen.getByText("₹15.00")).toBeVisible();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

test("reserves with a password and records a sale only after dispensing", async () => {
  const user = userEvent.setup();
  const attemptedKeys: string[] = [];
  let stock = 8;
  let purchase: Purchase | undefined;
  let finishPurchase!: () => void;
  const pending = new Promise<void>((resolve) => {
    finishPurchase = resolve;
  });

  serve(
    async (url, init) => {
      if (url.pathname === "/api/state") {
        const held = purchase?.dispense_status === "PENDING" ? 1 : 0;
        return Response.json(
          state({
            ...water,
            qty: stock,
            reserved_qty: held,
            sellable_qty: stock - held,
          }),
        );
      }
      if (url.pathname === "/api/evaluation-runs")
        return Response.json({ runs: stock === 8 ? [] : [run] });
      if (url.pathname === "/api/evaluation-runs/run-1")
        return Response.json({ run, attempts: [] });
      if (url.pathname === "/api/purchases/pending")
        return Response.json({
          purchases: purchase?.dispense_status === "PENDING" ? [purchase] : [],
        });
      if (url.pathname === "/api/purchases/purchase-1")
        return Response.json(purchase);
      if (url.pathname === "/api/purchases/purchase-1/dispense") {
        expect(init?.body).toBeUndefined();
        expect(purchase?.dispense_status).toBe("PENDING");
        stock = 7;
        purchase = {
          ...reservedWater,
          dispense_status: "COMPLETED",
          charged_minor: 3000,
          run_id: run.id,
        };
        return Response.json({ purchase });
      }

      expect(url.pathname).toBe("/api/purchases");
      const key = new Headers(init?.headers).get("Idempotency-Key");
      expect(key).toBeTruthy();
      attemptedKeys.push(key ?? "");
      const request = JSON.parse(String(init?.body)) as { password: string };
      expect(request).toMatchObject({
        slot_id: water.id,
        expected_price_minor: 3000,
      });
      if (request.password !== "2468") {
        return Response.json(
          {
            error: {
              code: "invalid_password",
              message: "Invalid purchase password.",
            },
          },
          { status: 401 },
        );
      }
      await pending;
      purchase = reservedWater;
      return Response.json(purchase, { status: 201 });
    },
    false,
    "purchases",
  );

  render(<App />);
  await user.click(await screen.findByRole("button", { name: "Buy Water" }));
  const dialog = screen.getByRole("dialog", { name: "Buy Water" });
  const password = within(dialog).getByLabelText("Purchase password");
  const confirm = within(dialog).getByRole("button", {
    name: "Confirm purchase",
  });
  expect(password).toHaveAttribute("type", "password");
  expect(confirm).toBeDisabled();

  await user.type(password, "1111");
  await user.click(confirm);
  expect(await within(dialog).findByRole("alert")).toHaveTextContent(
    "Invalid purchase password.",
  );
  await user.clear(password);
  await user.type(password, "2468");
  await user.click(confirm);
  expect(within(dialog).getByRole("status")).toHaveTextContent(
    "Confirming purchase",
  );
  expect(confirm).toBeDisabled();
  expect(screen.getByText("8 in stock")).toBeVisible();
  expect(attemptedKeys).toHaveLength(2);
  expect(attemptedKeys[1]).toBe(attemptedKeys[0]);

  finishPurchase();
  expect(await screen.findByText("1 reserved")).toBeVisible();
  expect(
    screen.queryByText("Water dispensed. Paid ₹30.00."),
  ).not.toBeInTheDocument();
  const dispense = screen.getByRole("button", { name: "Dispense Water" });
  await user.click(dispense);
  expect(await screen.findByText("7 in stock")).toBeVisible();
  expect(screen.getByText("Water dispensed. Paid ₹30.00.")).toBeVisible();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(
    await screen.findByText("Waiting for an evaluation attempt."),
  ).toBeVisible();
});

test("refreshes the selected run as a worker records new steps", async () => {
  const user = userEvent.setup();
  let detail: RunDetail = { run, attempts: [] };
  serve((url) => {
    if (url.pathname === "/api/state") return Response.json(state(water));
    if (url.pathname === "/api/evaluation-runs")
      return Response.json({ runs: [run] });
    return Response.json(detail);
  });
  render(<App />);

  const row = await screen.findByRole("button", { name: /Purchase,.*Queued/ });
  await user.click(row);
  expect(
    await screen.findByText("Waiting for an evaluation attempt."),
  ).toBeVisible();
  expect(row).toHaveAttribute("aria-expanded", "true");

  detail = {
    run: { ...run, status: "completed", attempt_count: 1 },
    attempts: [
      {
        number: 1,
        steps: [
          {
            sequence: 1,
            step_type: "provider",
            evaluation_type: "pricing",
            status: "completed",
            duration_ms: 0,
            output: { action: "none" },
            created_at: stamp,
          },
        ],
      },
    ],
  };
  expect(
    await screen.findByText("Provider · Pricing", {}, { timeout: 4000 }),
  ).toBeVisible();
  expect(screen.getByText("Attempt 1")).toBeVisible();
  expect(row).toHaveTextContent("Completed");
  await user.click(screen.getByText("Output"));
  expect(screen.getByText(/"action": "none"/)).toBeVisible();
});

test("ignores a late machine response superseded by an explicit refresh", async () => {
  const user = userEvent.setup();
  let finishOld!: (response: Response) => void;
  const old = new Promise<Response>((resolve) => {
    finishOld = resolve;
  });
  let stateRequests = 0;
  serve((url) => {
    if (url.pathname !== "/api/state") return Response.json({ runs: [] });
    stateRequests += 1;
    return stateRequests === 1
      ? old
      : Response.json(state({ ...water, qty: 7, sellable_qty: 7 }));
  });

  render(<App />);
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  expect(await screen.findByText("7 in stock")).toBeVisible();
  await act(async () => finishOld(Response.json(state(water))));
  expect(screen.queryByText("8 in stock")).not.toBeInTheDocument();
  expect(screen.getByText("7 in stock")).toBeVisible();
});

test("retries an uncertain response even after the slot sells out", async () => {
  const user = userEvent.setup();
  const keys: (string | null)[] = [];
  let slot = { ...water, qty: 1, sellable_qty: 1 };
  serve((url, init) => {
    if (url.pathname === "/api/state") return Response.json(state(slot));
    if (url.pathname === "/api/evaluation-runs")
      return Response.json({ runs: [] });
    if (url.pathname === "/api/evaluation-runs/run-1")
      return Response.json({ run, attempts: [] });
    if (url.pathname === "/api/purchases/purchase-1")
      return Response.json(reservedWater);

    keys.push(new Headers(init?.headers).get("Idempotency-Key"));
    if (keys.length === 1) {
      slot = {
        ...water,
        qty: 1,
        reserved_qty: 1,
        sellable_qty: 0,
        available: false,
        availability_reason: "slot_empty",
      };
      throw new TypeError("connection dropped");
    }
    return Response.json(reservedWater, { status: 201 });
  });

  render(<App />);
  await user.click(await screen.findByRole("button", { name: "Buy Water" }));
  await user.type(screen.getByLabelText("Purchase password"), "2468");
  await user.click(screen.getByRole("button", { name: "Confirm purchase" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "could not be reached",
  );
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(await screen.findByText("Sold out")).toBeVisible();

  await user.click(
    screen.getByRole("button", { name: "Retry purchase of Water" }),
  );
  await user.type(screen.getByLabelText("Purchase password"), "2468");
  await user.click(screen.getByRole("button", { name: "Confirm purchase" }));
  expect(await screen.findByText("Ready to dispense")).toBeVisible();
  expect(keys).toEqual([expect.any(String), keys[0]]);
  expect(screen.getByRole("button", { name: "Buy Water" })).toBeDisabled();
});

test("reviews an authoritative price change before sending a new intent", async () => {
  const user = userEvent.setup();
  const attempted: { key: string | null; price: number }[] = [];
  let slot = water;
  serve((url, init) => {
    if (url.pathname === "/api/state") return Response.json(state(slot));
    if (url.pathname === "/api/evaluation-runs")
      return Response.json({ runs: [] });
    if (url.pathname === "/api/evaluation-runs/run-1")
      return Response.json({ run, attempts: [] });
    if (url.pathname === "/api/purchases/purchase-1")
      return Response.json({ ...reservedWater, price_minor: 2500 });

    const request = JSON.parse(String(init?.body)) as {
      expected_price_minor: number;
    };
    attempted.push({
      key: new Headers(init?.headers).get("Idempotency-Key"),
      price: request.expected_price_minor,
    });
    if (attempted.length === 1) {
      slot = { ...water, effective_price_minor: 2500 };
      return Response.json(
        { error: { code: "price_changed", message: "The price changed." } },
        { status: 409 },
      );
    }
    return Response.json(
      { ...reservedWater, price_minor: 2500 },
      { status: 201 },
    );
  });

  render(<App />);
  await user.click(await screen.findByRole("button", { name: "Buy Water" }));
  await user.type(screen.getByLabelText("Purchase password"), "2468");
  await user.click(screen.getByRole("button", { name: "Confirm purchase" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "The price changed.",
  );
  await user.click(
    screen.getByRole("button", { name: "Review current price" }),
  );
  const dialog = screen.getByRole("dialog", { name: "Buy Water" });
  expect(await within(dialog).findByText("One unit · ₹25.00")).toBeVisible();
  expect(within(dialog).getByLabelText("Purchase password")).toHaveValue("");

  await user.type(within(dialog).getByLabelText("Purchase password"), "2468");
  await user.click(
    within(dialog).getByRole("button", { name: "Confirm purchase" }),
  );
  const items = screen.getByRole("region", { name: "Purchased items" });
  expect(await within(items).findByText("Ready to dispense")).toBeVisible();
  expect(within(items).getByText("₹25.00")).toBeVisible();
  expect(attempted.map(({ price }) => price)).toEqual([3000, 2500]);
  expect(attempted[0]?.key).not.toBe(attempted[1]?.key);
});
