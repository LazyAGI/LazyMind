package orm

import "time"

// WorkflowConversationVersion separates the editable package from the immutable
// revision pinned by execution. Publishing never changes that execution snapshot.
type WorkflowConversationVersion struct {
	// A manually published snapshot records the exact editor save that produced it.
	SourceVersionID     string    `gorm:"type:varchar(36);not null;default:''" json:"sourceVersionId,omitempty"`
	SourceEditVersion   int64     `gorm:"not null;default:0" json:"-"`
	Selection           string    `gorm:"type:varchar(16);not null;default:'adopted'" json:"selection"`
	TrialJSON           string    `gorm:"type:text;not null;default:'{}'" json:"-"`
	ComparisonJSON      string    `gorm:"type:text;not null;default:'{}'" json:"-"`
	ID                  string    `gorm:"primaryKey;type:varchar(36)" json:"id"`
	SessionID           string    `gorm:"type:varchar(36);not null;uniqueIndex:uk_workflow_conversation_version,priority:1" json:"-"`
	Ordinal             int       `gorm:"not null;uniqueIndex:uk_workflow_conversation_version,priority:2" json:"-"`
	DisplayVersion      string    `gorm:"type:varchar(64);not null" json:"displayVersion"`
	BaseResourceID      string    `gorm:"type:varchar(36);not null" json:"-"`
	RevisionID          string    `gorm:"type:varchar(36);not null" json:"revisionId"`
	FilesJSON           string    `gorm:"type:text;not null" json:"-"`
	Summary             string    `gorm:"type:text;not null" json:"summary"`
	ChangesJSON         string    `gorm:"type:text;not null" json:"-"`
	Question            string    `gorm:"type:text;not null;default:''" json:"question,omitempty"`
	QuestionStepID      string    `gorm:"type:varchar(64);not null;default:''" json:"questionStepId,omitempty"`
	Answer              string    `gorm:"type:text;not null;default:''" json:"answer,omitempty"`
	Outcome             string    `gorm:"type:varchar(16);not null" json:"outcome"`
	EditVersion         int64     `gorm:"not null;default:1" json:"editVersion"`
	HasUnvalidatedEdits bool      `gorm:"not null;default:false" json:"hasUnvalidatedEdits"`
	PublishedVersion    string    `gorm:"type:varchar(64);not null;default:''" json:"publishedVersion,omitempty"`
	PublishedRevisionID string    `gorm:"type:varchar(36);not null;default:''" json:"publishedRevisionId,omitempty"`
	CreatedAt           time.Time `gorm:"not null" json:"createdAt"`
	UpdatedAt           time.Time `gorm:"not null" json:"updatedAt"`
}

func (WorkflowConversationVersion) TableName() string { return "workflow_conversation_versions" }

// WorkflowAdaptiveRun is a durable, session-wide allowance. Toggling adaptive
// mode, editing a version or restarting Core never replenishes it. Explicit user
// recovery adds separate one-shot execution grants and a final assessment.
type WorkflowAdaptiveRun struct {
	RequirementsJSON      string    `gorm:"type:text;not null;default:'[]'" json:"-"`
	Comparisons           int       `gorm:"not null;default:0" json:"comparisons"`
	UserRecoveries        int       `gorm:"not null;default:0" json:"userRecoveries"`
	UserRecoveryStepsJSON string    `gorm:"type:text;not null;default:'{}'" json:"-"`
	StepEvaluationLimit   int       `gorm:"not null;default:0" json:"stepEvaluationLimit"`
	ReassessmentLimit     int       `gorm:"not null;default:0" json:"reassessmentLimit"`
	FinalEvaluationLimit  int       `gorm:"not null;default:0" json:"finalEvaluationLimit"`
	StepEvaluations       int       `gorm:"not null;default:0" json:"stepEvaluations"`
	Reassessments         int       `gorm:"not null;default:0" json:"reassessments"`
	FinalEvaluations      int       `gorm:"not null;default:0" json:"finalEvaluations"`
	ReservedStepsJSON     string    `gorm:"type:text;not null;default:'{}'" json:"-"`
	SessionID             string    `gorm:"primaryKey;type:varchar(36)" json:"-"`
	CriteriaJSON          string    `gorm:"type:text;not null" json:"-"`
	EvaluationLimit       int       `gorm:"not null" json:"evaluationLimit"`
	AdjustmentLimit       int       `gorm:"not null" json:"adjustmentLimit"`
	ExecutionLimit        int       `gorm:"not null" json:"executionLimit"`
	AddedNodeLimit        int       `gorm:"not null" json:"addedNodeLimit"`
	Evaluations           int       `gorm:"not null" json:"evaluations"`
	Adjustments           int       `gorm:"not null" json:"adjustments"`
	ExtraExecutions       int       `gorm:"not null" json:"extraExecutions"`
	AddedNodes            int       `gorm:"not null" json:"addedNodes"`
	NoImprovementLimit    int       `gorm:"not null" json:"noImprovementLimit"`
	NoImprovement         int       `gorm:"not null" json:"noImprovement"`
	StopReason            string    `gorm:"type:varchar(64);not null" json:"stopReason"`
	Result                string    `gorm:"type:varchar(16);not null" json:"result"`
	Acceptance            string    `gorm:"type:varchar(32);not null" json:"acceptance"`
	BestAssessmentID      string    `gorm:"type:varchar(36);not null" json:"bestAssessmentId"`
	LastAssessmentID      string    `gorm:"type:varchar(36);not null" json:"lastAssessmentId"`
	CreatedAt             time.Time `gorm:"not null" json:"createdAt"`
	UpdatedAt             time.Time `gorm:"not null" json:"updatedAt"`
}

func (WorkflowAdaptiveRun) TableName() string { return "workflow_adaptive_runs" }

// An assessment owns a frozen, coherent material snapshot; it never reselects
// historical revisions into the current execution graph.
type WorkflowAdaptiveAssessment struct {
	ClaimStateVersion int64      `gorm:"not null;default:0" json:"-"`
	BoundaryTaskID    string     `gorm:"type:varchar(64);not null;default:''" json:"-"`
	LeaseExpiresAt    *time.Time `gorm:"index:idx_adaptive_assessment_lease,priority:2" json:"-"`
	FeedbackJSON      string     `gorm:"type:text;not null;default:'{}'" json:"-"`
	ID                string     `gorm:"primaryKey;type:varchar(36)" json:"id"`
	SessionID         string     `gorm:"type:varchar(36);not null;uniqueIndex:uk_adaptive_assessment_task,priority:1" json:"-"`
	TaskID            string     `gorm:"type:varchar(64);not null;uniqueIndex:uk_adaptive_assessment_task,priority:2" json:"-"`
	VersionID         string     `gorm:"type:varchar(36);not null" json:"versionId"`
	RevisionID        string     `gorm:"type:varchar(36);not null" json:"revisionId"`
	Scope             string     `gorm:"type:varchar(64);not null" json:"scope"`
	Phase             string     `gorm:"type:varchar(16);not null;index:idx_adaptive_assessment_lease,priority:1" json:"phase"`
	Verdict           string     `gorm:"type:varchar(32);not null" json:"verdict"`
	Summary           string     `gorm:"type:text;not null" json:"summary"`
	ChecksJSON        string     `gorm:"type:text;not null" json:"-"`
	ArtifactsJSON     string     `gorm:"type:text;not null" json:"-"`
	Met               int        `gorm:"not null" json:"met"`
	Total             int        `gorm:"not null" json:"total"`
	Complete          bool       `gorm:"not null" json:"complete"`
	CreatedAt         time.Time  `gorm:"not null" json:"createdAt"`
}

func (WorkflowAdaptiveAssessment) TableName() string { return "workflow_adaptive_assessments" }
