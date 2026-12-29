import type { InstrumentationSpan } from "../../api/types";
import { words } from "../../components/format";
import { count, duration } from "./format";

interface TimedSpan {
  span: InstrumentationSpan;
  start: number;
  end: number;
}

interface NestedSpan extends TimedSpan {
  depth: number;
}

const stepLabels: Record<string, string> = {
  llm_call: "LLM call",
  llm_request: "LLM request",
  llm_token_budget_admission: "LLM token budget wait",
  llm_rate_limit_admission: "LLM rate limit wait",
};

function spanLabel({ step_name, agent_name }: InstrumentationSpan) {
  if (step_name === "agent_execution" && agent_name) {
    return `${words(agent_name)} agent`;
  }
  return stepLabels[step_name] ?? words(step_name);
}

function instant(value: string) {
  // RFC 3339 timestamps can have more precision than Date's millisecond clock.
  const submillisecond = /\.\d{3}(\d+)/.exec(value)?.[1];
  return Date.parse(value) + Number(`0.${submillisecond ?? "0"}`);
}

function attemptRows(spans: InstrumentationSpan[]): NestedSpan[] {
  const sorted = spans
    .map((span) => ({
      span,
      start: instant(span.start_time),
      end: instant(span.end_time),
    }))
    .sort((left, right) => left.start - right.start || right.end - left.end);
  const ids = new Set(sorted.map(({ span }) => span.span_id));
  const byParent = new Map<string, TimedSpan[]>();

  for (const item of sorted) {
    const parent = item.span.parent_span_id ?? "";
    const key = ids.has(parent) ? parent : "";
    const siblings = byParent.get(key) ?? [];
    siblings.push(item);
    byParent.set(key, siblings);
  }

  const rows: NestedSpan[] = [];
  function visit(parent: string, depth: number) {
    for (const item of byParent.get(parent) ?? []) {
      rows.push({ ...item, depth });
      visit(item.span.span_id, depth + 1);
    }
  }
  visit("", 0);
  return rows;
}

function spanNotes({ metadata }: InstrumentationSpan) {
  const notes = [
    metadata.operation && words(metadata.operation),
    metadata.gate_decision && words(metadata.gate_decision),
    metadata.error_code && words(metadata.error_code),
  ].filter(Boolean);
  if (metadata.input_tokens != null || metadata.output_tokens != null) {
    notes.push(
      `${count.format(metadata.input_tokens ?? 0)} input tokens · ${count.format(metadata.output_tokens ?? 0)} output tokens`,
    );
  }
  if (metadata.cache_hits != null || metadata.cache_misses != null) {
    notes.push(
      `${count.format(metadata.cache_hits ?? 0)} hits · ${count.format(metadata.cache_misses ?? 0)} misses`,
    );
  }
  for (const [reason, failures] of Object.entries(
    metadata.validation_failures ?? {},
  )) {
    notes.push(`${words(reason)} (${count.format(failures)})`);
  }
  return notes.join(" · ");
}

function AttemptWaterfall({
  attempt,
  spans,
}: {
  attempt: number;
  spans: InstrumentationSpan[];
}) {
  const queue = spans.find(({ step_name }) => step_name === "queue_wait");
  const execution = spans.filter(({ step_name }) => step_name !== "queue_wait");
  const rows = attemptRows(execution);
  const origin = Math.min(...rows.map(({ start }) => start));
  const elapsed = Math.max(...rows.map(({ end }) => end)) - origin;

  return (
    <section className="instrumentation-attempt">
      <header>
        <h3>Attempt {attempt}</h3>
        {queue && <p>Queue wait · {duration(queue.duration_ms)}</p>}
      </header>
      {rows.length > 0 && (
        <div className="waterfall-scroll">
          <table
            className="waterfall"
            aria-label={`Attempt ${attempt} waterfall`}
          >
            <thead>
              <tr>
                <th scope="col">Step</th>
                <th
                  scope="col"
                  className="waterfall-axis"
                  aria-label="Execution timeline"
                >
                  <span>0 ms</span>
                  <span>{duration(elapsed)}</span>
                </th>
                <th scope="col">Duration</th>
              </tr>
            </thead>
            <tbody>
              {rows.map(({ span, start, end, depth }) => {
                const notes = spanNotes(span);
                return (
                  <tr key={span.span_id}>
                    <th
                      scope="row"
                      style={{ paddingInlineStart: `${0.5 + depth * 0.85}rem` }}
                    >
                      {spanLabel(span)}
                      {notes && <small>{notes}</small>}
                    </th>
                    <td>
                      <div
                        className="waterfall-track"
                        role="img"
                        aria-label={`Starts at ${duration(start - origin)}, ends at ${duration(end - origin)}`}
                      >
                        <span
                          className={`waterfall-bar ${span.step_name} ${span.status}`}
                          style={{
                            insetInlineStart: `${(100 * (start - origin)) / (elapsed || 1)}%`,
                            width: `${(100 * (end - start)) / (elapsed || 1)}%`,
                          }}
                        />
                      </div>
                    </td>
                    <td>
                      {duration(span.duration_ms)}
                      <small>{words(span.status)}</small>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

export function Waterfall({ spans }: { spans: InstrumentationSpan[] }) {
  const attempts = new Map<number, InstrumentationSpan[]>();
  for (const span of spans) {
    const attempt = attempts.get(span.attempt) ?? [];
    attempt.push(span);
    attempts.set(span.attempt, attempt);
  }
  return [...attempts]
    .sort(([left], [right]) => left - right)
    .map(([attempt, spans]) => (
      <AttemptWaterfall key={attempt} attempt={attempt} spans={spans} />
    ));
}
