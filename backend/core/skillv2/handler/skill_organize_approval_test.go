package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	skillservice "lazymind/core/skillv2/service"
	"lazymind/core/skillv2/testutil"
)

func TestSkillOrganizeApprovalWaitsUntilTaskFinishesAndAppliesMergeAtomically(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	summary := organizeApprovalSummary(t)
	task := seedOrganizeReservation(t, db, "org_merge", []string{"skill1", "skill2", "skill3"}, summary, orm.ResourceUpdateTaskStatusRunning)
	withHandlerDB(t, db)

	if tasks := listOrganizeApprovalTasks(t); len(tasks) != 0 {
		t.Fatalf("running task exposed approvals: %#v", tasks)
	}
	rec := postOrganizeApprovals(t, "org_merge", []string{"0"}, "accept")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s, want approval to stay closed while the task is running", rec.Code, rec.Body.String())
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")

	if err := db.Model(&orm.ResourceUpdateTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": orm.ResourceUpdateTaskStatusDone, "locked_by": "", "locked_until": nil, "finished_at": time.Now().UTC(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	tasks := listOrganizeApprovalTasks(t)
	if len(tasks) != 1 {
		t.Fatalf("tasks=%#v, want the completed organize task", tasks)
	}
	items, _ := tasks[0]["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items=%#v, want merge and refactor grouped under one task", items)
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")
	assertSkillUntouched(t, db, "skill3", "论文精读-skill3", "rev3")

	rec = postOrganizeApprovals(t, "org_merge", []string{"0"}, "accept")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"accepted"`) {
		t.Fatalf("accept status=%d body=%s", rec.Code, rec.Body.String())
	}
	var merged testutil.SkillRow
	if err := db.Where("id = ?", "skill1").Take(&merged).Error; err != nil {
		t.Fatal(err)
	}
	if merged.SkillName != "论文精读合订" || merged.Description != "合并后的论文技能" || merged.Field != "writing" || merged.DeletedAt != nil {
		t.Fatalf("merged skill=%#v", merged)
	}
	var removed testutil.SkillRow
	if err := db.Where("id = ?", "skill2").Take(&removed).Error; err != nil {
		t.Fatal(err)
	}
	if removed.DeletedAt == nil {
		t.Fatal("merge accept left the source skill in place")
	}
	assertSkillUntouched(t, db, "skill3", "论文精读-skill3", "rev3")

	rec = postOrganizeApprovals(t, "org_merge", []string{"1"}, "reject")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"rejected"`) {
		t.Fatalf("reject status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertSkillUntouched(t, db, "skill3", "论文精读-skill3", "rev3")
	tasks = listOrganizeApprovalTasks(t)
	if len(tasks) != 1 {
		t.Fatalf("accepted merge should stay available to revoke: %#v", tasks)
	}
	items, _ = tasks[0]["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items=%#v, want only the accepted merge", items)
	}
}

func TestSkillOrganizeRejectLeavesOfficialSkillsUntouched(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	seedOrganizeReservation(t, db, "org_reject", []string{"skill1", "skill2", "skill3"}, organizeApprovalSummary(t), orm.ResourceUpdateTaskStatusDone)
	withHandlerDB(t, db)

	rec := postOrganizeApprovals(t, "org_reject", []string{"0", "1"}, "reject")
	if rec.Code != http.StatusOK {
		t.Fatalf("reject status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")
	assertSkillUntouched(t, db, "skill3", "论文精读-skill3", "rev3")
	if tasks := listOrganizeApprovalTasks(t); len(tasks) != 0 {
		t.Fatalf("rejected items remained visible: %#v", tasks)
	}
}

func TestSkillOrganizeMergeConflictDoesNotDeleteSources(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	if err := db.Model(&testutil.SkillRow{}).Where("id = ?", "skill3").Update("skill_name", "论文精读合订").Error; err != nil {
		t.Fatal(err)
	}
	seedOrganizeReservation(t, db, "org_conflict", []string{"skill1", "skill2", "skill3"}, organizeApprovalSummary(t), orm.ResourceUpdateTaskStatusDone)
	withHandlerDB(t, db)

	rec := postOrganizeApprovals(t, "org_conflict", []string{"0"}, "accept")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"failed"`) {
		t.Fatalf("conflict status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")
}

func TestFailedOrganizeResultIsNotDelivered(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	seedOrganizeReservation(t, db, "org_failed", []string{"skill1", "skill2", "skill3"}, organizeApprovalSummary(t), orm.ResourceUpdateTaskStatusFailed)
	if err := db.Model(&orm.SkillReviewStats{}).Where("requestid = ?", "org_failed").Update("status", "failed").Error; err != nil {
		t.Fatal(err)
	}
	withHandlerDB(t, db)

	if tasks := listOrganizeApprovalTasks(t); len(tasks) != 0 {
		t.Fatalf("failed run delivered approvals: %#v", tasks)
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")
}

func TestRevokeAcceptedOrganizeItemRestoresSkillsUntilLaterEdit(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	seedOrganizeReservation(t, db, "org_revoke", []string{"skill1", "skill2", "skill3"}, organizeApprovalSummary(t), orm.ResourceUpdateTaskStatusDone)
	withHandlerDB(t, db)

	if rec := postOrganizeApprovals(t, "org_revoke", []string{"0"}, "accept"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"status":"failed"`) {
		t.Fatalf("accept status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postOrganizeApprovals(t, "org_revoke", []string{"0"}, "revoke"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"pending"`) {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
	assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")

	if rec := postOrganizeApprovals(t, "org_revoke", []string{"0"}, "accept"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"status":"failed"`) {
		t.Fatalf("re-accept status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := db.Model(&testutil.SkillRow{}).Where("id = ?", "skill1").Update("head_revision_id", "later-edit").Error; err != nil {
		t.Fatal(err)
	}
	rec := postOrganizeApprovals(t, "org_revoke", []string{"0"}, "revoke")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "后续已有修改") {
		t.Fatalf("later edit revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	var removed testutil.SkillRow
	if err := db.Where("id = ?", "skill2").Take(&removed).Error; err != nil {
		t.Fatal(err)
	}
	if removed.DeletedAt == nil {
		t.Fatal("failed revoke restored a source after a later edit")
	}
}

func TestRevokeOrganizeApprovalProtectsLaterSearchMetadata(t *testing.T) {
	for _, test := range []struct {
		name   string
		legacy bool
		edit   bool
	}{
		{name: "current unchanged"},
		{name: "current edited", edit: true},
		{name: "legacy unchanged", legacy: true},
		{name: "legacy edited", legacy: true, edit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := testutil.NewTestDB(t)
			testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
			testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
			testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
			items, err := parseOrganizeApprovalItems(organizeApprovalSummary(t))
			if err != nil {
				t.Fatal(err)
			}
			aliases := []string{"  精读  ", "", "精读"}
			items[0].SearchMetadata.Aliases = &aliases
			summary, err := json.Marshal(map[string]any{"approval_items": items})
			if err != nil {
				t.Fatal(err)
			}
			task := seedOrganizeReservation(t, db, "org_revoke_metadata", []string{"skill1", "skill2", "skill3"}, string(summary), orm.ResourceUpdateTaskStatusDone)
			withHandlerDB(t, db)

			if rec := postOrganizeApprovals(t, "org_revoke_metadata", []string{"0"}, "accept"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"accepted"`) {
				t.Fatalf("accept status=%d body=%s", rec.Code, rec.Body.String())
			}
			if test.legacy {
				err := updateOrganizeResult(db.DB, task.ID, func(result map[string]json.RawMessage) error {
					var decisions map[string]map[string]json.RawMessage
					if err := json.Unmarshal(result["approval_decisions"], &decisions); err != nil {
						return err
					}
					delete(decisions["0"], "applied_search_metadata")
					encoded, err := json.Marshal(decisions)
					result["approval_decisions"] = encoded
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			var skill orm.SkillV2Skill
			if err := db.First(&skill, "id = ?", "skill1").Error; err != nil {
				t.Fatal(err)
			}
			appliedHead := stringPointer(skill.HeadRevisionID)
			if test.edit {
				keywords := []string{"later-edit"}
				edited, err := newSkillService(db.DB).PatchSkill(t.Context(), skillservice.PatchSkillRequest{
					SkillID: "skill1", UserID: "user_001", Keywords: &keywords,
				})
				if err != nil || edited.HeadRevisionID != appliedHead {
					t.Fatalf("fixture must change keywords without advancing the head: %+v err=%v", edited, err)
				}
			}
			rec := postOrganizeApprovals(t, "org_revoke_metadata", []string{"0"}, "revoke")
			if !test.edit {
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"pending"`) {
					t.Fatalf("unchanged proposal could not be revoked: %d %s", rec.Code, rec.Body)
				}
				assertSkillUntouched(t, db, "skill1", "论文精读", "rev1")
				assertSkillUntouched(t, db, "skill2", "论文精读-skill2", "rev2")
				return
			}
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"failed"`) ||
				!strings.Contains(rec.Body.String(), "后续已有修改，不能撤销这次整理") {
				t.Fatalf("metadata edit did not block revoke: %d %s", rec.Code, rec.Body)
			}
			if err := db.First(&skill, "id = ?", "skill1").Error; err != nil {
				t.Fatal(err)
			}
			if stringPointer(skill.HeadRevisionID) != appliedHead || !strings.Contains(string(skill.Keywords), "later-edit") {
				t.Fatalf("failed revoke modified the target skill: %#v", skill)
			}
			var source orm.SkillV2Skill
			if err := db.First(&source, "id = ?", "skill2").Error; err != nil || source.DeletedAt == nil {
				t.Fatalf("failed revoke restored a source skill: %#v err=%v", source, err)
			}
			row := listOrganizeApprovalTasks(t)[0]["items"].([]any)[0].(map[string]any)
			if row["status"] != "accepted" || row["error"] != "后续已有修改，不能撤销这次整理" {
				t.Fatalf("failed revoke should persist its conflict on the accepted entry: %#v", row)
			}
		})
	}
}

func TestOrganizeApprovalExpiresBeforeFirstViewAndAcrossBatches(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	withHandlerDB(t, db)
	summary := organizeApprovalSummary(t)
	seedOrganizeReservation(t, db, "org_first", []string{"skill1", "skill2", "skill3"}, summary, orm.ResourceUpdateTaskStatusDone)
	seedOrganizeReservation(t, db, "org_other", []string{"skill1", "skill2", "skill3"}, summary, orm.ResourceUpdateTaskStatusDone)
	if err := db.Model(&testutil.SkillRow{}).Where("id = ?", "skill3").Update("head_revision_id", "user-edit").Error; err != nil {
		t.Fatal(err)
	}
	for _, task := range listOrganizeApprovalTasks(t) {
		items := task["items"].([]any)
		if item := items[1].(map[string]any); item["status"] != "stale" {
			t.Fatalf("first view must report the changed skill as stale: %#v", item)
		}
	}
	rec := postOrganizeApprovals(t, "org_first", []string{"0", "1"}, "accept")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"accepted"`) || !strings.Contains(rec.Body.String(), `"status":"stale"`) {
		t.Fatalf("mixed decision status=%d body=%s", rec.Code, rec.Body)
	}
	for _, task := range listOrganizeApprovalTasks(t) {
		if task["request_id"] == "org_other" {
			items := task["items"].([]any)
			if item := items[0].(map[string]any); item["status"] != "stale" {
				t.Fatalf("other batch should expire after merge: %#v", item)
			}
		}
	}
}

func TestOrganizeApprovalExpiresAfterSearchMetadataEdit(t *testing.T) {
	field := "user-edited"
	values := []string{"user-edited"}
	for _, test := range []struct {
		name       string
		patch      skillservice.PatchSkillRequest
		legacyHead bool
	}{
		{name: "field", patch: skillservice.PatchSkillRequest{Field: &field}},
		{name: "tags", patch: skillservice.PatchSkillRequest{Tags: &values}},
		{name: "aliases", patch: skillservice.PatchSkillRequest{Aliases: &values}},
		{name: "keywords", patch: skillservice.PatchSkillRequest{Keywords: &values}},
		{name: "legacy head only", patch: skillservice.PatchSkillRequest{Field: &field}, legacyHead: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, readSkill := prepareOrganizeMetadataTest(t, test.legacyHead)
			patch := test.patch
			patch.SkillID, patch.UserID = "skill3", "user_001"
			edited, err := newSkillService(db.DB).PatchSkill(t.Context(), patch)
			if err != nil || edited.HeadRevisionID != "rev3" {
				t.Fatalf("fixture must change search metadata without advancing the head: %+v err=%v", edited, err)
			}
			before := organizeSearchFingerprint(readSkill())
			items := listOrganizeApprovalTasks(t)[0]["items"].([]any)
			if items[0].(map[string]any)["status"] != "pending" || items[1].(map[string]any)["status"] != "stale" {
				t.Errorf("only the affected proposal should be stale on first view: %#v", items)
			}
			for attempt := 0; attempt < 2; attempt++ {
				rec := postOrganizeApprovals(t, "org_metadata", []string{"1"}, "accept")
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"stale"`) {
					t.Errorf("attempt %d: expected stale response, got %d %s", attempt, rec.Code, rec.Body)
				}
			}
			skill := readSkill()
			if organizeSearchFingerprint(skill) != before || stringPointer(skill.HeadRevisionID) != "rev3" {
				t.Fatalf("approval changed the user's metadata or revision: %+v", skill)
			}
		})
	}
}

func TestOrganizeApprovalKeepsCurrentProposalAfterCallModeChange(t *testing.T) {
	db, readSkill := prepareOrganizeMetadataTest(t, false)
	mode := "manual"
	changed, err := newSkillService(db.DB).PatchSkill(t.Context(), skillservice.PatchSkillRequest{
		SkillID: "skill3", UserID: "user_001", CallMode: &mode,
	})
	if err != nil || changed.HeadRevisionID != "rev3" {
		t.Fatalf("fixture must change the call mode without advancing the head: %+v err=%v", changed, err)
	}
	items := listOrganizeApprovalTasks(t)[0]["items"].([]any)
	if items[1].(map[string]any)["status"] != "pending" {
		t.Fatalf("call mode change disabled an otherwise current proposal: %#v", items[1])
	}
	rec := postOrganizeApprovals(t, "org_metadata", []string{"1"}, "accept")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"accepted"`) {
		t.Fatalf("expected accepted response, got %d %s", rec.Code, rec.Body)
	}
	if skill := readSkill(); skill.CallMode != mode {
		t.Fatalf("accept changed the call mode: %s", skill.CallMode)
	}
}

func prepareOrganizeMetadataTest(t *testing.T, legacyHead bool) (*testutil.TestDB, func() orm.SkillV2Skill) {
	t.Helper()
	db := testutil.NewTestDB(t)
	for i := 1; i <= 3; i++ {
		testutil.SeedSkillWithRevision(t, db, fmt.Sprintf("skill%d", i), fmt.Sprintf("rev%d", i))
	}
	withHandlerDB(t, db)
	paths := []string{"skills/research/论文精读", "skills/research/论文精读-skill2", "skills/research/论文精读-skill3"}
	_, _, baseline, err := resolveSkillOrganizeSelection(t.Context(), db.DB, "user_001", paths, "light")
	if err != nil {
		t.Fatal(err)
	}
	if legacyHead {
		for root, input := range baseline {
			input.Metadata = ""
			baseline[root] = input
		}
	}
	task := seedOrganizeReservation(t, db, "org_metadata", []string{"skill1", "skill2", "skill3"}, organizeApprovalSummary(t), orm.ResourceUpdateTaskStatusDone)
	if err := updateOrganizeResult(db.DB, task.ID, func(result map[string]json.RawMessage) error {
		encoded, err := json.Marshal(baseline)
		result["approval_baseline"] = encoded
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return db, func() orm.SkillV2Skill {
		t.Helper()
		var skill orm.SkillV2Skill
		if err := db.First(&skill, "id = ?", "skill3").Error; err != nil {
			t.Fatal(err)
		}
		return skill
	}
}

func TestConcurrentOrganizeAcceptanceOnlyChangesSkillOnce(t *testing.T) {
	for _, test := range []struct {
		name     string
		secondID string
		conflict string
	}{
		{name: "same proposal submitted twice", secondID: "0", conflict: "failed"},
		{name: "two proposals share one input", secondID: "2", conflict: "stale"},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := testutil.NewTestDB(t)
			for i := 1; i <= 3; i++ {
				testutil.SeedSkillWithRevision(t, db, fmt.Sprintf("skill%d", i), fmt.Sprintf("rev%d", i))
			}
			items, err := parseOrganizeApprovalItems(organizeApprovalSummary(t))
			if err != nil {
				t.Fatal(err)
			}
			overlap := items[0]
			overlap.ID = "2"
			payload, err := json.Marshal(map[string]any{"approval_items": append(items, overlap)})
			if err != nil {
				t.Fatal(err)
			}
			seedOrganizeReservation(t, db, "org_concurrent", []string{"skill1", "skill2", "skill3"}, string(payload), orm.ResourceUpdateTaskStatusDone)

			type attempt struct {
				status string
				err    error
			}
			start := make(chan struct{})
			outcomes := make(chan attempt, 2)
			for _, id := range []string{"0", test.secondID} {
				go func() {
					<-start
					var status string
					err := db.Connection(func(conn *gorm.DB) error {
						if err := conn.Exec("PRAGMA busy_timeout = 5000").Error; err != nil {
							return err
						}
						results, err := resolveOrganizeApprovals(t.Context(), conn, "user_001", "org_concurrent", []string{id}, "accept")
						if err == nil {
							status, _ = results[0]["status"].(string)
						}
						return err
					})
					outcomes <- attempt{status: status, err: err}
				}()
			}
			close(start)
			counts := map[string]int{}
			for range 2 {
				result := <-outcomes
				if result.err != nil {
					t.Error(result.err)
				}
				counts[result.status]++
			}
			if counts["accepted"] != 1 || counts[test.conflict] != 1 {
				t.Fatalf("expected one accept and one %s, got %#v", test.conflict, counts)
			}
			var revisions int64
			if err := db.Model(&orm.SkillV2Revision{}).Where("skill_id = ?", "skill1").Count(&revisions).Error; err != nil {
				t.Fatal(err)
			}
			if revisions != 2 {
				t.Fatalf("expected original and one accepted revision, got %d", revisions)
			}
		})
	}
}

func TestOrganizeApprovalMixedBatchRetainsOnlyCurrentVersions(t *testing.T) {
	db := testutil.NewTestDB(t)
	withHandlerDB(t, db)
	paths := make([]string, 0, 6)
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("skill%d", i)
		testutil.SeedSkillWithRevision(t, db, id, fmt.Sprintf("rev%d", i))
		root := "research/论文精读"
		if i > 1 {
			root += "-" + id
		}
		paths = append(paths, "skills/"+root)
	}
	selected, skillIDs, baseline, err := resolveSkillOrganizeSelection(t.Context(), db.DB, "user_001", paths, "light")
	if err != nil {
		t.Fatal(err)
	}
	requestID := "org_eleven"
	task, err := createSkillOrganizeReservation(t.Context(), db.DB, "user_001", skillOrganizeSubmitRequest{
		RequestID: requestID, Mode: "light", Skills: selected,
	}, skillIDs, baseline)
	if err != nil {
		t.Fatal(err)
	}
	if err := noteSkillOrganizeAccepted(t.Context(), db.DB, task.ID, requestID+"-run"); err != nil {
		t.Fatal(err)
	}
	var items []organizeApprovalItem
	var ids []string
	for i := 0; i < 11; i++ {
		index := max(0, i-5)
		id := fmt.Sprint(i)
		root := strings.TrimPrefix(paths[index], "skills/")
		name := strings.TrimPrefix(root, "research/")
		items = append(items, organizeApprovalItem{
			ID: id, Type: "refactor", SourceKeys: []string{root}, TargetName: name,
			Content: testutil.SkillMD(name, "固定审批内容 "+id),
		})
		ids = append(ids, id)
	}
	raw, err := json.Marshal(map[string]any{"approval_items": items})
	if err != nil {
		t.Fatal(err)
	}
	testutil.MustCreate(t, db, &orm.SkillReviewStats{
		ID: requestID + "-stats", RequestID: requestID, UserID: "user_001",
		Status: orm.SkillReviewStatsStatusCompleted, Summary: string(raw),
	})
	if err := db.Model(&orm.ResourceUpdateTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": orm.ResourceUpdateTaskStatusDone, "locked_by": "", "locked_until": nil, "finished_at": time.Now().UTC(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if tasks := listOrganizeApprovalTasks(t); len(tasks) != 1 || len(tasks[0]["items"].([]any)) != 11 {
		t.Fatalf("expected all 11 proposals: %#v", tasks)
	}
	rec := postOrganizeApprovals(t, requestID, ids, "accept")
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"status":"accepted"`) != 6 ||
		strings.Count(rec.Body.String(), `"status":"stale"`) != 5 {
		t.Fatalf("mixed decision status=%d body=%s", rec.Code, rec.Body)
	}
	for i, row := range listOrganizeApprovalTasks(t)[0]["items"].([]any) {
		want := "accepted"
		if i >= 1 && i <= 5 {
			want = "stale"
		}
		if item := row.(map[string]any); item["id"] != ids[i] || item["status"] != want {
			t.Fatalf("item %d = %#v, want status=%s", i, item, want)
		}
	}
}

func TestOrganizeApprovalStoresFailureOnItsOwnItem(t *testing.T) {
	db := testutil.NewTestDB(t)
	testutil.SeedSkillWithRevision(t, db, "skill1", "rev1")
	testutil.SeedSkillWithRevision(t, db, "skill2", "rev2")
	testutil.SeedSkillWithRevision(t, db, "skill3", "rev3")
	withHandlerDB(t, db)
	summary := organizeApprovalSummary(t)
	var payload map[string]any
	if err := json.Unmarshal([]byte(summary), &payload); err != nil {
		t.Fatal(err)
	}
	payload["fs_apply"].(map[string]any)["approval_items"].([]any)[1].(map[string]any)["content"] = ""
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	seedOrganizeReservation(t, db, "org_mixed", []string{"skill1", "skill2", "skill3"}, string(raw), orm.ResourceUpdateTaskStatusDone)
	seedOrganizeReservation(t, db, "org_control", []string{"skill1", "skill2", "skill3"}, summary, orm.ResourceUpdateTaskStatusDone)
	rec := postOrganizeApprovals(t, "org_mixed", []string{"0", "1"}, "accept")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"failed"`) {
		t.Fatalf("mixed decision status=%d body=%s", rec.Code, rec.Body)
	}
	for _, task := range listOrganizeApprovalTasks(t) {
		items := task["items"].([]any)
		if len(items) != 2 {
			t.Fatalf("expected both proposals in %s after reload: %#v", task["request_id"], task)
		}
		item := items[1].(map[string]any)
		reason, _ := item["error"].(string)
		if task["request_id"] == "org_mixed" && (reason != "整理项没有待审批正文" || item["status"] != "pending") {
			t.Fatalf("failed item should keep its own reason and stay pending: %#v", item)
		}
		if task["request_id"] == "org_control" && reason != "" {
			t.Fatalf("unrelated batch inherited failure: %#v", item)
		}
	}
}

func organizeApprovalSummary(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"status": "completed",
		"fs_apply": map[string]any{"approval_items": []map[string]any{
			{
				"id": "0", "type": "merge",
				"source_keys":       []string{"research/论文精读", "research/论文精读-skill2"},
				"target_source_key": "research/论文精读",
				"target_name":       "论文精读合订",
				"content":           testutil.SkillMD("论文精读合订", "合并后的论文技能"),
				"search_metadata":   map[string]any{"field": "writing", "tags": []string{"paper"}, "aliases": []string{"精读"}, "keywords": []string{"论文"}},
				"delete_keys":       []string{"research/论文精读-skill2"},
				"depends_on":        []string{},
			},
			{
				"id": "1", "type": "refactor",
				"source_keys":       []string{"research/论文精读-skill3"},
				"target_source_key": "",
				"target_name":       "论文精读-skill3",
				"content":           testutil.SkillMD("论文精读-skill3", "整理后的会议纪要"),
				"search_metadata":   map[string]any{"field": "meeting"},
				"delete_keys":       []string{},
				"depends_on":        []string{},
			},
		},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func seedOrganizeReservation(t *testing.T, db *testutil.TestDB, requestID string, skillIDs []string, summary, status string) orm.ResourceUpdateTask {
	t.Helper()
	task, err := createSkillOrganizeReservation(t.Context(), db.DB, "user_001", skillOrganizeSubmitRequest{
		RequestID: requestID, Mode: "deep", Skills: []string{"skills/research/论文精读", "skills/research/论文精读-skill2", "skills/research/论文精读-skill3"},
	}, skillIDs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := noteSkillOrganizeAccepted(t.Context(), db.DB, task.ID, requestID+"-run"); err != nil {
		t.Fatal(err)
	}
	testutil.MustCreate(t, db, &orm.SkillReviewStats{
		ID: requestID + "-stats", RequestID: requestID, UserID: "user_001", Status: orm.SkillReviewStatsStatusCompleted, StartedAt: "2026-10-10T00:00:00Z", Summary: summary,
	})
	if status != orm.ResourceUpdateTaskStatusRunning {
		if err := db.Model(&orm.ResourceUpdateTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status": status, "locked_by": "", "locked_until": nil, "finished_at": time.Now().UTC(),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	return task
}

func listOrganizeApprovalTasks(t *testing.T) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/core/skill_organize/approvals", nil)
	req.Header.Set("X-User-Id", "user_001")
	rec := httptest.NewRecorder()
	ListSkillOrganizeApprovals(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response common.APIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	data, _ := response.Data.(map[string]any)
	raw, _ := data["tasks"].([]any)
	tasks := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		task, _ := item.(map[string]any)
		tasks = append(tasks, task)
	}
	return tasks
}

func postOrganizeApprovals(t *testing.T, requestID string, itemIDs []string, action string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"request_id": requestID, "item_ids": itemIDs, "action": action})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/core/skill_organize/approvals:resolve", strings.NewReader(string(body)))
	req.Header.Set("X-User-Id", "user_001")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ResolveSkillOrganizeApprovals(rec, req)
	return rec
}

func assertSkillUntouched(t *testing.T, db *testutil.TestDB, skillID, name, revisionID string) {
	t.Helper()
	var skill testutil.SkillRow
	if err := db.Where("id = ?", skillID).Take(&skill).Error; err != nil {
		t.Fatal(err)
	}
	if skill.SkillName != name || skill.DeletedAt != nil || skill.HeadRevisionID == nil || *skill.HeadRevisionID != revisionID || skill.Field != "" {
		t.Fatalf("skill %s changed before approval: %#v", skillID, skill)
	}
}

func TestParseOrganizeApprovalItemsLegacySummary(t *testing.T) {
	items, err := parseOrganizeApprovalItems(`{"approval_items":[{"id":"old","type":"refactor","content":"legacy proposal"}]}`)
	if err != nil || len(items) != 1 || items[0].ID != "old" {
		t.Fatalf("items=%#v err=%v", items, err)
	}
}
