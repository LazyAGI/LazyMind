package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestTransitionAmendmentPersistsForExecutionAndAcceptance(t *testing.T) {
	db := newTestDB(t)
	s := orm.WorkflowSession{ID: "amend", IntentContext: `{"text":"Create a report in English"}`}
	if err := db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Use Chinese instead; keep the figures.", "Use Chinese instead; keep the figures.", "retry", "继续", "pause"} {
		if err := persistTransitionAmendment(db.DB, &s, text); err != nil {
			t.Fatal(err)
		}
	}
	var doc struct {
		Corrections []string `json:"corrections"`
		Revision    int      `json:"revision"`
	}
	json.Unmarshal([]byte(s.IntentContext), &doc)
	if len(doc.Corrections) != 1 || doc.Revision != 1 {
		t.Fatalf("duplicate amendment: %s", s.IntentContext)
	}
	intent := sessionIntentText(s.IntentContext)
	if !strings.Contains(intent, "Create a report in English") || !strings.Contains(intent, "Use Chinese instead") || !strings.Contains(intent, "override conflicting") {
		t.Fatal(intent)
	}
	var stored orm.WorkflowSession
	db.First(&stored, "id = ?", s.ID)
	if stored.IntentContext != s.IntentContext {
		t.Fatal("acceptance sees stale intent")
	}
}

func TestAdaptiveIntentChangeRetiresOldRequirementEvidenceWithoutResettingBudget(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	run.RequirementsJSON = `[{"id":"old","source":"intent","quote":"English","meaning":"English"}]`
	run.BestAssessmentID, run.LastAssessmentID, run.Acceptance = "old", "old", "passed"
	run.Evaluations, run.Adjustments = 3, 2
	if err := db.Save(&run).Error; err != nil {
		t.Fatal(err)
	}
	original := run.CriteriaJSON
	s.IntentContext = `{"version":2,"constraints":["English"],"corrections":["Use Chinese instead"]}`
	if err := db.Model(&s).Update("intent_context", s.IntentContext).Error; err != nil {
		t.Fatal(err)
	}
	updated, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CriteriaJSON == original || !strings.Contains(updated.CriteriaJSON, "Use Chinese instead") || updated.RequirementsJSON != "[]" || updated.BestAssessmentID != "" || updated.Acceptance != "unknown" || updated.Evaluations != 3 || updated.Adjustments != 2 {
		t.Fatalf("stale acceptance or reset budget: %+v", updated)
	}
	// Once synchronized, later reads do not erase newly extracted requirements.
	updated.RequirementsJSON = `[{"id":"new"}]`
	if err := db.Save(&updated).Error; err != nil {
		t.Fatal(err)
	}
	again, err := ensureAdaptiveRun(db, s)
	if err != nil || again.RequirementsJSON != updated.RequirementsJSON {
		t.Fatalf("repeated invalidation: %+v %v", again, err)
	}
}
