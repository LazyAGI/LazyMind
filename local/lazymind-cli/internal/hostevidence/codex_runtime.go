package hostevidence

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"time"
)

type CodexTurnRuntime struct {
	TurnID          string `json:"turn_id"`
	ClientVersion   string `json:"client_version,omitempty"`
	Model           string `json:"model,omitempty"`
	ModelProvider   string `json:"model_provider,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// ReadCodexTurnRuntime only uses recorded configuration for verified turns.
func ReadCodexTurnRuntime(ctx context.Context, profile, thread string, turns map[string]bool, cutoff time.Time) []CodexTurnRuntime {
	if len(turns) == 0 {
		return nil
	}
	paths, err := rolloutPaths(ctx, profile, thread)
	if err != nil || len(paths) != 1 {
		return nil
	}
	file, err := os.Open(paths[0])
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return nil
	}
	return readCodexTurnRuntime(ctx, io.LimitReader(file, 64<<20), thread, turns, cutoff)
}

func runtimeToken(value string) string {
	if safeName.MatchString(value) {
		return value
	}
	return ""
}

func readCodexTurnRuntime(ctx context.Context, input io.Reader, thread string, turns map[string]bool, cutoff time.Time) []CodexTurnRuntime {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	var header record
	var session struct {
		ID            string `json:"id"`
		ClientVersion string `json:"cli_version"`
		ModelProvider string `json:"model_provider"`
	}
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session_meta" ||
		json.Unmarshal(header.Payload, &session) != nil || session.ID != thread {
		return nil
	}
	var result []CodexTurnRuntime
	seen := make(map[string]bool)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		var row record
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			return nil
		}
		// An additional session header can indicate copied or resumed history.
		// Its client configuration cannot be attributed to the original header.
		if row.Type == "session_meta" {
			return nil
		}
		if row.Type != "turn_context" || row.Timestamp.IsZero() || row.Timestamp.After(cutoff) {
			continue
		}
		var turn struct {
			TurnID          string `json:"turn_id"`
			Model           string `json:"model"`
			ModelProvider   string `json:"model_provider"`
			ReasoningEffort string `json:"effort"`
		}
		if json.Unmarshal(row.Payload, &turn) != nil || !turns[turn.TurnID] || seen[turn.TurnID] {
			continue
		}
		provider := runtimeToken(turn.ModelProvider)
		if provider == "" {
			provider = runtimeToken(session.ModelProvider)
		}
		seen[turn.TurnID] = true
		result = append(result, CodexTurnRuntime{
			TurnID: turn.TurnID, ClientVersion: runtimeToken(session.ClientVersion),
			Model: runtimeToken(turn.Model), ModelProvider: provider, ReasoningEffort: runtimeToken(turn.ReasoningEffort),
		})
	}
	if scanner.Err() != nil {
		return nil
	}
	return result
}
