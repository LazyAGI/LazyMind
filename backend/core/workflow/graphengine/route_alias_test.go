package graphengine

import (
	"strings"
	"testing"
)

func TestRouteAliasEntersInsertedChain(t *testing.T) {
	graph := &CompiledStateGraph{Nodes: map[string]CompiledNode{"a": {Route: "choice"}, "check": {}, "check2": {}, "b": {}, "other": {}}, ControlEdges: []CompiledEdge{
		{From: "a", To: "check", When: "chosen", TargetAliases: []string{"b"}},
		{From: "a", To: "other", When: "alternative"},
		{From: "check", To: "check2"}, {From: "check2", To: "b"},
	}}
	target, err := ResolveRouteTarget(graph, "a", "b")
	if err != nil || target != "check" {
		t.Fatalf("target=%q err=%v", target, err)
	}
	decision := SelectRouteTarget(graph, "a", target, DecideRoute(graph, "a", nil))
	if len(decision.Activated) != 1 || decision.Activated[0] != "check" || len(decision.Pruned) != 1 || decision.Pruned[0] != "other" {
		t.Fatalf("wrong choice: %+v", decision)
	}
	// No implicit mapping for an unaliased descendant.
	if target, err := ResolveRouteTarget(graph, "a", "check2"); err != nil || target != "check2" {
		t.Fatal(target, err)
	}
	graph.ControlEdges = append(graph.ControlEdges, CompiledEdge{From: "check", To: "other"})
	if _, err := ResolveRouteTarget(graph, "a", "b"); err == nil {
		t.Fatal("branching alias accepted")
	}
}

func TestCompileRejectsInvalidRouteAliases(t *testing.T) {
	workflow := "id: aliases\nsteps: [{id: a}, {id: check}, {id: b}, {id: other}]\n"
	state := `transitions:
 __start__: [{to: a}]
 a: [{to: check, when: chosen, target_aliases: [b]}, {to: other, when: alternate}]
 check: [{to: b}]
 b: [{to: __end__}]
 other: [{to: __end__}]
steps:
 a: {route: choice}
 check: {}
 b: {}
 other: {}
`
	compiled := Compile(workflow, state, "", ProfilePublish)
	if !compiled.Valid {
		t.Fatalf("valid alias rejected: %+v", compiled.Diagnostics)
	}
	for _, bad := range []string{
		strings.Replace(state, "target_aliases: [b]", "target_aliases: [missing]", 1),
		strings.Replace(state, "target_aliases: [b]", "target_aliases: [other]", 1),
		strings.Replace(state, "check: [{to: b}]", "check: [{to: b, when: maybe}]", 1),
		strings.Replace(state, "target_aliases: [b]", "target_aliases: [b, b]", 1),
	} {
		result := Compile(workflow, bad, "", ProfilePublish)
		found := false
		for _, d := range result.Diagnostics {
			found = found || d.Code == "E_ROUTE_ALIAS_INVALID"
		}
		if result.Valid || !found {
			t.Fatalf("bad alias accepted: %+v", result.Diagnostics)
		}
	}
}
