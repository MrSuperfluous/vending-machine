import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";

import { App } from "./App";
import { serve, state, water } from "./testFixtures";

afterEach(() => vi.unstubAllGlobals());

const started = "2026-12-08T08:00:00.000Z";
const row = {
  run_id: "run-telemetry",
  trigger_type: "purchase",
  status: "completed",
  created_at: started,
  updated_at: "2026-12-08T08:00:01.200Z",
  attempt_count: 1,
  execution_duration_ms: 1000,
  queue_duration_ms: 200,
  total_duration_ms: 1200,
  gate_decision: "triggered",
};

const metrics = {
  average_execution_ms: 683.5,
  p95_execution_ms: 1000,
  execution_samples: 2,
  llm_calls: 1,
  input_tokens: 250,
  output_tokens: 50,
  cache_hits: 3,
  cache_misses: 1,
  cache_hit_rate: 0.75,
  evaluations_triggered: 1,
  evaluations_skipped: 1,
  evaluation_skip_rate: 0.5,
  validation_failures: { minimum_margin: 2 },
};

function span(
  id: string,
  step: string,
  start: number,
  end: number,
  parent?: string,
  agent?: string,
  metadata = {},
) {
  const origin = Date.parse(started);
  return {
    run_id: row.run_id,
    span_id: id,
    parent_span_id: parent,
    agent_name: agent,
    step_name: step,
    attempt: 1,
    start_time: new Date(origin + start).toISOString(),
    end_time: new Date(origin + end).toISOString(),
    duration_ms: end - start,
    status: "completed",
    metadata,
  };
}

test("shows recent evaluation metrics and child calls on an aligned waterfall", async () => {
  const user = userEvent.setup();
  const spans = [
    span("queue", "queue_wait", 0, 200),
    span("consumer", "consumer_execution", 200, 1200),
    span("margin", "agent_execution", 300, 900, "consumer", "margin"),
    span("tool", "tool_call", 350, 450, "margin", "margin", {
      operation: "inventory",
    }),
    span("promotion", "agent_execution", 450, 1000, "consumer", "promotion"),
    span("llm", "llm_call", 600, 800, "promotion", "promotion", {
      input_tokens: 250,
      output_tokens: 50,
    }),
  ];
  serve((url) => {
    if (url.pathname === "/api/state") return Response.json(state(water));
    if (url.pathname === "/api/instrumentation/summary") {
      expect(url.searchParams.get("limit")).toBe("50");
      return Response.json({ metrics, runs: [row] });
    }
    if (url.pathname === "/api/instrumentation/runs/run-telemetry") {
      return Response.json({ run: row, spans });
    }
    return Response.json({ runs: [] });
  });
  render(<App />);
  expect(
    await screen.findByRole("button", { name: "Buy Water" }),
  ).toBeVisible();
  await user.click(screen.getByRole("tab", { name: "Instrumentation" }));
  expect(screen.queryByRole("button", { name: "Buy Water" })).toBeNull();
  const summary = await screen.findByRole("region", {
    name: "Instrumentation summary",
  });
  expect(await within(summary).findByText("683.5 ms")).toBeVisible();
  expect(within(summary).getByText("75%")).toBeVisible();
  expect(within(summary).getByText("50%")).toBeVisible();
  expect(within(summary).getByText("Minimum margin")).toBeVisible();

  const runs = screen.getByRole("region", { name: "Recent evaluation runs" });
  const run = within(runs).getByRole("button", {
    name: /Purchase,.*Completed/,
  });
  await user.click(run);
  expect(run).toHaveAttribute("aria-expanded", "true");
  const trace = await within(runs).findByRole("table", {
    name: "Attempt 1 waterfall",
  });
  const margin = within(trace).getByRole("row", { name: /Margin agent/ });
  const promotion = within(trace).getByRole("row", {
    name: /Promotion agent/,
  });
  expect(within(margin).getByRole("img")).toHaveAccessibleName(
    "Starts at 100 ms, ends at 700 ms",
  );
  expect(within(promotion).getByRole("img")).toHaveAccessibleName(
    "Starts at 250 ms, ends at 800 ms",
  );
  expect(
    within(trace).getByRole("row", { name: /Tool call/ }),
  ).toHaveTextContent("Inventory");
  expect(
    within(trace).getByRole("row", { name: /LLM call/ }),
  ).toHaveTextContent("250 input tokens · 50 output tokens");
});

test("recovers from a summary error and distinguishes skipped and failed runs", async () => {
  const user = userEvent.setup();
  const failed = { ...row, status: "failed" };
  const skipped = {
    ...row,
    run_id: "run-skipped",
    trigger_type: "periodic",
    gate_decision: "skipped",
  };
  let summaryRequests = 0;
  serve((url) => {
    if (url.pathname === "/api/state") return Response.json(state(water));
    if (url.pathname === "/api/instrumentation/summary") {
      summaryRequests += 1;
      if (summaryRequests === 1) {
        return Response.json(
          {
            error: { code: "unavailable", message: "Metrics are unavailable." },
          },
          { status: 503 },
        );
      }
      return Response.json({ metrics, runs: [failed, skipped] });
    }
    if (url.pathname === "/api/instrumentation/runs/run-telemetry") {
      return Response.json({
        run: failed,
        spans: [
          {
            ...span("consumer", "consumer_execution", 0, 1000),
            status: "failed",
            metadata: { error_code: "agents_failed" },
          },
        ],
      });
    }
    return Response.json({ runs: [] });
  });
  render(<App />);

  screen.getByRole("tab", { name: "Dashboard" }).focus();
  await user.keyboard("{ArrowRight}");
  expect(screen.getByRole("tab", { name: "Instrumentation" })).toHaveFocus();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Metrics are unavailable.",
  );
  await user.click(
    screen.getByRole("button", { name: "Refresh instrumentation" }),
  );
  expect(
    await screen.findByRole("button", { name: /Periodic,.*Skipped/ }),
  ).toBeVisible();
  await user.click(screen.getByRole("button", { name: /Purchase,.*Failed/ }));
  expect(await screen.findByText("Agents failed")).toBeVisible();
});
