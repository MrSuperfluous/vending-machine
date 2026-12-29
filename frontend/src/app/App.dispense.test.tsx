import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";

import type { Purchase } from "../api/types";
import { App } from "./App";
import { reservedWater, run, serve, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

test("allows each reserved unit to dispense and keeps the attempt reference on an uncertain retry", async () => {
  const user = userEvent.setup();
  let first = reservedWater;
  const second: Purchase = { ...reservedWater, id: "purchase-2" };
  let requests: Array<{ key: string | null; body: unknown }> = [];
  serve(
    (url, init) => {
      switch (url.pathname) {
        case "/api/state":
          return Response.json(
            state({
              ...water,
              qty: 2,
              sellable_qty: 0,
              reserved_qty: 2,
              available: false,
            }),
          );
        case "/api/purchases/pending":
          return Response.json({
            purchases:
              first.dispense_status === "COMPLETED"
                ? [second]
                : [first, second],
          });
        case "/api/purchases/purchase-1":
          return Response.json(first);
        case "/api/evaluation-runs/run-1":
          return Response.json({ run, attempts: [] });
        case "/api/purchases/purchase-1/dispense": {
          requests = [
            ...requests,
            {
              key: new Headers(init?.headers).get("Idempotency-Key"),
              body: init?.body
                ? (JSON.parse(String(init.body)) as unknown)
                : undefined,
            },
          ];
          if (requests.length === 1) {
            first = {
              ...first,
              dispense_status: "FAILED",
              last_attempt_id: "attempt-1",
            };
            return Response.json({ purchase: first });
          }
          if (requests.length === 2) throw new TypeError("connection dropped");
          first = {
            ...first,
            dispense_status: "COMPLETED",
            charged_minor: 3000,
            run_id: "run-1",
          };
          return Response.json({ purchase: first });
        }
        default:
          return Response.json({ runs: [] });
      }
    },
    false,
    "purchases",
  );
  render(<App />);

  const items = screen.getByRole("region", { name: "Purchased items" });
  const buttons = await within(items).findAllByRole("button", {
    name: "Dispense Water",
  });
  expect(buttons).toHaveLength(2);
  expect(screen.getByRole("button", { name: "Buy Water" })).toBeDisabled();
  await user.click(buttons[0]!);
  expect(
    await within(items).findByText("Dispense failed. Item remains reserved."),
  ).toBeVisible();
  const retry = await within(items).findByRole("button", {
    name: "Retry dispense Water",
  });
  await user.click(retry);
  expect(await within(items).findByRole("alert")).toHaveTextContent(
    "could not be reached",
  );
  await user.click(retry);
  expect(
    await within(items).findByText("Water dispensed. Paid ₹30.00."),
  ).toBeVisible();
  expect(
    within(items).getByRole("button", { name: "Dispense Water" }),
  ).toBeEnabled();
  expect(requests[0]?.key).not.toBe(requests[1]?.key);
  expect(requests[2]).toEqual(requests[1]);
  expect(requests[1]?.body).toEqual({ retry_attempt_id: "attempt-1" });
});
