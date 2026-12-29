package domain

import (
	"encoding/json"
	"time"
)

const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunCompleted = "completed"
	RunFailed    = "failed"
)

type EvaluationRun struct {
	ID, TriggerKey, TriggerType, Status string
	TriggerPayload                      json.RawMessage
	AttemptCount                        int
	NextAttemptAt                       time.Time
	LeaseExpiresAt                      *time.Time
	ProviderMode                        string
	OutcomeJSON, ErrorJSON              json.RawMessage
	CreatedAt, UpdatedAt                time.Time
	QueueSince                          *time.Time // Observed before claiming. It is never written back to the run.
}

type EvaluationStep struct {
	ID, RunID                string
	AttemptNumber, Sequence  int
	StepType, EvaluationType string
	InputJSON, OutputJSON    json.RawMessage
	Status                   string
	DurationMS               int64
	ErrorJSON                json.RawMessage
	CreatedAt, UpdatedAt     time.Time
}

type EvaluationState struct {
	EvaluationType, ScopeID, InputFingerprint string
	PolicyVersion, ProviderMode, LastRunID    string
	EvaluatedAt                               time.Time
	SnapshotJSON                              json.RawMessage
}
