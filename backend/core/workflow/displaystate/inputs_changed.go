package displaystate

import (
	"encoding/json"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
	"lazymind/core/workflow/graphsnapshot"
)

// Historical stale attempts are not a reason to wait after replacement succeeds,
// nor when the affected branch is no longer reachable. Use the current graph.
func editedInputsView(db *gorm.DB, session orm.WorkflowSession, attempts, current []orm.WorkflowSessionStep) (View, error) {
	if session.WorkflowRevisionID == "" {
		return View{}, nil
	}
	stale := map[string]bool{}
	for _, step := range attempts {
		if step.Validity == "stale" {
			stale[step.StepID] = true
		}
	}
	for _, step := range current {
		if step.Status != "succeeded" {
			return View{}, nil
		}
		delete(stale, step.StepID)
	}
	if len(stale) == 0 {
		return View{}, nil
	}
	var revision orm.WorkflowRevision
	if err := db.Where("id = ?", session.WorkflowRevisionID).First(&revision).Error; err != nil {
		return View{}, err
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		return View{}, err
	}
	reachableCandidate := false
	for _, edge := range graph.ControlEdges {
		reachableCandidate = reachableCandidate || stale[edge.To]
	}
	if !reachableCandidate {
		return View{}, nil
	}
	snapshot, err := graphsnapshot.Load(db, session, &graph)
	if err != nil {
		return View{}, err
	}
	projection := graphengine.Project(&graph, snapshot)
	for id := range stale {
		node := projection.Nodes[id]
		if node.Validity == "stale" && node.Reachability == "reachable" {
			view := View{Status: "waiting", Reason: "inputs_changed"}
			if len(projection.Ready) == 0 {
				return view, nil
			}
			// Match the panel: only the first ready step's invalidated
			// successful result can be regenerated. A failed attempt or
			// unrelated stale downstream step is not an existing result.
			next := projection.Ready[0]
			view.UserNotice = "输入已更新，请在工作流面板点击“继续”，或回复“继续”。"
			for _, attempt := range attempts {
				if attempt.StepID == next && projection.Nodes[next].Validity == "stale" &&
					attempt.Validity == "stale" && attempt.Status == "succeeded" {
					view.UserNotice = "输入已更新，请在工作流面板点击“重新生成”，或回复“重新生成”。"
					break
				}
			}
			return view, nil
		}
	}
	return View{}, nil
}
