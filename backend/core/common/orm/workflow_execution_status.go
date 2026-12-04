package orm

import (
	"gorm.io/gorm"
	"lazymind/core/common/executionstatus"
)

// Old snapshots and installed databases can still contain the former spelling.
// Normalize on loading rather than rewriting historical records or receipts.
func (step *WorkflowSessionStep) AfterFind(_ *gorm.DB) error {
	step.Status = executionstatus.Normalize(step.Status)
	return nil
}

func (step *WorkflowSessionStep) BeforeSave(_ *gorm.DB) error {
	step.Status = executionstatus.Normalize(step.Status)
	return nil
}
