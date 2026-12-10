// Package hostevidence reads host-owned execution events. It never accepts a
// model-supplied transcript or infers successful tool calls from summary prose.
package hostevidence

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type Evidence struct {
	Source          string    `json:"source"`
	DriverSessionID string    `json:"driver_session_id"`
	WorkerRef       string    `json:"worker_ref"`
	TraceID         string    `json:"trace_id"`
	TraceHash       string    `json:"trace_hash"`
	AttemptID       string    `json:"attempt_id"`
	SessionID       string    `json:"session_id"`
	RevisionID      string    `json:"revision_id"`
	StepID          string    `json:"step_id"`
	StartedAt       time.Time `json:"started_at"`
	FinishedAt      time.Time `json:"finished_at"`
	Complete        bool      `json:"complete"`
	Calls           []Receipt `json:"calls"`
}

type Receipt struct {
	ID           string    `json:"id"`
	Tool         string    `json:"tool"`
	Status       string    `json:"status"`
	At           time.Time `json:"at"`
	InputHash    string    `json:"input_hash,omitempty"`
	Executable   string    `json:"executable,omitempty"`
	InputPreview string    `json:"input_preview,omitempty"`
	InputOmitted bool      `json:"input_omitted,omitempty"`
}

type metadata struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Source    struct {
		Subagent struct {
			Spawn struct {
				Parent string `json:"parent_thread_id"`
				Path   string `json:"agent_path"`
			} `json:"thread_spawn"`
		} `json:"subagent"`
	} `json:"source"`
}

type record struct {
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$`)

// Process requirements need actual code, not a worker's description of it.
// Omit whole inputs containing credential markers, rather than making a
// redacted command appear fully auditable. Never collect stdout or reasoning.
var privateInput = regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|refresh[_-]?token|authorization|bearer\s|password|credential|execution[_-]?handle|host[_-]?credential|secret|private\.json|\.ssh/|\.aws/|sk-[a-z0-9]{12})`)

func inputPreview(data []byte, remaining *int) (string, bool) {
	if len(data) == 0 || string(data) == "null" {
		return "", true
	}
	if len(data) > 16<<10 || len(data) > *remaining || privateInput.Match(data) {
		return "", true
	}
	*remaining -= len(data)
	return string(data), false
}

// A fresh child is bound by native parent metadata AND a recorded read of the
// exact Core step contract. Agent aliases are selectors, never proof by themselves.
func ReadCodex(ctx context.Context, profile, parent, worker, session, attempt string) (*Evidence, error) {
	if parent == "" || worker == "" || session == "" || attempt == "" {
		return nil, errors.New("native worker identity is required")
	}
	path, traceID, err := codexTraces.workerPath(ctx, profile, parent, worker)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return nil, errors.New("native worker trace exceeds evidence limit")
	}
	e, err := readCodexTrace(ctx, io.LimitReader(f, 64<<20), parent, worker, session, attempt)
	if err == nil && e.TraceID != traceID {
		return nil, errors.New("native worker does not match the parent registry")
	}
	return e, err
}

func readCodexTrace(ctx context.Context, input io.Reader, parent, worker, session, attempt string) (*Evidence, error) {
	e := &Evidence{Source: "codex_rollout.v1", DriverSessionID: parent, WorkerRef: worker, SessionID: session, AttemptID: attempt, Complete: true, Calls: []Receipt{}}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	hash := sha256.New()
	seen := map[string]bool{}
	started, closed, bound := false, false, false
	previewBudget := 64 << 10
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		line := scanner.Bytes()
		if !closed {
			_, _ = hash.Write(line)
			_, _ = hash.Write([]byte{'\n'})
		}
		var row record
		if json.Unmarshal(line, &row) != nil {
			return nil, errors.New("native trace contains an invalid record")
		}
		if row.Type == "session_meta" {
			var m metadata
			// Forked rollouts can include their parent's historical metadata before
			// the child's first turn. Only the first record establishes ownership.
			if e.TraceID != "" && !started {
				var inherited struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(row.Payload, &inherited) == nil && inherited.ID == parent {
					continue
				}
			}
			if json.Unmarshal(row.Payload, &m) != nil || m.Source.Subagent.Spawn.Parent != parent || (m.ID != worker && m.Source.Subagent.Spawn.Path != worker) {
				return nil, errors.New("native worker ownership changed")
			}
			e.TraceID = m.ID
			e.StartedAt = m.Timestamp
		}
		if row.Type != "event_msg" {
			continue
		}
		var event struct {
			Type string          `json:"type"`
			Item json.RawMessage `json:"item"`
		}
		if json.Unmarshal(row.Payload, &event) != nil {
			return nil, errors.New("invalid native event")
		}
		if event.Type == "task_started" {
			if started {
				return nil, errors.New("worker has multiple turns; use a fresh step worker")
			}
			started = true
		}
		if event.Type == "task_complete" {
			e.FinishedAt = row.Timestamp
			closed = true
			continue
		}
		if event.Type != "item_completed" {
			continue
		}
		var item struct {
			Type      string          `json:"type"`
			Kind      string          `json:"kind"`
			ID        string          `json:"id"`
			Tool      string          `json:"tool"`
			Status    string          `json:"status"`
			Command   []string        `json:"command"`
			Output    string          `json:"aggregated_output"`
			Arguments json.RawMessage `json:"arguments"`
			ExitCode  *int            `json:"exit_code"`
			Failure   json.RawMessage `json:"failure"`
			Result    json.RawMessage `json:"result"`
			Changes   json.RawMessage `json:"changes"`
		}
		if json.Unmarshal(event.Item, &item) != nil {
			return nil, errors.New("invalid native tool event")
		}
		call := Receipt{ID: item.ID, Tool: item.Type, Status: "completed", At: row.Timestamp}
		switch item.Type {
		case "Reasoning", "AgentMessage", "SubAgentActivity", "Plan", "ContextCompaction":
			continue
		case "CommandExecution":
			commandJSON, _ := json.Marshal(item.Command)
			call.InputHash = fmt.Sprintf("sha256:%x", sha256.Sum256(commandJSON))
			call.InputPreview, call.InputOmitted = inputPreview(commandJSON, &previewBudget)
			if len(item.Command) > 0 {
				name := filepath.Base(item.Command[0])
				if safeName.MatchString(name) {
					call.Executable = name
				}
			}
			var contract struct {
				Attempt  string `json:"attempt_id"`
				Session  string `json:"session_id"`
				Revision string `json:"workflow_revision"`
				Step     string `json:"step_id"`
			}
			// Only stdout produced by a real completed command can bind a worker.
			if item.Status == "completed" && item.ExitCode != nil && *item.ExitCode == 0 && json.Unmarshal([]byte(item.Output), &contract) == nil && contract.Attempt == attempt && contract.Session == session && contract.Revision != "" && contract.Step != "" {
				bound = true
				e.RevisionID = contract.Revision
				e.StepID = contract.Step
			}
		case "McpToolCall", "DynamicToolCall":
			if !safeName.MatchString(item.Tool) {
				e.Complete = false
				continue
			}
			call.Tool = item.Tool
			if len(item.Arguments) > 0 {
				call.InputHash = fmt.Sprintf("sha256:%x", sha256.Sum256(item.Arguments))
			}
		case "Extension":
			if !safeName.MatchString(item.Kind) {
				e.Complete = false
				continue
			}
			call.Tool = item.Kind
		case "FileChange":
			call.InputHash = fmt.Sprintf("sha256:%x", sha256.Sum256(item.Changes))
			call.InputPreview, call.InputOmitted = inputPreview(item.Changes, &previewBudget)
		case "ImageView", "WebSearch":
		case "CollabAgentToolCall":
			// Further delegation requires its own trace coverage. Do not claim
			// completeness from a parent worker that merely spawned another one.
			if item.Tool != "wait" && item.Tool != "wait_agent" && item.Tool != "send_message" {
				e.Complete = false
			}
		default:
			e.Complete = false
			continue
		}
		if closed {
			return nil, errors.New("native worker continued after its completed turn")
		}
		if item.Status != "completed" && item.Status != "failed" && item.Status != "error" && item.Status != "interrupted" && item.Status != "cancelled" && (item.Type != "ImageView" || item.Status != "") {
			e.Complete = false
			continue
		}
		if item.Status == "failed" || item.Status == "error" || item.ExitCode != nil && *item.ExitCode != 0 || len(item.Failure) > 0 && !bytes.Equal(item.Failure, []byte("null")) {
			call.Status = "failed"
		}
		if item.Status == "interrupted" || item.Status == "cancelled" {
			call.Status = "interrupted"
		}
		var result struct {
			IsError bool `json:"isError"`
		}
		if json.Unmarshal(item.Result, &result) == nil && result.IsError {
			call.Status = "failed"
		}
		if call.ID == "" || seen[call.ID] {
			e.Complete = false
			continue
		}
		seen[call.ID] = true
		e.Calls = append(e.Calls, call)
		if len(e.Calls) > 512 {
			return nil, errors.New("native execution evidence exceeds receipt limit")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !started || !closed || !bound || e.TraceID == "" {
		return nil, errors.New("closed native worker trace with the exact step contract is unavailable")
	}
	e.TraceHash = fmt.Sprintf("sha256:%x", hash.Sum(nil))
	return e, nil
}
