package assistantbridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/hostevidence"
	"lazymind/agentconnector/internal/workflowhost"
)

type workflowLogRead struct {
	ID                  string `json:"id"`
	RunID               string `json:"run_id"`
	DriverID            string `json:"driver_session_id"`
	CutoffMS            int64  `json:"cutoff_ms"`
	ResultsCutoffMS     int64  `json:"results_cutoff_ms"`
	StartedMS           int64  `json:"started_ms"`
	IncludeConversation bool   `json:"include_conversation,omitempty"`
}

type workflowHostLog struct {
	Time            time.Time `json:"time"`
	Event           string    `json:"event"`
	Tool            string    `json:"tool,omitempty"`
	Status          string    `json:"status,omitempty"`
	DurationMS      *int64    `json:"duration_ms,omitempty"`
	TurnID          string    `json:"turn_id,omitempty"`
	ItemID          string    `json:"item_id,omitempty"`
	AttemptID       string    `json:"attempt_id,omitempty"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorSummary    string    `json:"error_summary,omitempty"`
	ErrorDetail     string    `json:"error_detail,omitempty"`
	ErrorStack      string    `json:"error_stack,omitempty"`
	Text            string    `json:"text,omitempty"`
	OmittedCount    int       `json:"omitted_count,omitempty"`
	TruncatedFields []string  `json:"truncated_fields,omitempty"`
	RunBound        bool      `json:"run_bound,omitempty"`
}

type pendingWorkflowLog struct {
	read    workflowLogRead
	pair    workflowhost.Pairing
	sent    bool
	entries chan []workflowHostLog
}

type workflowLogBinding struct {
	Connector           string `json:"connector_id"`
	Provider            string `json:"provider"`
	Driver              string `json:"driver_session_id"`
	Cutoff              int64  `json:"cutoff_ms"`
	ResultsCutoff       int64  `json:"results_cutoff_ms"`
	Started             int64  `json:"started_ms"`
	IncludeConversation bool   `json:"include_conversation"`
}

func (s *Server) handleWorkflowLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Grant string `json:"grant"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.Grant == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "INVALID_LOG_GRANT"})
		return
	}
	api, err := coreapi.New(s.store)
	if err != nil {
		workflowHostError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	scope, err := s.store.AccountScope()
	if err != nil {
		workflowHostError(w, err)
		return
	}
	runID := r.PathValue("session")
	path := "/workflow-sessions/" + url.PathEscape(runID) + "/log-export"
	var binding workflowLogBinding
	if err := api.DoJSON(ctx, http.MethodPost, path, input, &binding); err != nil {
		workflowHostError(w, err)
		return
	}
	pair, err := workflowhost.Load(s.store.Directory(), binding.Connector, scope)
	if err != nil || pair.Provider != binding.Provider {
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "LOG_HOST_NOT_PAIRED"})
		return
	}
	headers := http.Header{"X-Workflow-Host-Credential": {pair.Token}}
	if err := api.DoJSONHeaders(ctx, http.MethodPost, path, input, nil, headers); err != nil {
		workflowHostError(w, err)
		return
	}

	read := workflowLogRead{ID: rand.Text(), RunID: runID, DriverID: binding.Driver, CutoffMS: binding.Cutoff,
		ResultsCutoffMS: max(binding.ResultsCutoff, binding.Cutoff), StartedMS: binding.Started,
		IncludeConversation: binding.IncludeConversation}
	finish := func(entries []workflowHostLog) {
		if entries == nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"code": "LOG_HOST_UNAVAILABLE"})
			return
		}
		if _, err := workflowhost.Verify(s.store.Directory(), pair.ConnectorID, pair.Token, scope); err != nil {
			workflowHostError(w, err)
			return
		}
		if err := api.DoJSONHeaders(ctx, http.MethodPost, path, input, nil, headers); err != nil {
			workflowHostError(w, err)
			return
		}
		filtered := filterWorkflowHostLogs(read, entries)
		result := map[string]any{"run_id": runID, "entries": filtered}
		if pair.Provider == "codex" {
			turns := make(map[string]bool)
			for i := range filtered {
				entry := &filtered[i]
				if entry.RunBound && len(turns) < 128 {
					turns[entry.TurnID] = true
				}
				entry.RunBound = false
			}
			runtimeCtx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			if turns := hostevidence.ReadCodexTurnRuntime(runtimeCtx, pair.Profile, read.DriverID, turns, time.UnixMilli(read.CutoffMS)); len(turns) > 0 {
				result["runtime_turns"] = turns
			}
		}
		writeJSON(w, http.StatusOK, result)
	}
	if pair.Provider == "workbuddy" {
		finish(readWorkBuddyWorkflowLogs(ctx, read))
		return
	}
	job := &pendingWorkflowLog{read: read, pair: pair, entries: make(chan []workflowHostLog, 1)}
	s.workflowLogsMu.Lock()
	if s.workflowLogs[pair.ConnectorID] != nil {
		s.workflowLogsMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"code": "LOG_HOST_BUSY"})
		return
	}
	if s.workflowLogs == nil {
		s.workflowLogs = make(map[string]*pendingWorkflowLog)
	}
	s.workflowLogs[pair.ConnectorID] = job
	s.workflowLogsMu.Unlock()
	defer func() {
		s.workflowLogsMu.Lock()
		delete(s.workflowLogs, pair.ConnectorID)
		s.workflowLogsMu.Unlock()
	}()

	select {
	case entries := <-job.entries:
		finish(entries)
	case <-ctx.Done():
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"code": "LOG_HOST_TIMEOUT"})
	}
}

func (s *Server) takeWorkflowLogRead(pair workflowhost.Pairing) *workflowLogRead {
	s.workflowLogsMu.Lock()
	defer s.workflowLogsMu.Unlock()
	job := s.workflowLogs[pair.ConnectorID]
	if job == nil || job.sent || job.pair != pair {
		return nil
	}
	job.sent = true
	return &job.read
}

var workflowLogTool = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$`)

func (s *Server) handleWorkflowLogResult(w http.ResponseWriter, r *http.Request) {
	pair, _, ok := s.workflowHost(w, r)
	if !ok {
		return
	}
	var entries []workflowHostLog
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&entries) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "LOG_HOST_INVALID_RESULT"})
		return
	}
	s.workflowLogsMu.Lock()
	defer s.workflowLogsMu.Unlock()
	job := s.workflowLogs[pair.ConnectorID]
	if job == nil || !job.sent || job.pair != pair || job.read.ID != r.PathValue("request") {
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "LOG_HOST_REQUEST_EXPIRED"})
		return
	}
	select {
	case job.entries <- entries:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

var privateHostLogKey = regexp.MustCompile(`(?is)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)
var privateHostLogText = regexp.MustCompile(`(?im)^.*(?:authorization|cookie|api[-_ ]?key|[\w-]*token|password|[\w-]*secret|credential|execution[-_ ]?handle|\bx-[\w-]+)["\x27]?\s*[:=].*$|\b(?:Bearer|Basic)\s+[A-Za-z0-9+/_.~=-]+|\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)\w[\w.-]*|\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+|[a-z][a-z0-9+.-]*://[^\s/@]+:[^\s/@]+@[^\s]+|https?://[^\s?#]+\?[^\s#]+`)

func safeHostLogText(text string, limit int) (string, bool) {
	text = privateHostLogKey.ReplaceAllString(text, "[REDACTED]")
	text = strings.TrimSpace(privateHostLogText.ReplaceAllString(text, "[REDACTED]"))
	if len(text) <= limit {
		return text, false
	}
	for i := limit; i >= 0; i-- {
		if utf8.RuneStart(text[i]) {
			return text[:i] + "…", true
		}
	}
	return "", true
}

func filterWorkflowHostLogs(read workflowLogRead, entries []workflowHostLog) []workflowHostLog {
	valid := make([]workflowHostLog, 0, len(entries))
	for _, entry := range entries {
		hostTruncation := entry.TruncatedFields
		entry.TruncatedFields = nil
		limitText := func(field, text string, limit int) string {
			value, truncated := safeHostLogText(text, limit)
			if truncated || slices.Contains(hostTruncation, field) {
				entry.TruncatedFields = append(entry.TruncatedFields, field)
			}
			return value
		}
		at := entry.Time.UnixMilli()
		if entry.Time.IsZero() || at > read.ResultsCutoffMS {
			continue
		}
		if at > read.CutoffMS {
			result := entry.Event == "tool.result" && entry.DurationMS != nil && *entry.DurationMS >= at-read.CutoffMS
			answer := entry.Event == "conversation.assistant" && entry.RunBound && workflowLogTool.MatchString(entry.TurnID)
			if !result && !answer {
				continue
			}
		}
		switch entry.Event {
		case "export.truncated", "conversation.truncated", "conversation.untimed":
			if entry.OmittedCount > 0 && (entry.Event == "export.truncated" || read.IncludeConversation) {
				valid = append(valid, workflowHostLog{Time: entry.Time, Event: entry.Event, OmittedCount: entry.OmittedCount})
			}
			continue
		case "agent.turn", "tool.call", "tool.result":
			entry.Text = ""
		case "conversation.user", "conversation.assistant":
			if !read.IncludeConversation {
				continue
			}
			entry.Text = limitText("text", entry.Text, 8192)
			if entry.Text == "" {
				continue
			}
			entry.Tool, entry.Status, entry.DurationMS, entry.AttemptID = "", "", nil, ""
		default:
			continue
		}
		switch entry.Status {
		case "", "running", "completed", "failed", "interrupted":
		default:
			entry.Status = ""
		}
		if !workflowLogTool.MatchString(entry.Tool) {
			entry.Tool = ""
		}
		if !workflowLogTool.MatchString(entry.TurnID) {
			entry.TurnID = ""
		}
		entry.RunBound = entry.RunBound && entry.Event == "agent.turn" && entry.TurnID != ""
		if !workflowLogTool.MatchString(entry.ItemID) {
			entry.ItemID = ""
		}
		if !workflowLogTool.MatchString(entry.AttemptID) {
			entry.AttemptID = ""
		}
		if entry.DurationMS != nil && *entry.DurationMS < 0 {
			entry.DurationMS = nil
		}
		entry.ErrorCode, entry.ErrorSummary = "", ""
		entry.OmittedCount = 0
		if entry.Status == "failed" {
			entry.ErrorCode, entry.ErrorSummary = "HOST_EXECUTION_FAILED", "Host reported an execution error"
			entry.ErrorDetail = limitText("error_detail", entry.ErrorDetail, 2048)
			entry.ErrorStack = limitText("error_stack", entry.ErrorStack, 8192)
		} else {
			entry.ErrorDetail, entry.ErrorStack = "", ""
		}
		valid = append(valid, entry)
	}
	return valid
}
