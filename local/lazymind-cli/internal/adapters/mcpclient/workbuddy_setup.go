package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lazymind/agentconnector/internal/localfile"
)

// WorkBuddy closes its stdio probe after listing tools. An idle MCP session is
// therefore not a setup failure. Read the user's persisted enable/trust choices
// instead. Relocation may preserve an existing approval, but never grants new
// authorization or infers trust from our own managed config.
func workbuddySetup(path string) (trusted, enabled bool, err error) {
	_, servers, err := readJSONConfig(path)
	if err != nil {
		return false, false, err
	}
	var entry struct {
		stdioMCPDefinition
		Disabled bool   `json:"disabled"`
		Cwd      string `json:"cwd"`
	}
	if json.Unmarshal(servers[serverName], &entry) != nil || entry.Command == "" || (entry.Type != "" && entry.Type != "stdio") {
		return false, false, errors.New("invalid WorkBuddy MCP configuration")
	}
	enabled = !entry.Disabled
	key := workbuddyApprovalKey(entry.stdioMCPDefinition, entry.Cwd)
	body, err := os.ReadFile(filepath.Join(filepath.Dir(path), "mcp-approvals.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, enabled, nil
	}
	if err != nil {
		return false, enabled, err
	}
	var approvals map[string]json.RawMessage
	if err := json.Unmarshal(body, &approvals); err != nil {
		return false, enabled, err
	}
	if approvals == nil {
		return false, enabled, errors.New("invalid WorkBuddy approval store")
	}
	approval, exists := approvals[key]
	if !exists {
		return false, enabled, nil
	}
	var approvedAt *float64
	if err := json.Unmarshal(approval, &approvedAt); err != nil {
		return false, enabled, err
	}
	return approvedAt != nil, enabled, nil
}

// WorkBuddy 5.8.x binds approval to command, sorted args, environment key
// names and optional cwd. Environment values are deliberately not included.
func workbuddyApprovalKey(entry stdioMCPDefinition, cwd string) string {
	args := append([]string(nil), entry.Args...)
	sort.Strings(args)
	keys := make([]string, 0, len(entry.Env))
	for key := range entry.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	material := []string{entry.Command, strings.Join(args, ","), strings.Join(keys, ",")}
	if cwd != "" {
		material = append(material, cwd)
	}
	hash := sha256.Sum256([]byte(strings.Join(material, "|")))
	return hex.EncodeToString(hash[:]) + "::" + serverName
}

// WorkBuddy approval keys exclude environment values. Clear a destination grant
// on deployment changes even when the two registrations share an approval key.
func updateWorkBuddyApproval(ctx context.Context, path string, before, after stdioMCPDefinition, cwd string, sameDeployment bool) (func(context.Context) error, error) {
	oldKey, newKey := workbuddyApprovalKey(before, cwd), workbuddyApprovalKey(after, cwd)
	if sameDeployment && oldKey == newKey {
		return nil, nil
	}
	path = filepath.Join(filepath.Dir(path), "mcp-approvals.json")
	var original, update json.RawMessage
	edit := func(ctx context.Context, mutate func(map[string]json.RawMessage) bool) error {
		unlock, err := localfile.LockContext(ctx, path+".lazymind-lock")
		if err != nil {
			return err
		}
		defer unlock()
		body, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		var approvals map[string]json.RawMessage
		if err := json.Unmarshal(body, &approvals); err != nil {
			return err
		}
		if approvals == nil {
			return errors.New("invalid WorkBuddy approval store")
		}
		if !mutate(approvals) {
			return nil
		}
		body, err = json.MarshalIndent(approvals, "", "  ")
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return writeConfigFile(path, append(body, '\n'))
	}
	var approvalErr error
	err := edit(ctx, func(approvals map[string]json.RawMessage) bool {
		original = approvals[newKey]
		var approvedAt *float64
		if source := approvals[oldKey]; sameDeployment && len(source) != 0 {
			approvalErr = json.Unmarshal(source, &approvedAt)
			if approvalErr != nil {
				return false
			}
		}
		if approvedAt != nil && original == nil {
			update = approvals[oldKey]
		} else if approvedAt == nil && original != nil && !bytes.Equal(original, []byte("null")) {
			update = json.RawMessage("null")
		} else {
			return false
		}
		approvals[newKey] = update
		return true
	})
	if err != nil || approvalErr != nil || update == nil {
		return nil, errors.Join(err, approvalErr)
	}
	return func(ctx context.Context) error {
		return edit(ctx, func(approvals map[string]json.RawMessage) bool {
			if !bytes.Equal(approvals[newKey], update) {
				return false
			}
			if original == nil {
				delete(approvals, newKey)
			} else {
				approvals[newKey] = original
			}
			return true
		})
	}, nil
}
