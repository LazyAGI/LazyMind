package workflow

import (
	_ "embed"
	"encoding/json"
)

// Generated from Git by scripts/generate_workflow_source_metadata.py and bundled
// into Core so source dates remain available without a repository or network.
// Keys are immutable package digests; import times never stand in for source dates.
//
//go:embed builtin_source_metadata.json
var builtinWorkflowSourceJSON []byte

type builtinWorkflowSource struct {
	Path      string `json:"path"`
	Commit    string `json:"commit"`
	UpdatedAt string `json:"updated_at"`
}

var builtinWorkflowSources = func() map[string]builtinWorkflowSource {
	var sources map[string]builtinWorkflowSource
	if err := json.Unmarshal(builtinWorkflowSourceJSON, &sources); err != nil {
		panic("invalid bundled Workflow source metadata: " + err.Error())
	}
	return sources
}()
