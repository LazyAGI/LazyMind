package executor

import "time"

// HostEvidence is collected by the paired Connector, never from an agent's
// summary. It describes one closed worker trace, not arbitrary host history.
type HostEvidence struct {
	Source          string            `json:"source"`
	DriverSessionID string            `json:"driver_session_id"`
	WorkerRef       string            `json:"worker_ref"`
	TraceID         string            `json:"trace_id"`
	TraceHash       string            `json:"trace_hash"`
	AttemptID       string            `json:"attempt_id"`
	SessionID       string            `json:"session_id"`
	RevisionID      string            `json:"revision_id"`
	StepID          string            `json:"step_id"`
	StartedAt       time.Time         `json:"started_at"`
	FinishedAt      time.Time         `json:"finished_at"`
	Complete        bool              `json:"complete"`
	Calls           []HostToolReceipt `json:"calls"`
}

type HostToolReceipt struct {
	ID           string    `json:"id"`
	Tool         string    `json:"tool"`
	Status       string    `json:"status"`
	At           time.Time `json:"at"`
	InputHash    string    `json:"input_hash,omitempty"`
	Executable   string    `json:"executable,omitempty"`
	InputPreview string    `json:"input_preview,omitempty"`
	InputOmitted bool      `json:"input_omitted,omitempty"`
}
