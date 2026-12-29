import { render, screen, within } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";

import { App } from "./App";
import { serve, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

test("shows discounted price, crossed-out printed MRP and reserved quantity on the slot", async () => {
  const slot = {
    ...water,
    sellable_qty: 7,
    reserved_qty: 1,
    selling_price_minor: 3500,
    effective_price_minor: 3000,
    discount_bps: 1429,
    mrp_minor: 4000,
  };
  serve((url) =>
    Response.json(url.pathname === "/api/state" ? state(slot) : { runs: [] }),
  );
  render(<App />);

  const machine = screen.getByRole("region", { name: "Machine slots" });
  expect(await within(machine).findByText("₹30.00")).toBeVisible();
  expect(within(machine).getByLabelText("Printed MRP ₹40.00")).toHaveProperty(
    "tagName",
    "DEL",
  );
  expect(within(machine).getByText("7 in stock")).toBeVisible();
  expect(within(machine).getByText("1 reserved")).toBeVisible();
  expect(screen.queryByText("Inventory details")).not.toBeInTheDocument();
});

test("shows one price when printed MRP equals the checkout price", async () => {
  const slot = { ...water, mrp_minor: 3000 };
  serve((url) =>
    Response.json(url.pathname === "/api/state" ? state(slot) : { runs: [] }),
  );
  render(<App />);

  const machine = screen.getByRole("region", { name: "Machine slots" });
  expect(await within(machine).findByText("₹30.00")).toBeVisible();
  expect(within(machine).getByText("0 reserved")).toBeVisible();
  expect(within(machine).queryByLabelText(/Printed MRP/)).toBeNull();
});
