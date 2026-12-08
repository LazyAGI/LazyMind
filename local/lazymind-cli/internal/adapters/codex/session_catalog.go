package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"lazymind/agentconnector/internal/agentcatalog"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/chatagent"
)

func ListSessions(ctx context.Context, configured string) ([]chatagent.NativeSession, error) {
	candidate, err := resolveRuntime(ctx, configured)
	if err != nil {
		return nil, err
	}
	home, err := codexHome()
	if err != nil {
		return nil, err
	}
	threadTimestamps, err := listCodexThreads(ctx, candidate.path, home)
	if err != nil {
		return nil, fmt.Errorf("list Codex sessions: %w", err)
	}
	return agentcatalog.CodexSessions(ctx, home, threadTimestamps)
}

func listCodexThreads(parent context.Context, binary, home string) (threads map[string]time.Time, err error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	command, err := agentexec.Command(ctx, binary, "app-server", "--listen", "stdio://")
	if err != nil {
		return nil, err
	}
	command.Env = append(command.Env, "CODEX_HOME="+home)
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	closePipes := func() {
		_ = stdin.Close()
		_ = stdout.Close()
	}
	if err := command.Start(); err != nil {
		closePipes()
		return nil, err
	}
	// A launcher can exit on cancellation while its child still holds stdout.
	stopClosing := context.AfterFunc(ctx, closePipes)
	defer func() {
		closePipes()
		_ = command.Wait()
		stopClosing()
		if ctxErr := ctx.Err(); ctxErr != nil {
			threads, err = nil, ctxErr
		}
	}()

	encoder, decoder := json.NewEncoder(stdin), json.NewDecoder(stdout)
	if err := callCodexAppServer(encoder, decoder, 1, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": "lazymind", "version": "1.0.0"},
	}, nil); err != nil {
		return nil, err
	}
	if err := encoder.Encode(map[string]string{"method": "initialized"}); err != nil {
		return nil, err
	}

	threads = make(map[string]time.Time)
	params := map[string]any{
		"archived":       false,
		"modelProviders": []string{},
		"sourceKinds":    []string{"cli", "vscode", "appServer"},
	}
	for id := 2; ; id++ {
		var page struct {
			Data []struct {
				ID        string `json:"id"`
				UpdatedAt int64  `json:"updatedAt"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := callCodexAppServer(encoder, decoder, id, "thread/list", params, &page); err != nil {
			return nil, err
		}
		for _, thread := range page.Data {
			var updatedAt time.Time
			if thread.UpdatedAt != 0 {
				updatedAt = time.Unix(thread.UpdatedAt, 0).UTC()
			}
			threads[thread.ID] = updatedAt
		}
		if page.NextCursor == "" {
			return threads, nil
		}
		params["cursor"] = page.NextCursor
	}
}

func callCodexAppServer(encoder *json.Encoder, decoder *json.Decoder, id int, method string, params, result any) error {
	if err := encoder.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var reply struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := decoder.Decode(&reply); err != nil {
			return fmt.Errorf("read %s response: %w", method, err)
		}
		if string(reply.ID) != strconv.Itoa(id) {
			continue
		}
		if reply.Error != nil {
			return fmt.Errorf("%s: %s (%d)", method, reply.Error.Message, reply.Error.Code)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(reply.Result, result)
	}
}
