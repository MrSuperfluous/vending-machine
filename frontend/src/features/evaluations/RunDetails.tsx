import type {
  EvaluationAction,
  EvaluationStep,
  RunDetail,
} from "../../api/types";
import { Evidence, evidenceObject } from "../../components/Evidence";
import { timestamp, words } from "../../components/format";
import { ActionDetails, actionTitle } from "../manager/ActionDetails";
import { RunImpact } from "./RunImpact";

const evidenceLabels: Record<string, [string, string]> = {
  input_preparation: ["Trigger inputs", "Machine state and input metrics"],
  gate: ["Gate inputs", "Gate decision and reasons"],
  commercial_gate: ["Gate inputs", "Gate decision and reasons"],
  cache: ["Cache inputs", "Cached metrics and tools"],
  supplier_quote: ["Quote basket", "Supplier quote"],
  provider: ["Input", "Output"],
  agent: ["Agent request", "Final agent response"],
  agent_execution: ["Agent request", "Final agent response"],
  handoff: ["Handoff request", "Agent handoff"],
  agent_handoff: ["Handoff request", "Agent handoff"],
  structured_output: ["Output schema", "Structured response"],
  llm_call: ["Model request evidence", "Model response evidence"],
  llm_retry_wait: ["Retry timing", "Retry result"],
  llm_rate_limit_wait: ["Rate limit and wait", "Provider budget"],
  llm_token_budget_wait: ["Token budget and wait", "Provider admission"],
  tool_call: ["Tool arguments", "Tool result"],
  reconciliation: ["Specialist proposals", "Reconciled response"],
  validation: ["Proposed action", "Validation result"],
  correction: ["Validation feedback", "Corrected response"],
  action_execution: ["Action inputs", "Execution result"],
  feedback_input: ["Feedback request", "Historical observations"],
  feedback: ["Feedback inputs", "Feedback result"],
};

function EvaluationError({ label, data }: { label: string; data: unknown }) {
  const { message } = evidenceObject(data);
  return (
    <>
      {typeof message === "string" && <p className="notice error">{message}</p>}
      <Evidence label={label} data={data} />
    </>
  );
}

function Step({ step }: { step: EvaluationStep }) {
  const [inputLabel, outputLabel] = evidenceLabels[step.step_type] ?? [
    "Input",
    "Output",
  ];
  return (
    <li className="evaluation-step">
      <header>
        <span>
          {words(step.step_type)}
          {step.evaluation_type && ` · ${words(step.evaluation_type)}`}
        </span>
        <small>
          {words(step.status)} · {step.duration_ms} ms
        </small>
      </header>
      <time className="manager-date" dateTime={step.created_at}>
        {timestamp(step.created_at)}
      </time>
      <Evidence label={inputLabel} data={step.input} />
      <Evidence label={outputLabel} data={step.output} />
      <EvaluationError label="Stage error" data={step.error} />
    </li>
  );
}

function RunActions({
  actions,
  skuNames,
}: {
  actions: EvaluationAction[];
  skuNames: ReadonlyMap<string, string>;
}) {
  return (
    <section className="attempt">
      <h4>Evaluation actions</h4>
      {actions.length === 0 ? (
        <p>No actions recorded.</p>
      ) : (
        <ul>
          {actions.map((action) => (
            <li className="run-action" key={action.id}>
              <div className="run-action-heading">
                <strong>{actionTitle(action, skuNames)}</strong>
                <span className={`run-status ${action.status.toLowerCase()}`}>
                  {words(action.status.toLowerCase())}
                </span>
              </div>
              <ActionDetails action={action} skuNames={skuNames} />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function RunEvidence({
  detail,
  skuNames,
}: {
  detail: RunDetail;
  skuNames: ReadonlyMap<string, string>;
}) {
  const { run } = detail;
  const outcome = evidenceObject(run.outcome);
  const estimate = outcome.estimated_profit_impact_minor;

  return (
    <>
      <dl className="run-meta">
        <div>
          <dt>Trigger</dt>
          <dd>{words(run.trigger_type)}</dd>
        </div>
        <div>
          <dt>Provider mode</dt>
          <dd>{words(run.provider_mode)}</dd>
        </div>
        <div>
          <dt>Created</dt>
          <dd>
            <time dateTime={run.created_at}>{timestamp(run.created_at)}</time>
          </dd>
        </div>
        <div>
          <dt>Updated</dt>
          <dd>
            <time dateTime={run.updated_at}>{timestamp(run.updated_at)}</time>
          </dd>
        </div>
      </dl>
      {typeof outcome.gate_required === "boolean" && (
        <p className="manager-date">
          {outcome.gate_required
            ? "Commercial evaluation required"
            : "Commercial evaluation skipped"}
        </p>
      )}
      {typeof outcome.feedback_count === "number" &&
        outcome.feedback_count > 0 && (
          <p className="manager-date">
            {outcome.feedback_count} feedback lessons saved
          </p>
        )}
      {outcome.commercial_action_ran === false && <p>No commercial action</p>}
      <Evidence label="Trigger evidence" data={detail.trigger_payload} />
      <Evidence label="Run outcome" data={run.outcome} />
      <EvaluationError label="Run error" data={run.error} />
      <RunImpact
        estimate={typeof estimate === "number" ? estimate : undefined}
        profit={detail.realized_gross_profit}
        skuNames={skuNames}
      />
      {detail.actions && (
        <RunActions actions={detail.actions} skuNames={skuNames} />
      )}
      {detail.attempts.length > 0 ? (
        detail.attempts.map((attempt) => (
          <section key={attempt.number} className="attempt">
            <h4>Attempt {attempt.number}</h4>
            {attempt.steps.length > 0 ? (
              <ol>
                {attempt.steps.map((step) => (
                  <Step key={step.sequence} step={step} />
                ))}
              </ol>
            ) : (
              <p>No steps recorded yet.</p>
            )}
          </section>
        ))
      ) : (
        <p>Waiting for an evaluation attempt.</p>
      )}
    </>
  );
}

export function RunDetails({
  detail,
  error,
  skuNames,
}: {
  detail?: RunDetail;
  error?: string;
  skuNames: ReadonlyMap<string, string>;
}) {
  return (
    <div className="run-detail">
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      {!detail && !error && (
        <p className="notice" role="status">
          Loading run details…
        </p>
      )}
      {detail && <RunEvidence detail={detail} skuNames={skuNames} />}
    </div>
  );
}
