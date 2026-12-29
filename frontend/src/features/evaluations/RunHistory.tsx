import type { EvaluationRun, RunDetail } from "../../api/types";
import { dateTime, words } from "../../components/format";
import { RunDetails } from "./RunDetails";

interface RunHistoryProps {
  runs?: EvaluationRun[];
  selectedRun?: string;
  detail?: RunDetail;
  skuNames: ReadonlyMap<string, string>;
  error?: string;
  detailError?: string;
  olderError?: string;
  hasOlder: boolean;
  loadingOlder: boolean;
  onSelect: (id?: string) => void;
  onLoadOlder: () => void;
}

export function RunHistory({
  runs,
  selectedRun,
  detail,
  skuNames,
  error,
  detailError,
  olderError,
  hasOlder,
  loadingOlder,
  onSelect,
  onLoadOlder,
}: RunHistoryProps) {
  const displayed =
    selectedRun && detail && !runs?.some((run) => run.id === selectedRun)
      ? [detail.run, ...(runs ?? [])]
      : runs;

  return (
    <section className="panel history-panel" aria-labelledby="history-heading">
      <div className="panel-heading">
        <h2 id="history-heading" tabIndex={-1}>
          Evaluation history
        </h2>
      </div>
      {error && (
        <p className="notice error" role="alert">
          {error}
        </p>
      )}
      {!displayed && !error && (
        <p className="notice" role="status">
          Loading evaluations…
        </p>
      )}
      {displayed?.length === 0 && (
        <p className="notice">No evaluation runs yet.</p>
      )}
      {displayed && (
        <ul className="runs">
          {displayed.map((run) => {
            const expanded = run.id === selectedRun;
            const current =
              expanded &&
              detail &&
              Date.parse(detail.run.updated_at) >= Date.parse(run.updated_at)
                ? detail.run
                : run;
            return (
              <li key={run.id} className="run">
                <button
                  type="button"
                  className="run-toggle"
                  aria-expanded={expanded}
                  aria-label={`${words(run.trigger_type)}, ${dateTime(run.created_at)}, ${words(current.status)}`}
                  aria-controls={expanded ? `detail-${run.id}` : undefined}
                  onClick={() => onSelect(expanded ? undefined : run.id)}
                >
                  <span className="run-label">
                    <strong>{words(run.trigger_type)}</strong>
                    <time dateTime={run.created_at}>
                      {dateTime(run.created_at)}
                    </time>
                  </span>
                  <span className={`run-status ${current.status}`}>
                    {words(current.status)}
                  </span>
                  <span aria-hidden="true" className="expander">
                    {expanded ? "−" : "+"}
                  </span>
                </button>
                {expanded && (
                  <div id={`detail-${run.id}`}>
                    <RunDetails
                      detail={detail}
                      error={detailError}
                      skuNames={skuNames}
                    />
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {selectedRun && !displayed?.some((run) => run.id === selectedRun) && (
        <RunDetails detail={detail} error={detailError} skuNames={skuNames} />
      )}
      {olderError && (
        <p className="notice error" role="alert">
          {olderError}
        </p>
      )}
      {hasOlder && (
        <button
          className="secondary older-button"
          type="button"
          onClick={onLoadOlder}
          disabled={loadingOlder}
        >
          {loadingOlder ? "Loading older runs…" : "Load older runs"}
        </button>
      )}
    </section>
  );
}
