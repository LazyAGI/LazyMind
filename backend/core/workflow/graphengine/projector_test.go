package graphengine

import (
	"testing"
)

// TestAppendUnique adds a value if not already present.
func TestAppendUnique(t *testing.T) {
	got := appendUnique([]string{"a", "b"}, "c")
	if len(got) != 3 || got[2] != "c" {
		t.Fatalf("got %v", got)
	}
}

// TestAppendUnique_SkipsDuplicate does not add duplicate values.
func TestAppendUnique_SkipsDuplicate(t *testing.T) {
	got := appendUnique([]string{"a", "b", "c"}, "b")
	if len(got) != 3 {
		t.Fatalf("got %v, want 3 elements", got)
	}
}

// TestAppendUnique_EmptySlice adds to empty slice.
func TestAppendUnique_EmptySlice(t *testing.T) {
	got := appendUnique([]string{}, "first")
	if len(got) != 1 || got[0] != "first" {
		t.Fatalf("got %v", got)
	}
}

// TestAppendUnique_NilSlice adds to nil slice.
func TestAppendUnique_NilSlice(t *testing.T) {
	got := appendUnique(nil, "only")
	if len(got) != 1 || got[0] != "only" {
		t.Fatalf("got %v", got)
	}
}

// TestProjectedEdgeKey uses edge ID when present.
func TestProjectedEdgeKey(t *testing.T) {
	edge := CompiledEdge{ID: "e1", From: "a", To: "b"}
	if got := projectedEdgeKey(edge); got != "e1" {
		t.Fatalf("got %q, want e1", got)
	}
}

// TestProjectedEdgeKey_Fallback uses from->to when ID is empty.
func TestProjectedEdgeKey_Fallback(t *testing.T) {
	edge := CompiledEdge{From: "a", To: "b"}
	if got := projectedEdgeKey(edge); got != "a->b" {
		t.Fatalf("got %q, want a->b", got)
	}
}

func TestFailedStepDoesNotExposeItsSuccessorAsReady(t *testing.T) {
	graph := &CompiledStateGraph{
		Nodes: map[string]CompiledNode{
			"prompt": {ID: "prompt"},
			"script": {ID: "script"},
		},
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "prompt"},
			{From: "prompt", To: "script"},
		},
	}
	projection := Project(graph, RuntimeSnapshot{Attempts: []AttemptFact{{
		StepID: "prompt", Status: "failed", Validity: "effective",
	}}})

	if len(projection.Ready) != 0 {
		t.Fatalf("failed prompt must not expose script, got ready=%v", projection.Ready)
	}
	if len(projection.Retryable) != 1 || projection.Retryable[0] != "prompt" {
		t.Fatalf("failed prompt must be an exact retry target, got retryable=%v", projection.Retryable)
	}
	if projection.Nodes["script"].Reachability != "unreachable" {
		t.Fatalf("script must remain unreachable: %#v", projection.Nodes["script"])
	}
}

func TestRuntimeAttemptStatusesRemainCurrentAndNotReady(t *testing.T) {
	graph := &CompiledStateGraph{
		Nodes:        map[string]CompiledNode{"step": {ID: "step"}},
		ControlEdges: []CompiledEdge{{From: "__start__", To: "step"}},
	}
	for _, status := range []string{"queued", "claimed", "cancelled", "canceled"} {
		t.Run(status, func(t *testing.T) {
			projection := Project(graph, RuntimeSnapshot{Attempts: []AttemptFact{{
				StepID: "step", Status: status, Validity: "effective",
			}}})
			if len(projection.Current) != 1 || projection.Current[0] != "step" {
				t.Fatalf("%s attempt must remain current, got %v", status, projection.Current)
			}
			if (status == "cancelled" || status == "canceled") && projection.Nodes["step"].Execution != "canceled" {
				t.Fatalf("noncanonical status: %s", projection.Nodes["step"].Execution)
			}
			if len(projection.Ready) != 0 {
				t.Fatalf("%s attempt must not be resubmitted as ready, got %v", status, projection.Ready)
			}
		})
	}
}

func TestProjectionIncludesStepApprovalDefaults(t *testing.T) {
	graph := &CompiledStateGraph{
		Nodes: map[string]CompiledNode{
			"auto":  {ID: "auto", Route: "all", Mode: "auto"},
			"human": {ID: "human", Route: "all", Mode: "human"},
		},
		StaticOrder: []string{"auto", "human"},
	}

	projection := Project(graph, RuntimeSnapshot{})
	if projection.Nodes["auto"].Mode != "auto" || projection.Nodes["auto"].RequiresApproval {
		t.Fatalf("auto node approval defaults not projected: %#v", projection.Nodes["auto"])
	}
	if projection.Nodes["human"].Mode != "human" || !projection.Nodes["human"].RequiresApproval {
		t.Fatalf("human node approval defaults not projected: %#v", projection.Nodes["human"])
	}
}

func TestCompletedProjectionExposesDeclaredContinuation(t *testing.T) {
	graph := &CompiledStateGraph{
		Nodes: map[string]CompiledNode{
			"outline": {ID: "outline"},
			"draft": {
				ID:    "draft",
				Input: &Expression{Material: "outline_document"},
			},
		},
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "outline"},
			{From: "outline", To: "__end__"},
		},
		Runtime: RuntimePolicy{CompletedContinueSteps: []string{"draft"}},
	}
	projection := Project(graph, RuntimeSnapshot{
		Attempts:  []AttemptFact{{StepID: "outline", Status: "succeeded", Validity: "effective"}},
		Materials: []MaterialValue{{MaterialID: "outline_document", RevisionID: "outline-r1", Valid: true}},
	})

	if !projection.Completed || len(projection.Continue) != 1 || projection.Continue[0] != "draft" {
		t.Fatalf("completed projection must expose its declared continuation: %#v", projection)
	}
}

// TestDecideRoute_StartNode returns start-route activated nodes.
func TestDecideRoute_StartNode(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "sequence",
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "a", Condition: &Expression{Material: "input_ready"}},
			{From: "__start__", To: "b"},
		},
	}
	materials := []MaterialValue{
		{MaterialID: "input_ready", RevisionID: "r1", Valid: true},
	}
	decision := DecideRoute(graph, "__start__", materials)
	if len(decision.Activated) < 1 {
		t.Fatalf("expected activated nodes, got %v", decision.Activated)
	}
}

// TestDecideRoute_SkipCondition prunes edge when material is missing.
func TestDecideRoute_SkipCondition(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "sequence",
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "a", Condition: &Expression{Material: "missing_mat"}},
		},
	}
	decision := DecideRoute(graph, "__start__", nil)
	if decision.Activated != nil {
		t.Fatalf("expected no activated nodes, got %v", decision.Activated)
	}
	if len(decision.Pruned) != 1 || decision.Pruned[0] != "a" {
		t.Fatalf("expected a pruned, got %v", decision.Pruned)
	}
}

// TestDecideRoute_BypassesNodeWithSatisfiedSkipIf.
func TestDecideRoute_BypassesNodeWithSatisfiedSkipIf(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "sequence",
		Nodes: map[string]CompiledNode{
			"b": {ID: "b", SkipIf: &Expression{Material: "skip_flag"}},
		},
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "b"},
			{From: "b", To: "__end__"},
		},
	}
	materials := []MaterialValue{
		{MaterialID: "skip_flag", RevisionID: "r1", Valid: true},
	}
	decision := DecideRoute(graph, "__start__", materials)
	if len(decision.Bypassed) != 1 || decision.Bypassed[0] != "b" {
		t.Fatalf("expected b bypassed, got %v", decision.Bypassed)
	}
}

// TestSelectRouteTarget_LLMChoice freezes the selected target.
func TestSelectRouteTarget_LLMChoice(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "sequence",
		Nodes: map[string]CompiledNode{
			"step_a": {ID: "step_a", Route: "choice"},
		},
		ControlEdges: []CompiledEdge{
			{From: "step_a", To: "target_1", When: "user chose 1"},
			{From: "step_a", To: "target_2", When: "user chose 2"},
		},
	}
	decision := RouteDecision{
		Activated: []string{"target_1", "target_2"},
	}
	result := SelectRouteTarget(graph, "step_a", "target_1", decision)
	if len(result.Activated) != 1 || result.Activated[0] != "target_1" {
		t.Fatalf("expected only target_1 activated, got %v", result.Activated)
	}
	if len(result.Pruned) != 1 || result.Pruned[0] != "target_2" {
		t.Fatalf("expected target_2 pruned, got %v", result.Pruned)
	}
}

// TestSelectRouteTarget_NonChoiceRoute returns decision unchanged.
func TestSelectRouteTarget_NonChoiceRoute(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "sequence",
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "a"},
		},
	}
	decision := RouteDecision{Activated: []string{"a"}}
	result := SelectRouteTarget(graph, "__start__", "a", decision)
	if len(result.Activated) != 1 || result.Activated[0] != "a" {
		t.Fatalf("expected decision unchanged, got %v", result)
	}
}

func TestPrunedEntryKeepsFutureStepVisibleUntilItsRouteIsDecided(t *testing.T) {
	graph := &CompiledStateGraph{
		StartRoute: "choice",
		Nodes: map[string]CompiledNode{
			"review": {ID: "review", Route: "choice"},
			"revise": {ID: "revise"},
		},
		ControlEdges: []CompiledEdge{
			{From: "__start__", To: "review", When: "review"},
			{From: "__start__", To: "revise", When: "revise directly"},
			{From: "review", To: "revise", When: "revise after review"},
			{From: "review", To: "__end__", When: "finish"},
		},
	}
	snapshot := RuntimeSnapshot{
		Routes:   []RouteFact{{From: "__start__", Activated: []string{"review"}, Pruned: []string{"revise"}, Validity: "effective"}},
		Attempts: []AttemptFact{{StepID: "review", Status: "running", Validity: "effective"}},
	}
	node := Project(graph, snapshot).Nodes["revise"]
	if node.Branch != "active" || node.Reachability != "unreachable" || node.Readiness != "not_applicable" {
		t.Fatalf("future revision must remain visible without becoming executable: %+v", node)
	}
	snapshot.Attempts[0].Status = "succeeded"
	snapshot.Routes = append(snapshot.Routes, RouteFact{From: "review", Activated: []string{"__end__"}, Pruned: []string{"revise"}, Validity: "effective"})
	if node := Project(graph, snapshot).Nodes["revise"]; node.Branch != "pruned" {
		t.Fatalf("finished branch must not retain revision: %+v", node)
	}
}

func TestDecidedRoutesRequireEffectivePersistedChoices(t *testing.T) {
	graph := &CompiledStateGraph{
		Nodes: map[string]CompiledNode{
			"prepare": {ID: "prepare", Route: "choice"},
			"outline": {ID: "outline"},
			"flat":    {ID: "flat"},
		},
		ControlEdges: []CompiledEdge{
			{From: "prepare", To: "outline", When: "sectioned document"},
			{From: "prepare", To: "flat", When: "short article"},
		},
	}
	snapshot := RuntimeSnapshot{Attempts: []AttemptFact{{StepID: "prepare", Status: "succeeded", Validity: "effective"}}}
	if p := Project(graph, snapshot); len(p.DecidedRoutes) != 0 {
		t.Fatalf("candidate exits must not be presented as a committed route: %v", p.DecidedRoutes)
	}
	snapshot.Routes = []RouteFact{{From: "prepare", Activated: []string{"outline"}, Pruned: []string{"flat"}, Validity: "effective"}}
	p := Project(graph, snapshot)
	if len(p.DecidedRoutes) != 1 || p.DecidedRoutes[0] != "prepare" || p.Nodes["flat"].Branch != "pruned" || p.Nodes["outline"].Execution != "none" {
		t.Fatalf("route must be known before its selected step starts: %+v", p)
	}
	snapshot.Routes[0].Validity = "stale"
	if p := Project(graph, snapshot); len(p.DecidedRoutes) != 0 {
		t.Fatalf("rewinding must invalidate the old route: %v", p.DecidedRoutes)
	}
}
