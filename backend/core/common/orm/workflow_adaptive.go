package orm

import "time"

// WorkflowConversationVersion separates the editable package from the immutable
// revision pinned by execution. Publishing never changes that execution snapshot.
type WorkflowConversationVersion struct {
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
