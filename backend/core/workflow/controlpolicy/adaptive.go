package controlpolicy

// AdaptiveExecutionBudget is shared by admission previews and transactional
// execution reservations. A step's retry allowance cannot reopen a finished run.
type AdaptiveExecutionBudget struct {
	Result          string
	StopReason      string
	ExtraExecutions int
	ExecutionLimit  int
}

func (b AdaptiveExecutionBudget) BlockReason(extra, unreserved, remainingReservations int) string {
	if b.Result != "running" {
		return "finished"
	}
	if unreserved > 0 && b.StopReason != "" {
		return b.StopReason
	}
	if extra > 0 && b.ExtraExecutions+extra+remainingReservations > b.ExecutionLimit {
		return "execution_budget"
	}
	return ""
}
