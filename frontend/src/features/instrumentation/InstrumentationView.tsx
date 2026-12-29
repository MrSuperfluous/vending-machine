import { useCallback, useState } from "react";

import { api } from "../../api/client";
import type {
  InstrumentationMetrics,
  InstrumentationRun,
} from "../../api/types";
import { timestamp, words } from "../../components/format";
import { Waterfall } from "./Waterfall";
import { count, duration, rate } from "./format";
import { useInstrumentationData } from "./useInstrumentationData";
import "./instrumentation.css";

function Metrics({ metrics }: { metrics: InstrumentationMetrics }) {
  const failures = Object.entries(metrics.validation_failures).sort(
    ([left, a], [right, b]) => b - a || left.localeCompare(right),
  );

  return (
    <>
      <dl className="instrumentation-metrics">
        <div>
          <dt>Average execution</dt>
          <dd>{duration(metrics.average_execution_ms)}</dd>
          <dd>{count.format(metrics.execution_samples)} runs timed</dd>
        </div>
        <div>
          <dt>P95 execution</dt>
          <dd>{duration(metrics.p95_execution_ms)}</dd>
        </div>
        <div>
          <dt>LLM calls</dt>
          <dd>{count.format(metrics.llm_calls)}</dd>
          <dd>
            {count.format(metrics.input_tokens)} input tokens ·{" "}
            {count.format(metrics.output_tokens)} output tokens
          </dd>
        </div>
        <div>
          <dt>Cache hit rate</dt>
          <dd>{rate(metrics.cache_hit_rate)}</dd>
          <dd>
            {count.format(metrics.cache_hits)} hits ·{" "}
            {count.format(metrics.cache_misses)} misses
          </dd>
        </div>
        <div>
          <dt>Evaluation skip rate</dt>
          <dd>{rate(metrics.evaluation_skip_rate)}</dd>
          <dd>
            {count.format(metrics.evaluations_triggered)} triggered ·{" "}
            {count.format(metrics.evaluations_skipped)} skipped
          </dd>
        </div>
      </dl>
      <section className="instrumentation-failures">
        <h3>Validation failures</h3>
        {failures.length > 0 ? (
          <ul>
            {failures.map(([reason, occurrences]) => (
              <li key={reason}>
                {words(reason)} <strong>{count.format(occurrences)}</strong>
              </li>
            ))}
          </ul>
        ) : (
          <p>None recorded.</p>
        )}
      </section>
    </>
  );
}

function RunTrace({ run }: { run: InstrumentationRun }) {
  const load = useCallback(
    (signal: AbortSignal) => api.getInstrumentationRun(run.run_id, signal),
    [run.run_id],
  );
  const { data, error } = useInstrumentationData(load);

  return (
    <div className="run-detail instrumentation-run-detail">
      <dl className="instrumentation-run-times">
        <div>
          <dt>Queue wait</dt>
          <dd>{duration(run.queue_duration_ms)}</dd>
        </div>
        <div>
          <dt>Execution</dt>
          <dd>{duration(run.execution_duration_ms)}</dd>
        </div>
        <div>
          <dt>Finished or last updated</dt>
          <dd>
            <time dateTime={run.updated_at}>{timestamp(run.updated_at)}</time>
          </dd>
        </div>
        <div>
          <dt>Run ID</dt>
          <dd>{run.run_id}</dd>
        </div>
      </dl>
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      {!data && !error && (
        <p className="notice" role="status">
          Loading waterfall…
        </p>
      )}
      {data && data.spans.length > 0 && <Waterfall spans={data.spans} />}
      {data && data.spans.length === 0 && (
        <p className="notice">
          {run.status === "queued" || run.status === "running"
            ? "Waiting for recorded instrumentation."
            : "No instrumentation recorded for this run."}
        </p>
      )}
    </div>
  );
}

function InstrumentedRun({
  run,
  expanded,
  onToggle,
}: {
  run: InstrumentationRun;
  expanded: boolean;
  onToggle: () => void;
}) {
  const status =
    run.status === "completed" && run.gate_decision === "skipped"
      ? "skipped"
      : run.status;
  const created = timestamp(run.created_at);
  const trigger = words(run.trigger_type);
  const total = duration(run.total_duration_ms);
  return (
    <li className="run">
      <button
        className="run-toggle instrumentation-run-toggle"
        type="button"
        aria-expanded={expanded}
        aria-label={`${trigger}, ${created}, ${words(status)}, total latency ${total}`}
        onClick={onToggle}
      >
        <span className="run-label">
          <strong>{trigger}</strong>
          <time dateTime={run.created_at}>{created}</time>
        </span>
        <span className="instrumentation-total-latency">
          <strong>{total}</strong>
          <small>Total latency</small>
        </span>
        <span className={`run-status ${status}`}>{words(status)}</span>
        <span className="expander" aria-hidden="true">
          {expanded ? "−" : "+"}
        </span>
      </button>
      {expanded && <RunTrace run={run} />}
    </li>
  );
}

export function InstrumentationView() {
  const { data, error, refresh } = useInstrumentationData(
    api.getInstrumentationSummary,
  );
  const [expandedRun, setExpandedRun] = useState<string>();

  return (
    <div className="instrumentation-view">
      <section className="panel" aria-labelledby="instrumentation-summary">
        <div className="panel-heading">
          <h2 id="instrumentation-summary">Instrumentation summary</h2>
          <button className="secondary small" type="button" onClick={refresh}>
            Refresh instrumentation
          </button>
        </div>
        {error && (
          <p className="notice error" role="alert">
            {error}
          </p>
        )}
        {!data && !error && (
          <p className="notice" role="status">
            Loading instrumentation…
          </p>
        )}
        {data && <Metrics metrics={data.metrics} />}
      </section>
      <section className="panel" aria-labelledby="instrumentation-runs">
        <h2 id="instrumentation-runs">Recent evaluation runs</h2>
        {data?.runs.length === 0 && <p className="notice">No runs yet.</p>}
        {data && data.runs.length > 0 && (
          <ul className="runs">
            {data.runs.map((run) => (
              <InstrumentedRun
                key={run.run_id}
                run={run}
                expanded={expandedRun === run.run_id}
                onToggle={() =>
                  setExpandedRun((previous) =>
                    previous === run.run_id ? undefined : run.run_id,
                  )
                }
              />
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
