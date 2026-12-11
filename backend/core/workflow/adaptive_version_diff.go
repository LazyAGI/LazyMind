package workflow

import (
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type adaptiveBaselineChange struct {
	Kind   string   `json:"kind"`
	Target string   `json:"target"`
	StepID string   `json:"stepId,omitempty"`
	Fields []string `json:"fields,omitempty"`
}

// Compare the actual editable snapshot with the immutable initial package.
// Reverted operations and rejected sibling trials therefore do not appear here.
func adaptiveBaselineChanges(base, current map[string]string) []adaptiveBaselineChange {
	out := []adaptiveBaselineChange{}
	paths := map[string]bool{}
	for p := range base {
		paths[p] = true
	}
	for p := range current {
		paths[p] = true
	}
	ordered := make([]string, 0, len(paths))
	for p := range paths {
		ordered = append(ordered, p)
	}
	sort.Strings(ordered)
	for _, p := range ordered {
		if base[p] == current[p] {
			continue
		}
		if p == "scenario/state.yml" {
			var before, after map[string]any
			// Invalid drafts remain editable; show the changed file until it parses.
			if yaml.Unmarshal([]byte(base[p]), &before) == nil && yaml.Unmarshal([]byte(current[p]), &after) == nil {
				bs, beforeErr := adaptiveStepIndex(before["steps"])
				as, afterErr := adaptiveStepIndex(after["steps"])
				if beforeErr != nil || afterErr != nil {
					out = append(out, adaptiveBaselineChange{Kind: "file", Target: p})
					continue
				}
				// The editor serializes a list, while generated packages may use a
				// mapping. Identity is already represented by the index key.
				for _, steps := range []map[string]any{bs, as} {
					for _, value := range steps {
						if step, ok := value.(map[string]any); ok {
							delete(step, "id")
						}
					}
				}
				ids := map[string]bool{}
				for id := range bs {
					ids[id] = true
				}
				for id := range as {
					ids[id] = true
				}
				names := make([]string, 0, len(ids))
				for id := range ids {
					names = append(names, id)
				}
				sort.Strings(names)
				for _, id := range names {
					b, bok := bs[id]
					a, aok := as[id]
					if reflect.DeepEqual(b, a) && bok == aok {
						continue
					}
					kind := "modified"
					value := a
					if !bok {
						kind = "added"
					}
					if !aok {
						kind = "removed"
						value = b
					}
					label := id
					if node, ok := value.(map[string]any); ok {
						if s, ok := node["label"].(string); ok && s != "" {
							label = s + " (" + id + ")"
						}
					}
					fields := []string{}
					bm, _ := b.(map[string]any)
					am, _ := a.(map[string]any)
					keys := map[string]bool{}
					for key := range bm {
						keys[key] = true
					}
					for key := range am {
						keys[key] = true
					}
					for key := range keys {
						if !reflect.DeepEqual(bm[key], am[key]) {
							fields = append(fields, key)
						}
					}
					sort.Strings(fields)
					out = append(out, adaptiveBaselineChange{Kind: kind, Target: label, StepID: id, Fields: fields})
				}
				delete(before, "steps")
				delete(after, "steps")
				if !reflect.DeepEqual(before, after) {
					out = append(out, adaptiveBaselineChange{Kind: "routing"})
				}
				continue
			}
		}
		kind := "file"
		switch p {
		case "workflow.yaml":
			kind = "definition"
		case "scenario/scenario.md":
			kind = "scenario"
		case "scenario/layout.json":
			kind = "layout"
		}
		if strings.HasPrefix(p, "scripts/") {
			kind = "script"
		}
		out = append(out, adaptiveBaselineChange{Kind: kind, Target: p})
	}
	return out
}
