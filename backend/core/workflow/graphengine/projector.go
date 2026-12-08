package graphengine

import (
	"fmt"
	"sort"

	"lazymind/core/common/executionstatus"
)

// ResolveRouteTarget preserves a tool's destination while entering the inserted
// chain first. Only an explicit, unique alias through unconditional edges is valid;
// arbitrary reachability must never let a tool jump over required work.
func ResolveRouteTarget(graph *CompiledStateGraph, from, target string) (string, error) {
	var matches []CompiledEdge
	direct := false
	for _, edge := range graph.ControlEdges {
		if edge.From != from {
			continue
		}
		direct = direct || edge.To == target
		for _, alias := range edge.TargetAliases {
			if alias == target {
				matches = append(matches, edge)
			}
		}
	}
	if len(matches) == 0 {
		return target, nil
	}
	if len(matches) != 1 || direct {
		return "", fmt.Errorf("ambiguous route target alias %q from %q", target, from)
	}
	if _, ok := graph.Nodes[target]; !ok && target != "__end__" {
		return "", fmt.Errorf("route target alias %q is not a task step", target)
	}
	entry := matches[0].To
	seen := map[string]bool{}
	for current := entry; current != target; {
		node, exists := graph.Nodes[current]
		if !exists || seen[current] || node.SkipIf != nil {
			return "", fmt.Errorf("route target alias %q has no unconditional insertion chain", target)
		}
		seen[current] = true
		var next []CompiledEdge
		for _, edge := range graph.ControlEdges {
			if edge.From == current {
				next = append(next, edge)
			}
		}
		if len(next) != 1 || next[0].When != "" || next[0].Legacy != "" || next[0].Condition != nil {
			return "", fmt.Errorf("route target alias %q crosses a conditional or branching step", target)
		}
		current = next[0].To
	}
	return entry, nil
}

func DecideRoute(graph *CompiledStateGraph, from string, materials []MaterialValue) RouteDecision {
	decision := RouteDecision{}
	var decideFrom func(string)
	decideFrom = func(source string) {
		route := graph.StartRoute
		if node, ok := graph.Nodes[source]; ok {
			route = node.Route
		}
		matched := false
		for _, edge := range graph.ControlEdges {
			if edge.From != source {
				continue
			}
			llmDecided := edge.When != "" || edge.Legacy != ""
			evaluation := Evaluation{Satisfied: true}
			if !llmDecided {
				evaluation = Evaluate(edge.Condition, materials)
			}
			if !evaluation.Satisfied || (route == "choice" && matched && !llmDecided) {
				decision.Pruned = append(decision.Pruned, edge.To)
				continue
			}
			if !llmDecided {
				matched = true
			}
			decision.Witnesses = append(decision.Witnesses, evaluation.Witnesses...)
			node, isNode := graph.Nodes[edge.To]
			if isNode && node.SkipIf != nil {
				skip := Evaluate(node.SkipIf, materials)
				if skip.Satisfied {
					decision.Bypassed = append(decision.Bypassed, edge.To)
					decision.Witnesses = append(decision.Witnesses, skip.Witnesses...)
					decideFrom(edge.To)
					continue
				}
			}
			decision.Activated = append(decision.Activated, edge.To)
		}
	}
	decideFrom(from)
	return decision
}

// SelectRouteTarget freezes an LLM-decided choice only after ChatAgent actually
// advances one of its candidates. Until then every hinted exit remains
// Reachable. Machine-decided schema-v3 routes keep their existing behavior.
func SelectRouteTarget(graph *CompiledStateGraph, from, target string, decision RouteDecision) RouteDecision {
	route := graph.StartRoute
	if node, ok := graph.Nodes[from]; ok {
		route = node.Route
	}
	if route != "choice" {
		return decision
	}
	hasLLMHint := false
	for _, edge := range graph.ControlEdges {
		if edge.From == from && (edge.When != "" || edge.Legacy != "") {
			hasLLMHint = true
			break
		}
	}
	if !hasLLMHint {
		return decision
	}
	selected := false
	for _, candidate := range decision.Activated {
		if candidate == target {
			selected = true
			break
		}
	}
	if !selected {
		return decision
	}
	result := decision
	result.Activated = []string{target}
	for _, candidate := range decision.Activated {
		if candidate != target {
			result.Pruned = appendUnique(result.Pruned, candidate)
		}
	}
	return result
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// Project calculates the full live state from immutable graph and persisted facts.
// It performs no writes and is safe to call both inside a transition transaction
// and from read-only projection handlers.
func Project(graph *CompiledStateGraph, snapshot RuntimeSnapshot) Projection {
	projection := Projection{Nodes: map[string]NodeProjection{}}
	latest := map[string]AttemptFact{}
	stale := map[string]bool{}
	for _, attempt := range snapshot.Attempts {
		attempt.Status = executionstatus.Normalize(attempt.Status)
		if attempt.Validity == "stale" {
			stale[attempt.StepID] = true
			continue
		}
		latest[attempt.StepID] = attempt
	}
	materials := snapshot.Materials
	routes := map[string]RouteFact{}
	staleEdgeStates := map[string]bool{}
	for _, route := range snapshot.Routes {
		if route.Validity == "stale" {
			for _, to := range append(append([]string{}, route.Activated...), route.Pruned...) {
				staleEdgeStates[route.From+"->"+to] = true
			}
			for _, bypassID := range route.Bypassed {
				for _, edge := range graph.ControlEdges {
					if edge.From == bypassID || edge.To == bypassID {
						staleEdgeStates[projectedEdgeKey(edge)] = true
					}
				}
			}
		} else {
			routes[route.From] = route
		}
	}
	// Candidate exits are not a selected route until its decision is persisted.
	for from := range routes {
		projection.DecidedRoutes = append(projection.DecidedRoutes, from)
	}
	edgesByFrom := map[string][]CompiledEdge{}
	for _, edge := range graph.ControlEdges {
		edgesByFrom[edge.From] = append(edgesByFrom[edge.From], edge)
	}
	activeTargets, prunedTargets, bypassed := map[string]bool{}, map[string]bool{}, map[string]bool{}
	edgeStates := map[string]string{}

	var activateFrom func(string)
	activateFrom = func(from string) {
		edges := edgesByFrom[from]
		if len(edges) == 0 {
			return
		}
		var activated, pruned, frozenBypassed []string
		if fact, ok := routes[from]; ok {
			activated, pruned, frozenBypassed = fact.Activated, fact.Pruned, fact.Bypassed
		} else {
			decision := DecideRoute(graph, from, materials)
			activated, pruned, frozenBypassed = decision.Activated, decision.Pruned, decision.Bypassed
		}
		for _, id := range frozenBypassed {
			bypassed[id] = true
			for _, edge := range graph.ControlEdges {
				if edge.From == id || edge.To == id {
					edgeStates[projectedEdgeKey(edge)] = "bypassed"
				}
			}
		}
		for _, to := range pruned {
			prunedTargets[to] = true
			edgeStates[from+"->"+to] = "pruned"
		}
		for _, to := range activated {
			edgeStates[from+"->"+to] = "active"
			if to == "__end__" {
				projection.EndReached = true
				continue
			}
			activeTargets[to] = true
		}
	}
	activateFrom("__start__")
	for id, attempt := range latest {
		if attempt.Status == "succeeded" {
			activateFrom(id)
		}
	}

	// A pruned direct entry can still be a future step of the selected branch.
	futureTargets := map[string]bool{}
	var visitFuture func(string)
	visitFuture = func(from string) {
		if futureTargets[from] {
			return
		}
		futureTargets[from] = true
		if fact, ok := routes[from]; ok {
			for _, to := range fact.Activated {
				visitFuture(to)
			}
		} else {
			for _, edge := range edgesByFrom[from] {
				visitFuture(edge.To)
			}
		}
	}
	for id := range activeTargets {
		visitFuture(id)
	}

	for id := range graph.Nodes {
		attempt, hasAttempt := latest[id]
		nodeMode := graph.Nodes[id].Mode
		node := NodeProjection{ID: id, Mode: nodeMode, RequiresApproval: nodeMode == "human", Execution: "none", Validity: "effective", Reachability: "unreachable", Readiness: "not_applicable", Branch: "active", Evaluation: Evaluation{Satisfied: true}}
		if stale[id] {
			projection.Stale = append(projection.Stale, id)
			if !hasAttempt {
				node.Validity = "stale"
			}
		}
		if hasAttempt {
			node.Execution = attempt.Status
			switch attempt.Status {
			case "succeeded":
				projection.Past = append(projection.Past, id)
				projection.Rewindable = append(projection.Rewindable, id)
			case "pending", "queued", "claimed", "running", "waiting", "failed", "interrupted", "canceled":
				projection.Current = append(projection.Current, id)
				if attempt.Status == "failed" || attempt.Status == "interrupted" || attempt.Status == "canceled" {
					projection.Retryable = append(projection.Retryable, id)
				}
			}
		}
		if bypassed[id] {
			node.Branch = "bypassed"
			projection.Bypassed = append(projection.Bypassed, id)
		}
		if prunedTargets[id] && !futureTargets[id] {
			node.Branch = "pruned"
			projection.Pruned = append(projection.Pruned, id)
		}
		terminalAttempt := hasAttempt && (attempt.Status == "succeeded" || attempt.Status == "pending" || attempt.Status == "queued" || attempt.Status == "claimed" || attempt.Status == "running" || attempt.Status == "waiting" || attempt.Status == "failed" || attempt.Status == "interrupted" || attempt.Status == "canceled")
		if activeTargets[id] && !terminalAttempt && !bypassed[id] {
			node.Reachability = "reachable"
			node.Evaluation = Evaluate(graph.Nodes[id].Input, materials)
			projection.Reachable = append(projection.Reachable, id)
			if node.Evaluation.Satisfied {
				node.Readiness = "ready"
				projection.Ready = append(projection.Ready, id)
			} else {
				node.Readiness = "blocked"
				projection.Blocked = append(projection.Blocked, id)
			}
		}
		projection.Nodes[id] = node
	}
	for _, edge := range graph.ControlEdges {
		key := projectedEdgeKey(edge)
		state := edgeStates[key]
		if state == "" {
			if staleEdgeStates[key] {
				state = "stale"
			} else {
				state = "inactive"
			}
		}
		when := edge.When
		if when == "" {
			when = edge.Legacy
		}
		projection.Edges = append(projection.Edges, ProjectedEdge{From: edge.From, To: edge.To, State: state, When: when})
	}
	projection.Completed = projection.EndReached && len(projection.Current) == 0 && len(projection.Ready) == 0 && len(projection.Blocked) == 0
	if projection.Completed {
		for _, id := range graph.Runtime.CompletedContinueSteps {
			if node, ok := graph.Nodes[id]; ok && Evaluate(node.Input, materials).Satisfied {
				projection.Continue = append(projection.Continue, id)
			}
		}
	}
	sortProjection(&projection)
	return projection
}

func projectedEdgeKey(edge CompiledEdge) string {
	if edge.ID != "" {
		return edge.ID
	}
	return edge.From + "->" + edge.To
}

func sortProjection(p *Projection) {
	for _, values := range []*[]string{&p.DecidedRoutes, &p.Past, &p.Current, &p.Reachable, &p.Ready, &p.Retryable, &p.Rewindable, &p.Continue, &p.Blocked, &p.Stale, &p.Pruned, &p.Bypassed} {
		sort.Strings(*values)
	}
}
