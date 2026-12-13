package chat

import (
	"lazymind/core/common/orm"
	"testing"
)

func TestCompletedWorkflowSameTaskContinuationPreservesRequestTarget(t *testing.T) {
	s := &orm.WorkflowSession{ID: "old", Status: "completed", WorkflowRef: "builtin:writer-workflow"}
	s.CreateUserID = "owner"
	for _, q := range []string{"继续", "继续完成上一轮的同一任务，保持原始数据、约束和目标，使用已有工作流状态和有效产物继续，保留独立复核。",
		"继续完成这份 PRD 的修订和核验，只处理当前需求文档，不进入其他产品阶段。",
		"请接着核验当前报告，保留此前的范围。", "继续修订这个方案"} {
		if !workflowExplicitTaskContinuation(s, map[string]any{}, q, "owner", []string{s.WorkflowRef}) {
			t.Fatalf("lost existing task: %s", q)
		}
	}
	for _, q := range []string{"再写一篇新的报告", "继续写一个新任务", "解释继续这个词", "上一轮不错，接下来创建另一个workflow",
		"不要继续完成这份报告", "继续创建一个新方案", "这次不继续执行当前任务"} {
		if workflowExplicitTaskContinuation(s, nil, q, "owner", nil) {
			t.Fatalf("captured unrelated task: %s", q)
		}
	}
	if workflowExplicitTaskContinuation(s, nil, "继续", "other", nil) {
		t.Fatal("cross-owner binding")
	}
	if workflowExplicitTaskContinuation(s, nil, "继续", "owner", []string{"builtin:ppt-workflow"}) {
		t.Fatal("ignored explicit workflow selection")
	}
	if workflowExplicitTaskContinuation(s, map[string]any{"workflow_context": map[string]any{"session_id": "another"}}, "继续", "owner", nil) {
		t.Fatal("overrode explicit panel target")
	}
	if workflowSessionAvailableForRequest(s, nil) {
		t.Fatal("ordinary completed-session binding changed")
	}
	s.Dismissed = true
	if workflowExplicitTaskContinuation(s, nil, "继续", "owner", nil) {
		t.Fatal("revived dismissed task")
	}
}
