package workflow

import (
	"errors"

	"lazymind/core/common/orm"
)

// Deferral is not exhaustion: ordinary execution and the reserved final repair
// pool remain available. Never persist it as a run-wide stop reason.
var errAdaptiveRepairDeferred = errors.New("过程修复额度已用完，保留预算用于最终交付修复")

func adaptiveFinalRepairPhase(s orm.WorkflowSession, run orm.WorkflowAdaptiveRun) bool {
	// A final repair can temporarily reopen the graph. It stays in the final
	// pool even while its dependencies are executing again.
	return s.Status == SessionStatusCompleted || run.FinalEvaluations > 0
}

func adaptiveProcessRepairLimits(run orm.WorkflowAdaptiveRun) (int, int) {
	reserved := min(2, run.AdjustmentLimit)
	process := max(0, run.AdjustmentLimit-reserved)
	executions := 0
	if run.AdjustmentLimit > 0 {
		executions = run.ExecutionLimit * process / run.AdjustmentLimit
	}
	return process, executions
}

// The planner and admission checks use the same phase-specific allowance.
// Historical process limits are deliberately absent from the planner contract.
type adaptiveRepairAllowance struct {
	FinalPhase                       bool `json:"finalPhase"`
	AdjustmentsRemaining             int  `json:"adjustmentsRemaining"`
	RevisionOnlyAdjustmentsRemaining int  `json:"revisionOnlyAdjustmentsRemaining"`
	ExtraExecutionsRemaining         int  `json:"extraExecutionsRemaining"`
	FinalEvaluationsRemaining        int  `json:"finalEvaluationsRemaining"`
}

func adaptiveAvailableRepairs(s orm.WorkflowSession, run orm.WorkflowAdaptiveRun) adaptiveRepairAllowance {
	final := adaptiveFinalRepairPhase(s, run)
	adjustments, executions := run.AdjustmentLimit, run.ExecutionLimit
	revisionOnly := adjustments
	if !final {
		adjustments, executions = adaptiveProcessRepairLimits(run)
		revisionOnly = max(adjustments, run.AdjustmentLimit-1)
	}
	return adaptiveRepairAllowance{FinalPhase: final,
		AdjustmentsRemaining:             max(0, adjustments-run.Adjustments),
		RevisionOnlyAdjustmentsRemaining: max(0, revisionOnly-run.Adjustments),
		ExtraExecutionsRemaining:         max(0, executions-run.ExtraExecutions),
		FinalEvaluationsRemaining:        max(0, run.FinalEvaluationLimit-run.FinalEvaluations)}
}
