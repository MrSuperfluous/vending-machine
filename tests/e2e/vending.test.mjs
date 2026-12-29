import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const frontend = fileURLToPath(new URL("../../frontend/", import.meta.url));
const backend = fileURLToPath(new URL("../../backend/", import.meta.url));
const require = createRequire(path.join(frontend, "package.json"));
const { chromium } = require("playwright");
const vite = path.join(frontend, "node_modules/vite/bin/vite.js");

async function vacantPort() {
  const server = createServer();
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      server.close((error) => (error ? reject(error) : resolve(port)));
    });
  });
}

function start(executable, args, options) {
  const child = spawn(executable, args, {
    ...options,
    stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  child.stdout.on("data", (chunk) => (output += chunk));
  child.stderr.on("data", (chunk) => (output += chunk));
  const finished = new Promise((resolve) => {
    child.on("error", (error) => {
      output += error.message;
      resolve();
    });
    child.on("close", resolve);
  });
  return {
    log: () => output,
    async stop() {
      child.kill();
      await finished;
    },
  };
}

async function ready(url, server) {
  for (let attempt = 0; attempt < 60; attempt++) {
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(1000) });
      await response.body?.cancel();
      if (response.ok) return;
    } catch {
      // A port can be unavailable before its server has started.
    }
    await delay(250);
  }
  assert.fail(`Server never became ready at ${url}\n${server.log()}`);
}

async function openDashboard(t, overrides = {}) {
  const temp = await mkdtemp(path.join(tmpdir(), "vending-e2e-"));
  let app;
  let browser;
  t.after(async () => {
    await Promise.allSettled([browser?.close(), app?.stop()]);
    await rm(temp, { recursive: true, force: true });
  });
  const port = await vacantPort();
  const origin = `http://127.0.0.1:${port}`;
  const outDir = path.join(temp, "frontend");
  const env = {
    ...process.env,
    VENDING_ADDR: `127.0.0.1:${port}`,
    VENDING_DB_PATH: path.join(temp, "vending.sqlite"),
    VENDING_DISPENSE_OUTCOME: "success",
    VENDING_PERIODIC_ENABLED: "false",
    VENDING_MIDNIGHT_ENABLED: "false",
    VENDING_FEEDBACK_ENABLED: "false",
    VENDING_DECISION_PROVIDER: "fixture",
    VENDING_COMMERCIAL_POLICY_JSON: "",
    VENDING_AGENT_WEIGHTS_JSON: "",
    VENDING_STATIC_DIR: outDir,
    ...overrides,
  };

  const binary = path.join(temp, "vending");
  execFileSync(
    "go",
    ["build", "-buildvcs=false", "-o", binary, "./cmd/vending"],
    {
      cwd: backend,
      stdio: "inherit",
    },
  );
  for (const command of ["migrate", "seed"]) {
    execFileSync(binary, [command], { cwd: backend, env, stdio: "inherit" });
  }
  execFileSync(process.execPath, [vite, "build", "--outDir", outDir], {
    cwd: frontend,
    env,
    stdio: "inherit",
  });
  app = start(binary, ["serve"], { cwd: backend, env });
  await ready(`${origin}/api/state`, app);

  browser = await chromium.launch({
    executablePath: process.env.E2E_CHROME_EXECUTABLE || undefined,
  });
  const page = await browser.newPage();
  await page.goto(origin);
  return page;
}

async function reserveWater(water, page) {
  await water.getByRole("button", { name: "Buy Water" }).click();
  const dialog = page.getByRole("dialog", { name: "Buy Water" });
  await dialog.getByLabel("Purchase password").fill("2468");
  await dialog.getByRole("button", { name: "Confirm purchase" }).click();
}

test("reservation, dispense, agent evaluation, order approval and delivery appear in the browser", async (t) => {
  const page = await openDashboard(t);
  const machine = page.getByRole("region", { name: "Machine slots" });
  const water = machine.getByRole("article").filter({
    has: page.getByRole("heading", { name: "Water", exact: true }),
  });
  await water.getByText("8 in stock", { exact: true }).waitFor();
  assert.equal(await machine.getByRole("article").count(), 5);
  assert.equal(await water.getByText(/expires/i).count(), 0);
  assert.equal(
    await page.getByText("Inventory details", { exact: true }).count(),
    0,
  );
  await water.getByLabel("Printed MRP ₹35.00").waitFor();
  const profit = page.getByRole("region", { name: "Profit" });

  async function purchaseWater(price, revenue, netProfit) {
    await reserveWater(water, page);
    const items = page.getByRole("region", { name: "Purchased items" });
    await water.getByText("7 in stock", { exact: true }).waitFor();
    await water.getByText("1 reserved", { exact: true }).waitFor();
    await profit.getByText(revenue, { exact: true }).waitFor();
    await profit.getByText(netProfit, { exact: true }).waitFor();
    await items.getByRole("button", { name: "Dispense Water" }).click();
    await page.getByText(`Water dispensed. Paid ${price}.`).waitFor();
  }

  await purchaseWater("₹30.00", "₹30.00", "₹18.00");
  await water.getByText("7 in stock", { exact: true }).waitFor();

  const history = page.getByRole("region", { name: "Evaluation history" });
  const row = history.getByRole("button", { name: /Purchase,.*Completed/ });
  await row.waitFor();
  assert.equal(await row.getAttribute("aria-expanded"), "true");
  await history
    .getByRole("heading", { name: "Attempt 1", exact: true })
    .waitFor();
  await history.getByText("Fixture", { exact: true }).waitFor();
  await history
    .getByText("Gate decision and reasons", { exact: true })
    .waitFor();
  await water.getByText("₹30.30", { exact: true }).waitFor();

  const approvals = page.getByRole("region", { name: "Pending approvals" });
  const proposal = approvals
    .getByRole("article")
    .filter({ hasText: "Procurement" });
  await proposal.getByText("1 × Water", { exact: true }).waitFor();
  await proposal.getByRole("button", { name: "Approve" }).click();
  await approvals.getByText("No approvals pending.").waitFor();

  const deliveries = page.getByRole("region", { name: "Pending deliveries" });
  const order = deliveries.getByRole("article");
  await order.getByText("1 × Water", { exact: true }).waitFor();
  await order.getByRole("button", { name: "Mock deliver" }).click();
  await deliveries.getByText("No orders awaiting delivery.").waitFor();
  await water.getByText("8 in stock", { exact: true }).waitFor();
  assert.equal(await water.getByText(/expires/i).count(), 0);

  await purchaseWater("₹30.30", "₹60.30", "₹26.30");
  await water.getByText("7 in stock", { exact: true }).waitFor();
  const firstRun = history.getByRole("button", { name: /^Purchase,/ }).nth(1);
  await firstRun.waitFor();
  await firstRun.click();
  const attributed = history.getByRole("table");
  await attributed
    .getByRole("row", { name: /Water/ })
    .getByText("₹18.30", { exact: true })
    .waitFor();

  await page.getByRole("tab", { name: "Instrumentation" }).click();
  await page.getByRole("region", { name: "Instrumentation summary" }).waitFor();
  const recent = page.getByRole("region", { name: "Recent evaluation runs" });
  await recent
    .getByRole("button", { name: /Purchase,.*Completed/ })
    .last()
    .click();
  const waterfall = recent.getByRole("table", { name: "Attempt 1 waterfall" });
  await waterfall.getByRole("row", { name: /Consumer execution/ }).waitFor();
  await waterfall.getByRole("row", { name: /Should evaluate/ }).waitFor();
  await waterfall.getByRole("row", { name: /Action execution/ }).waitFor();
  await page.getByRole("tab", { name: "Dashboard" }).click();
  await water.getByText("7 in stock", { exact: true }).waitFor();
});

test("owner approves maintenance and removes only failed reserved stock", async (t) => {
  const page = await openDashboard(t, {
    VENDING_DISPENSE_OUTCOME: "jam",
    VENDING_MAINTENANCE_OUTCOME: "removed_stuck_inventory",
    VENDING_MAINTENANCE_WINDOW_ATTEMPTS: "20",
    VENDING_MAINTENANCE_MIN_ATTEMPTS: "5",
    VENDING_MAINTENANCE_FAILURE_RATE_BPS: "3000",
    VENDING_MAINTENANCE_CONSECUTIVE_FAILURES: "3",
  });
  const water = page
    .getByRole("region", { name: "Machine slots" })
    .getByRole("article")
    .filter({
      has: page.getByRole("heading", { name: "Water", exact: true }),
    });
  const items = page.getByRole("region", { name: "Purchased items" });
  const retry = items.getByRole("button", { name: "Retry dispense Water" });
  const manager = page.getByRole("region", { name: "Maintenance" });
  const approve = manager.getByRole("button", {
    name: "Approve maintenance for Water",
  });
  const execute = manager.getByRole("button", {
    name: "Maintenance for Water",
    exact: true,
  });

  await reserveWater(water, page);
  await items
    .getByRole("button", { name: "Dispense Water", exact: true })
    .click();
  await retry.waitFor();
  await reserveWater(water, page);
  await water.getByText("2 reserved", { exact: true }).waitFor();
  await retry.click();
  await manager.getByText("100%", { exact: true }).waitFor();
  await retry.click();
  await approve.waitFor();
  assert.equal(await execute.isDisabled(), true);
  await retry.and(page.locator("button:disabled")).waitFor();
  const buy = water.getByRole("button", { name: "Buy Water" });
  await buy.and(page.locator("button:disabled")).waitFor();

  await manager
    .getByRole("button", { name: "Reject maintenance for Water" })
    .click();
  await manager.getByText("The safety block remains in place.").waitFor();
  assert.equal(await execute.isDisabled(), true);
  await approve.click();
  await execute.click();
  await manager.getByText("Repair completed. Removed 1 stuck unit.").waitFor();
  await items.getByText("Water purchase canceled. Payment released.").waitFor();
  await water.getByText("1 reserved", { exact: true }).waitFor();
  await items
    .getByRole("button", { name: "Dispense Water", exact: true })
    .and(page.locator("button:enabled"))
    .waitFor();
  await buy.and(page.locator("button:enabled")).waitFor();
});
