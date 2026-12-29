CREATE TABLE evaluation_spans (
    run_id TEXT NOT NULL REFERENCES evaluation_runs(id) ON DELETE CASCADE,
    span_id TEXT NOT NULL,
    parent_span_id TEXT,
    attempt_number INTEGER NOT NULL CHECK (attempt_number > 0),
    agent_name TEXT,
    step_name TEXT NOT NULL,
    start_time TEXT NOT NULL,
    end_time TEXT NOT NULL,
    duration_ms INTEGER NOT NULL CHECK (duration_ms >= 0),
    status TEXT NOT NULL,
    metadata_json TEXT NOT NULL CHECK (json_valid(metadata_json)),
    PRIMARY KEY (run_id, span_id)
);

CREATE INDEX evaluation_spans_waterfall ON evaluation_spans(run_id, attempt_number, start_time, span_id);
