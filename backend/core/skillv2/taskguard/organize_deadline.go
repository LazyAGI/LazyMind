package taskguard

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common/orm"
)

// StagedOrganizeOwner identifies read-only workers that publish proposals in
// the result transaction. Older workers may need cancellation rollback.
const StagedOrganizeOwner = "skill-organize-staged"

func ReconcileExpiredSkillOrganize(ctx context.Context, db *gorm.DB, userID string) error {
	if !db.Migrator().HasTable(&orm.ResourceUpdateTask{}) || !db.Migrator().HasTable(&orm.SkillReviewStats{}) {
		return nil
	}
	now := time.Now().UTC()
	query := db.WithContext(ctx).Where("user_id = ? AND task_type = ? AND status = ? AND locked_by = ? AND locked_until <= ?",
		userID, orm.ResourceUpdateTaskTypeOrganizeSkill, orm.ResourceUpdateTaskStatusRunning, StagedOrganizeOwner, now)
	var task orm.ResourceUpdateTask
	if err := query.Take(&task).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	requestID := strings.TrimPrefix(task.TriggerID, "skill_organize:"+userID+":")
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		update := tx.Model(&orm.ResourceUpdateTask{}).
			Where("id = ? AND status = ? AND locked_by = ? AND locked_until <= ?",
				task.ID, orm.ResourceUpdateTaskStatusRunning, StagedOrganizeOwner, now).
			Updates(map[string]any{
				"status": orm.ResourceUpdateTaskStatusFailed, "error_code": "skill_organize_worker_timeout",
				"error_message": "Skill organize exceeded its execution deadline.",
				"finished_at":   now, "updated_at": now, "locked_by": "", "locked_until": nil,
			})
		if update.Error != nil || update.RowsAffected == 0 {
			return update.Error
		}
		return tx.Model(&orm.SkillReviewStats{}).Where("userid = ? AND requestid = ?", userID, requestID).
			Scopes(orm.SkillReviewStatsActiveScope).UpdateColumn("status", orm.SkillReviewStatsStatusFailed).Error
	})
}
