package graphengine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinPPTCompiledAcceptanceRequiresFinalVisualReview(t *testing.T) {
	root := filepath.Join("../../../..", "workflows", "ppt-workflow")
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	result := Compile(read("workflow.yaml"), read("scenario/state.yml"), "", ProfilePublish)
	if !result.Valid {
		t.Fatalf("compile PPT package: %+v", result.Diagnostics)
	}
	// Inspect the serialized execution contract received by either executor,
	// rather than the source prompt in isolation: acceptance must not undo it.
	var delivered CompiledStateGraph
	if err := json.Unmarshal(result.Graph.JSON(), &delivered); err != nil {
		t.Fatal(err)
	}
	node := delivered.Nodes["generate_ppt"]
	acceptance := strings.Join(node.Acceptance, "\n")
	if !strings.Contains(acceptance, "runtime/prompts/final_pptx_review.md") ||
		!strings.Contains(acceptance, "must not count as successful completion") {
		t.Fatalf("native acceptance lost final-file review or failed-fallback semantics: %s", acceptance)
	}
	if strings.Contains(acceptance, "repairs are advisory") || strings.Contains(acceptance, "must never fail a step") {
		t.Fatalf("native acceptance still overrides the final review gate: %s", acceptance)
	}
	if node.Execution == nil {
		t.Fatal("missing shared execution policy")
	}
	found := false
	for _, skill := range node.Execution.Skills {
		found = found || skill == "runtime/prompts/final_pptx_review.md"
	}
	if !found {
		t.Fatal("final-file review policy is absent from the compiled execution contract")
	}
}
