package workflow

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/localworkspace"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

var workflowTestDBSequence atomic.Uint64

func TestUpdateSessionStatusRetriesSQLiteContentionWithoutDuplicateEvents(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.WorkflowEvent{})
	if db.Dialector.Name() != orm.DriverSQLite {
		t.Skip("SQLite snapshot contention regression")
	}
	for _, id := range []string{"status-update", "other"} {
		if err := db.Create(&orm.WorkflowSession{ID: id, ConversationID: "chat", WorkflowID: "test",
			CreateUserID: "owner", ControllerHost: "lazymind", Status: SessionStatusActive, StateVersion: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	wrote := false
	if err := db.Callback().Query().After("gorm:query").Register("test:session_status_snapshot", func(tx *gorm.DB) {
		if wrote || tx.Statement.Table != "plugin_sessions" || tx.Error != nil {
			return
		}
		wrote = true
		if err := db.Model(&orm.WorkflowSession{}).Where("id = ?", "other").Update("state_version", 2).Error; err != nil {
			t.Fatal(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Callback().Query().Remove("test:session_status_snapshot") })
	eventAttempts := 0
	if err := db.Callback().Create().Before("gorm:create").Register("test:session_status_event_busy", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*orm.WorkflowEvent); ok && event.SessionID == "status-update" {
			eventAttempts++
			if eventAttempts == 1 {
				tx.AddError(errors.New("database is locked (5) (SQLITE_BUSY)"))
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Callback().Create().Remove("test:session_status_event_busy") })
	previous := OnAcademicRuntimeChanged
	var notifications atomic.Int32
	OnAcademicRuntimeChanged = func(_ context.Context, _ *gorm.DB, sessionID string) {
		if sessionID == "status-update" {
			notifications.Add(1)
		}
	}
	t.Cleanup(func() { OnAcademicRuntimeChanged = previous })
	if err := UpdateSessionStatus(t.Context(), db.DB, "status-update", SessionStatusFailed); err != nil {
		t.Fatal(err)
	}
	current, err := GetSession(t.Context(), db.DB, "status-update")
	if err != nil || current.Status != SessionStatusFailed || current.StateVersion != 2 {
		t.Fatalf("session=%+v error=%v", current, err)
	}
	var events int64
	if err := db.Model(&orm.WorkflowEvent{}).Where("session_id = ?", "status-update").Count(&events).Error; err != nil {
		t.Fatal(err)
	}
	if !wrote || eventAttempts < 2 || events != 1 || notifications.Load() != 1 {
		t.Fatalf("wrote=%v event attempts=%d events=%d notifications=%d", wrote, eventAttempts, events, notifications.Load())
	}
}

// newTestDB creates an in-memory SQLite database and auto-migrates all plugin tables.
func newTestDB(t *testing.T) *orm.DB {
	t.Helper()
	models := []any{
		&orm.SubAgentTask{},
		&orm.SubAgentStep{},
		&orm.SubAgentArtifact{},
		&orm.ChatHistory{},
		&orm.TaskCenterTask{},
		&orm.WorkflowResource{},
		&orm.WorkflowRevisionEntry{},
		&orm.WorkflowBlob{},
		&orm.WorkflowSession{},
		&orm.WorkflowSessionStep{},
		&orm.WorkflowApprovalPreference{},
		&orm.WorkflowReviewCheckpoint{},
		&orm.WorkflowSlotRevision{},
		&orm.WorkflowInputBinding{},
		&orm.WorkflowAttemptInputBinding{},
		&orm.WorkflowOutbox{},
		&orm.WorkflowEvent{},
		&orm.WorkflowRouteDecision{},

		&orm.WorkflowSlotOrder{},
		&orm.WorkflowStepIntent{},
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TEST_DB_DRIVER")), orm.DriverPostgres) {
		return orm.MigrateTestDB(t, models...)
	}

	dsn := fmt.Sprintf("file:workflow_test_%d?mode=memory&cache=shared", workflowTestDBSequence.Add(1))
	db, err := orm.Connect(orm.DriverSQLite, dsn)
	if err != nil {
		t.Fatalf("connect sqlite: %v", err)
	}
	sqlDB, err := db.DB.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

// ──────────────────────────────────────────────
// Session CRUD
// ──────────────────────────────────────────────

func TestCreateSession_Basic(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	s, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID:      "ps-1",
		ConversationID: "conv-1",
		WorkflowID:     "image-workflow",
		WorkflowMode:   "auto",
		CurrentStepID:  "analyze_subject",
		CreateUserID:   "user-1",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if s.Status != SessionStatusActive {
		t.Fatalf("expected active, got %s", s.Status)
	}
	if s.WorkflowID != "image-workflow" {
		t.Fatalf("expected image-workflow, got %s", s.WorkflowID)
	}
	if s.WorkflowMode != "auto" {
		t.Fatalf("expected immutable auto mode, got %s", s.WorkflowMode)
	}
}

func TestCreateSession_RejectsSecondActiveSession(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("first session: %v", err)
	}

	// A second active session on the same conversation must be rejected.
	_, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-2", ConversationID: "conv-1", WorkflowID: "image-workflow",
	})
	if err == nil {
		t.Fatal("expected error for duplicate active session, got nil")
	}
}

func TestCreateSession_RequiresDismissalAfterCompletion(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("first session: %v", err)
	}
	if err := UpdateSessionStatus(ctx, db.DB, "ps-1", SessionStatusCompleted); err != nil {
		t.Fatalf("complete session: %v", err)
	}

	// Completion preserves the auditable Session and does not permit replacement.
	_, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-2", ConversationID: "conv-1", WorkflowID: "image-workflow",
	})
	if err == nil {
		t.Fatal("completed but non-dismissed session must block replacement")
	}
	if err := DismissSession(ctx, db.DB, "ps-1"); err != nil {
		t.Fatalf("dismiss completed session: %v", err)
	}
	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-2", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("second session after dismissal: %v", err)
	}
}

func TestGetActiveSession(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	// No session yet.
	got, err := GetActiveSession(ctx, db.DB, "conv-1")
	if err != nil {
		t.Fatalf("GetActiveSession: %v", err)
	}
	if got != nil {
		t.Fatal("expected nil when no active session")
	}

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err = GetActiveSession(ctx, db.DB, "conv-1")
	if err != nil {
		t.Fatalf("GetActiveSession after create: %v", err)
	}
	if got == nil || got.ID != "ps-1" {
		t.Fatalf("expected ps-1, got %v", got)
	}
}

func TestUpdateSessionCurrentStep(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
		CurrentStepID: "analyze_subject",
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := UpdateSessionCurrentStep(ctx, db.DB, "ps-1", "optimize_prompt"); err != nil {
		t.Fatalf("update: %v", err)
	}

	s, err := GetSession(ctx, db.DB, "ps-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if s.CurrentStepID != "optimize_prompt" {
		t.Fatalf("expected optimize_prompt, got %s", s.CurrentStepID)
	}
}

// ──────────────────────────────────────────────
// Session Step CRUD
// ──────────────────────────────────────────────

func TestCreateSessionStep_AttemptIncrement(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	att1, _ := NextAttempt(ctx, db.DB, "ps-1", "optimize_prompt")
	if att1 != 1 {
		t.Fatalf("expected attempt 1, got %d", att1)
	}
	if _, err := CreateSessionStep(ctx, db.DB, "ps-1", "optimize_prompt", "task-1", att1); err != nil {
		t.Fatalf("step 1: %v", err)
	}

	att2, _ := NextAttempt(ctx, db.DB, "ps-1", "optimize_prompt")
	if att2 != 2 {
		t.Fatalf("expected attempt 2 on retry, got %d", att2)
	}
	if _, err := CreateSessionStep(ctx, db.DB, "ps-1", "optimize_prompt", "task-2", att2); err != nil {
		t.Fatalf("step 2: %v", err)
	}
}

func TestUpdateStepStatus(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}
	if _, err := CreateSessionStep(ctx, db.DB, "ps-1", "analyze_subject", "task-a", 1); err != nil {
		t.Fatalf("step: %v", err)
	}

	if err := UpdateStepStatus(ctx, db.DB, "task-a", StepStatusRunning); err != nil {
		t.Fatalf("update running: %v", err)
	}
	step, _ := GetStepByTaskID(ctx, db.DB, "task-a")
	if step.Status != StepStatusRunning {
		t.Fatalf("expected running, got %s", step.Status)
	}

	if err := UpdateStepStatus(ctx, db.DB, "task-a", StepStatusSucceeded); err != nil {
		t.Fatalf("update succeeded: %v", err)
	}
	step, _ = GetStepByTaskID(ctx, db.DB, "task-a")
	if step.Status != StepStatusSucceeded {
		t.Fatalf("expected succeeded, got %s", step.Status)
	}
	if err := UpdateStepStatus(ctx, db.DB, "task-a", StepStatusRunning); err != nil {
		t.Fatalf("late running status: %v", err)
	}
	step, _ = GetStepByTaskID(ctx, db.DB, "task-a")
	if step.Status != StepStatusSucceeded {
		t.Fatalf("late start revived terminal step: %s", step.Status)
	}
}

func TestGetLatestStep_ReturnsHighestAttempt(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	for i, taskID := range []string{"t-1", "t-2", "t-3"} {
		if _, err := CreateSessionStep(ctx, db.DB, "ps-1", "generate_image", taskID, i+1); err != nil {
			t.Fatalf("step %d: %v", i+1, err)
		}
	}

	step, err := GetLatestStep(ctx, db.DB, "ps-1", "generate_image")
	if err != nil {
		t.Fatalf("GetLatestStep: %v", err)
	}
	if step == nil || step.Attempt != 3 {
		t.Fatalf("expected attempt 3, got %v", step)
	}
}

func TestListSteps_OrderedByCreation(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	stepIDs := []string{"analyze_subject", "optimize_prompt", "generate_image", "enhance_image"}
	for i, sid := range stepIDs {
		if _, err := CreateSessionStep(ctx, db.DB, "ps-1", sid, "task-"+sid, i+1); err != nil {
			t.Fatalf("step %s: %v", sid, err)
		}
	}

	steps, err := ListSteps(ctx, db.DB, "ps-1")
	if err != nil {
		t.Fatalf("ListSteps: %v", err)
	}
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(steps))
	}
	for i, s := range steps {
		if s.StepID != stepIDs[i] {
			t.Fatalf("step[%d]: expected %s, got %s", i, stepIDs[i], s.StepID)
		}
	}
}

// ──────────────────────────────────────────────
// Slot Revisions
// ──────────────────────────────────────────────

func TestWriteSlotRevision_Single_DeselectsPrevious(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	// Write revision 1.
	r1, err := WriteSlotRevision(ctx, db.DB, "ps-1", "prompt_used", "optimized_prompt", "optimize_prompt", 1, "single", nil)
	if err != nil {
		t.Fatalf("rev1: %v", err)
	}
	if !r1.Selected || r1.Revision != 1 {
		t.Fatalf("rev1: expected selected=true revision=1, got %+v", r1)
	}

	// Write revision 2 (re-run of optimize_prompt).
	r2, err := WriteSlotRevision(ctx, db.DB, "ps-1", "prompt_used", "optimized_prompt", "optimize_prompt", 2, "single", nil)
	if err != nil {
		t.Fatalf("rev2: %v", err)
	}
	if !r2.Selected || r2.Revision != 2 {
		t.Fatalf("rev2: expected selected=true revision=2, got %+v", r2)
	}

	// Revision 1 must now be deselected.
	selected, _ := LoadSelectedSlots(ctx, db.DB, "ps-1")
	if len(selected) != 1 {
		t.Fatalf("expected 1 selected slot, got %d", len(selected))
	}
	if selected[0].Revision != 2 {
		t.Fatalf("expected latest revision selected, got revision %d", selected[0].Revision)
	}
}

func TestWriteSlotRevision_List_AppendsAll(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	// Three enhance runs — each appends to the list.
	for i := 1; i <= 3; i++ {
		created, err := WriteSlotRevision(ctx, db.DB,
			"ps-1", "enhanced_image_output", "enhanced_image_url",
			"enhance_image", i, "list", nil)
		if err != nil {
			t.Fatalf("rev %d: %v", i, err)
		}
		if created.ListIndex == nil || *created.ListIndex != i-1 {
			t.Fatalf("append %d returned list_index=%v, want %d", i, created.ListIndex, i-1)
		}
	}

	selected, err := LoadSelectedSlots(ctx, db.DB, "ps-1")
	if err != nil {
		t.Fatalf("LoadSelectedSlots: %v", err)
	}
	if len(selected) != 3 {
		t.Fatalf("expected 3 list entries, got %d", len(selected))
	}
	for i, s := range selected {
		if s.ListIndex == nil || *s.ListIndex != i {
			t.Fatalf("entry %d: expected list_index=%d, got %v", i, i, s.ListIndex)
		}
		if !s.Selected {
			t.Fatalf("entry %d: expected selected=true", i)
		}
	}
}

func TestWriteSlotRevision_SingleAndList_Coexist(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-1", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	// Write a single-cardinality slot (prompt).
	if _, err := WriteSlotRevision(ctx, db.DB,
		"ps-1", "prompt_used", "optimized_prompt", "optimize_prompt", 1, "single", nil); err != nil {
		t.Fatalf("single slot: %v", err)
	}

	// Write two list-cardinality slots (enhanced images).
	for i := 1; i <= 2; i++ {
		if _, err := WriteSlotRevision(ctx, db.DB,
			"ps-1", "enhanced_image_output", "enhanced_image_url",
			"enhance_image", i, "list", nil); err != nil {
			t.Fatalf("list slot %d: %v", i, err)
		}
	}

	selected, _ := LoadSelectedSlots(ctx, db.DB, "ps-1")
	// 1 single + 2 list = 3 selected rows.
	if len(selected) != 3 {
		t.Fatalf("expected 3 total selected rows, got %d", len(selected))
	}
}

func TestWriteSlotRevision_PartialRetry_ReplacesTargetIndex(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-partial", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	// Write three items (index 0, 1, 2) via normal append.
	for i := 1; i <= 3; i++ {
		if _, err := WriteSlotRevision(ctx, db.DB,
			"ps-partial", "image_gallery", "material_image",
			"collect_materials", i, "list", nil); err != nil {
			t.Fatalf("initial append %d: %v", i, err)
		}
	}

	// Partial retry: replace only index 1.
	idx := 1
	r, err := WriteSlotRevision(ctx, db.DB,
		"ps-partial", "image_gallery", "material_image",
		"collect_materials", 4, "list", &idx)
	if err != nil {
		t.Fatalf("partial retry: %v", err)
	}
	if r.ListIndex == nil || *r.ListIndex != 1 {
		t.Fatalf("expected list_index=1, got %v", r.ListIndex)
	}
	if !r.Selected {
		t.Fatal("new revision must be selected=true")
	}

	// After partial retry: indices 0 and 2 still selected; index 1 has a new selected row.
	selected, err := LoadSelectedSlots(ctx, db.DB, "ps-partial")
	if err != nil {
		t.Fatalf("LoadSelectedSlots: %v", err)
	}
	// We expect 3 selected rows: index 0, index 1 (new), index 2.
	if len(selected) != 3 {
		t.Fatalf("expected 3 selected rows after partial retry, got %d", len(selected))
	}
	// The selected row for index 1 must be the new one. List item revision
	// counters are scoped to (slot_id, list_index), so this is v2 for index 1.
	var idx1Rev int
	for _, s := range selected {
		if s.ListIndex != nil && *s.ListIndex == 1 {
			idx1Rev = s.Revision
		}
	}
	if idx1Rev != 2 {
		t.Fatalf("expected index-1 revision to be 2 (new), got %d", idx1Rev)
	}
}

// ──────────────────────────────────────────────
// LoadSelectedSlots — empty session
// ──────────────────────────────────────────────

func TestLoadSelectedSlots_EmptySession(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-empty", ConversationID: "conv-1", WorkflowID: "image-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}

	slots, err := LoadSelectedSlots(ctx, db.DB, "ps-empty")
	if err != nil {
		t.Fatalf("LoadSelectedSlots: %v", err)
	}
	if len(slots) != 0 {
		t.Fatalf("expected empty, got %d rows", len(slots))
	}
}

func TestLoadDisplaySlots_IncludesLatestRevisionPerStep(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	if _, err := CreateSession(ctx, db.DB, CreateSessionInput{
		SessionID: "ps-display", ConversationID: "conv-1", WorkflowID: "writer-workflow",
	}); err != nil {
		t.Fatalf("session: %v", err)
	}
	for _, step := range []struct {
		id      string
		attempt int
		taskID  string
	}{
		{id: "build_context", attempt: 1, taskID: "task-build"},
		{id: "generate_outline", attempt: 1, taskID: "task-outline-1"},
		{id: "generate_outline", attempt: 2, taskID: "task-outline-2"},
		{id: "generate_draft", attempt: 1, taskID: "task-draft"},
	} {
		if _, err := CreateSessionStep(ctx, db.DB, "ps-display", step.id, step.taskID, step.attempt); err != nil {
			t.Fatalf("step %s/%d: %v", step.id, step.attempt, err)
		}
	}

	writes := []struct {
		stepID  string
		attempt int
	}{
		{stepID: "build_context", attempt: 1},
		{stepID: "generate_outline", attempt: 1},
		{stepID: "generate_outline", attempt: 2},
		{stepID: "generate_draft", attempt: 1},
	}
	for _, write := range writes {
		if _, err := WriteSlotRevision(ctx, db.DB,
			"ps-display", "writing_context_slot", "writing_context",
			write.stepID, write.attempt, "single", nil); err != nil {
			t.Fatalf("write %s/%d: %v", write.stepID, write.attempt, err)
		}
	}

	selected, err := LoadSelectedSlots(ctx, db.DB, "ps-display")
	if err != nil {
		t.Fatalf("LoadSelectedSlots: %v", err)
	}
	if len(selected) != 1 {
		t.Fatalf("expected 1 selected row, got %d", len(selected))
	}
	if selected[0].StepID != "generate_draft" {
		t.Fatalf("expected generate_draft selected, got %s", selected[0].StepID)
	}

	display, err := LoadDisplaySlots(ctx, db.DB, "ps-display")
	if err != nil {
		t.Fatalf("LoadDisplaySlots: %v", err)
	}
	byStep := map[string]orm.WorkflowSlotRevision{}
	for _, row := range display {
		if row.SlotID == "writing_context_slot" {
			byStep[row.StepID] = row
		}
	}
	for _, stepID := range []string{"build_context", "generate_outline", "generate_draft"} {
		if _, ok := byStep[stepID]; !ok {
			t.Fatalf("expected display row for %s, got %#v", stepID, byStep)
		}
	}
	if byStep["generate_outline"].Attempt != 2 {
		t.Fatalf("expected latest generate_outline attempt 2, got %d", byStep["generate_outline"].Attempt)
	}
	if !byStep["generate_draft"].Selected {
		t.Fatalf("expected selected row to stay selected")
	}
	if byStep["build_context"].Selected || byStep["generate_outline"].Selected {
		t.Fatalf("expected historical display rows to remain unselected")
	}

	outlineRev := byStep["generate_outline"].Revision
	if _, err := RollbackSlotRevision(ctx, db.DB,
		"ps-display", "writing_context_slot", nil, outlineRev, "test"); err != nil {
		t.Fatalf("rollback generate_outline: %v", err)
	}
	display, err = LoadDisplaySlots(ctx, db.DB, "ps-display")
	if err != nil {
		t.Fatalf("LoadDisplaySlots after rollback: %v", err)
	}
	outlineRows := 0
	for _, row := range display {
		if row.SlotID == "writing_context_slot" && row.StepID == "generate_outline" {
			outlineRows++
			if !row.Selected {
				t.Fatalf("expected rolled-back generate_outline row to be selected")
			}
		}
	}
	if outlineRows != 1 {
		t.Fatalf("expected one generate_outline display row after rollback, got %d", outlineRows)
	}
}

func TestDismissSessionWaitsForWorkspaceCommitLock(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.SubAgentTask{}, &orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.WorkflowApprovalPreference{})
	if err := db.Create(&orm.Conversation{ID: "lock-conversation", BaseModel: orm.BaseModel{CreateUserID: "owner"}}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSession(t.Context(), db.DB, CreateSessionInput{SessionID: "lock-session", ConversationID: "lock-conversation", WorkflowID: "workflow", CreateUserID: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSessionStep(t.Context(), db.DB, "lock-session", "step", "", 1); err != nil {
		t.Fatal(err)
	}
	var step orm.WorkflowSessionStep
	if err := db.Where("session_id = ?", "lock-session").First(&step).Error; err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	committed, dismissed := make(chan error, 1), make(chan error, 1)
	go func() {
		committed <- db.Transaction(func(tx *gorm.DB) error {
			if err := localworkspace.LockOperationRun(tx, localworkspace.OperationRequest{ConversationID: "lock-conversation", AttemptID: step.ID}); err != nil {
				return err
			}
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("workspace commit did not acquire lock")
	}
	go func() { dismissed <- DismissSession(t.Context(), db.DB, "lock-session") }()
	select {
	case err := <-dismissed:
		close(release)
		t.Fatalf("dismiss bypassed commit lock: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-dismissed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("dismiss/commit lock order deadlocked")
	}
	var session orm.WorkflowSession
	if err := db.Where("id = ?", "lock-session").First(&session).Error; err != nil || !session.Dismissed {
		t.Fatalf("session=%+v err=%v", session, err)
	}
}

func TestDelayedWaitingCannotOverwriteCompletedOrInflightSession(t *testing.T) {
	for _, state := range []string{"completed", "failed", "queued", "claimed", "running"} {
		t.Run(state, func(t *testing.T) {
			db := newTestDB(t)
			ctx := context.Background()
			session, err := CreateSession(ctx, db.DB, CreateSessionInput{SessionID: "guard", ConversationID: "c", WorkflowID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			want := state
			if state == "queued" || state == "claimed" || state == "running" {
				want = "active"
				step, err := CreateSessionStep(ctx, db.DB, session.ID, "edit", "task", 1)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Model(step).Update("status", state).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Model(session).Updates(map[string]any{"status": want, "state_version": 8}).Error; err != nil {
				t.Fatal(err)
			}
			if err := UpdateSessionStatus(ctx, db.DB, session.ID, SessionStatusWaiting); err != nil {
				t.Fatal(err)
			}
			got, err := GetSession(ctx, db.DB, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != want || got.StateVersion != 8 {
				t.Fatalf("late pause changed state: %+v", got)
			}
		})
	}
}

func TestSessionStatusAndEventCommitTogether(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	session, err := CreateSession(ctx, db.DB, CreateSessionInput{SessionID: "state-event", ConversationID: "c", WorkflowID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if err := UpdateSessionStatus(ctx, db.DB, session.ID, SessionStatusCompleted); err != nil {
		t.Fatal(err)
	}
	var event orm.WorkflowEvent
	if err := db.Where("session_id = ?", session.ID).First(&event).Error; err != nil {
		t.Fatal(err)
	}
	got, _ := GetSession(ctx, db.DB, session.ID)
	if event.StateVersion != got.StateVersion || !strings.Contains(string(event.PayloadJSON), `"completed"`) {
		t.Fatalf("state/event mismatch: %+v %+v", got, event)
	}
}
