package workflow

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"strings"
	"testing"
	"unicode/utf8"
)

func groundedFeedback() *adaptiveFeedback {
	return &adaptiveFeedback{Requirements: []adaptiveRequirement{{ID: "r1", Kind: "preference", Source: "intent", Quote: "concise", Meaning: "Use concise language"}}, Gaps: []adaptiveGap{{ID: "g1", RequirementID: "r1", StepID: "a", ArtifactIDs: []string{"source-old"}, Evidence: "The source repeats identical facts.", ExpectedImprovement: "Remove redundant repetition without losing facts."}}}
}

func TestAdaptiveFixedCriterionCanGroundRepairWithoutRewritingFrozenDemands(t *testing.T) {
	request := adaptiveEvaluation{Intent: `{"text":"Keep it concise"}`,
		Artifacts:    `[{"id":"source-old","slotId":"source","stepId":"a","value":"verbose"}]`,
		Criteria:     []adaptiveCriterion{{ID: "a:0", Requirement: "No internal JSON in visible output."}},
		Requirements: groundedFeedback().Requirements}
	proposal := updateProposal()
	proposal.Feedback = groundedFeedback()
	proposal.Feedback.Gaps[0].RequirementID = "criterion:a:0"
	proposal.Operations[0].GapID = "g1"
	if err := validateAdaptiveFeedback(request, proposal); err != nil {
		t.Fatal(err)
	}
	if len(proposal.Feedback.Requirements) != 1 || proposal.Feedback.Requirements[0].ID != "r1" {
		t.Fatal("repair changed frozen requirements")
	}
	proposal.Feedback.Gaps[0].RequirementID = "criterion:invented"
	if err := validateAdaptiveFeedback(request, proposal); err == nil {
		t.Fatal("invented criterion authorized repair")
	}
	proposal.Feedback.Requirements[0].ID = "criterion:a:0"
	if err := validateAdaptiveFeedback(request, proposal); err == nil {
		t.Fatal("model shadowed authoritative criterion")
	}
}

func TestAdaptiveComparisonRejectsFixedCriterionRegression(t *testing.T) {
	criteria := `[{"id":"user_goal","requirement":"goal"},{"id":"a:0","requirement":"source"}]`
	trial := adaptiveTrial{Feedback: *groundedFeedback()}
	trial.Feedback.Gaps[0].RequirementID = "criterion:a:0"
	comparison := &adaptiveComparison{Preferred: "b", Reason: "observed improvement",
		A: testAdaptiveVerdict("needs_improvement", 1), B: testAdaptiveVerdict("passed", 2),
		ImprovedGapIDs: []string{"g1"}}
	if adopted, err := validateAdaptiveComparison(criteria, trial, comparison, "b"); err != nil || !adopted {
		t.Fatalf("grounded criterion repair rejected: %v %v", adopted, err)
	}
	comparison.RegressedRequirementIDs = []string{"criterion:user_goal"}
	if adopted, err := validateAdaptiveComparison(criteria, trial, comparison, "b"); err != nil || adopted {
		t.Fatalf("fixed criterion regression adopted: %v %v", adopted, err)
	}
	comparison.RegressedRequirementIDs = []string{"criterion:invented"}
	if _, err := validateAdaptiveComparison(criteria, trial, comparison, "b"); err == nil {
		t.Fatal("invented criterion accepted in comparison")
	}
}
func TestAdaptiveFeedbackRequiresGroundedAuthority(t *testing.T) {
	request := adaptiveEvaluation{Intent: `{"text":"Keep it concise"}`, Artifacts: `[{"id":"source-old","slotId":"source","stepId":"a","value":"verbose"}]`}
	proposal := updateProposal()
	proposal.Feedback = groundedFeedback()
	proposal.Operations[0].GapID = "g1"
	if err := validateAdaptiveFeedback(request, proposal); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"invented_quote", "inferred", "unknown_artifact", "unrelated_step", "rewrite_basis", "multiple_gaps"} {
		t.Run(kind, func(t *testing.T) {
			raw, _ := json.Marshal(proposal)
			var p adaptiveProposal
			json.Unmarshal(raw, &p)
			r := request
			switch kind {
			case "invented_quote":
				p.Feedback.Requirements[0].Quote = "be poetic"
			case "inferred":
				p.Feedback.Requirements[0].Kind = "inference"
			case "unknown_artifact":
				p.Feedback.Gaps[0].ArtifactIDs = []string{"invented"}
			case "unrelated_step":
				p.Operations[0].StepID = "b"
			case "rewrite_basis":
				r.Requirements = []adaptiveRequirement{{ID: "old"}}
			case "multiple_gaps":
				g := p.Feedback.Gaps[0]
				g.ID = "g2"
				p.Feedback.Gaps = append(p.Feedback.Gaps, g)
				op := p.Operations[0]
				op.GapID = "g2"
				p.Operations = append(p.Operations, op)
			}
			if err := validateAdaptiveFeedback(r, p); err == nil {
				t.Fatal("ungrounded amendment accepted")
			}
		})
	}
}
func TestAdaptivePairwiseChoiceRequiresEvidenceAndNoRegression(t *testing.T) {
	criteria := `[{"id":"user_goal","requirement":"goal"},{"id":"a:0","requirement":"source"}]`
	trial := adaptiveTrial{Feedback: *groundedFeedback()}
	for _, tc := range []struct {
		name, preferred            string
		met                        int
		improved, regressed, adopt bool
	}{
		{"preference gain with equal pass counts", "b", 2, true, false, true},
		{"tie retains original", "tie", 2, false, false, false},
		{"uncertain retains original", "uncertain", 2, false, false, false},
		{"unsubstantiated win", "b", 2, false, false, false},
		{"hard criterion regression", "b", 1, true, false, false},
		{"explicit preference regression", "b", 2, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &adaptiveComparison{Preferred: tc.preferred, Reason: "visible evidence", A: testAdaptiveVerdict("passed", 2), B: testAdaptiveVerdict("passed", 2)}
			if tc.met < 2 {
				c.B = testAdaptiveVerdict("needs_improvement", tc.met)
			}
			if tc.improved {
				c.ImprovedGapIDs = []string{"g1"}
			}
			if tc.regressed {
				c.RegressedRequirementIDs = []string{"r1"}
			}
			adopted, err := validateAdaptiveComparison(criteria, trial, c, "b")
			if err != nil || adopted != tc.adopt {
				t.Fatalf("%v %v", adopted, err)
			}
		})
	}
}

func TestAdaptiveReferencesArePinnedBoundedAndExplicitAboutMissingEvidence(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	for _, tc := range []struct{ id, mime, content string }{
		{"brief", "text/plain", "Keep the factual report concise"},
		{"large", "text/plain", strings.Repeat("字", 16000)},
		{"pdf", "application/pdf", "%PDF binary data"},
	} {
		resource := orm.WorkflowInputResource{ID: tc.id, OwnerUserID: s.CreateUserID, Name: tc.id, MimeType: tc.mime, Revision: 1, ContentHash: tc.id, Content: []byte(tc.content)}
		if err := db.Create(&resource).Error; err != nil {
			t.Fatal(err)
		}
		binding := orm.WorkflowInputBinding{ID: tc.id, WorkflowSessionID: s.ID, MaterialID: tc.id, ResourceType: "input_resource", ResourceID: tc.id, ResourceRevision: 1, ContentHash: tc.id, Validity: "effective"}
		if err := db.Create(&binding).Error; err != nil {
			t.Fatal(err)
		}
	}
	refs, err := adaptiveReferences(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 || refs[0].Content != "Keep the factual report concise" || !refs[0].Available {
		t.Fatal("reference contents were not supplied")
	}
	if !refs[1].Truncated || len(refs[1].Content) > 32<<10 || !utf8.ValidString(refs[1].Content) {
		t.Fatal("long reference lost truncation or UTF-8 integrity")
	}
	if refs[2].Available || refs[2].Content != "" {
		t.Fatal("binary reference falsely described as readable")
	}
	if err := db.Model(&orm.WorkflowInputResource{}).Where("id=?", "brief").Update("owner_user_id", "someone-else").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := adaptiveReferences(db, s); err == nil {
		t.Fatal("reference ownership check missing")
	}
}

func TestAdaptiveReferenceContentTypeUsesPinnedBytesForGenericUploads(t *testing.T) {
	for _, tc := range []struct {
		name, mime, content, want string
	}{
		{"markdown", "application/octet-stream", "# 原始观测\n值：12.00", "text/plain"},
		{"json parameters", "application/json; charset=utf-8", `{"value":12}`, "application/json"},
		{"text parameters", "text/plain; charset=utf-8", "source", "text/plain"},
		{"binary", "application/octet-stream", "header\x00binary", "application/octet-stream"},
		{"pdf bytes", "application/octet-stream", "%PDF-1.7\ncontent", "application/octet-stream"},
		{"declared pdf", "application/pdf", "text-like bytes", "application/pdf"},
		{"invalid UTF8", "application/octet-stream", "source\xff", "application/octet-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := adaptiveReferenceMIME(tc.mime, []byte(tc.content)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	db, s, _, _ := adaptiveFixture(t)
	resource := orm.WorkflowInputResource{ID: "generic-text", OwnerUserID: s.CreateUserID, Name: "source.md", MimeType: "application/octet-stream", Revision: 1, ContentHash: "frozen", Content: []byte("# 原始观测\n值：12.00")}
	if err := db.Create(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowInputBinding{ID: "generic-binding", WorkflowSessionID: s.ID, MaterialID: "source", ResourceType: "input_resource", ResourceID: resource.ID, ResourceRevision: 1, ContentHash: resource.ContentHash, Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	refs, err := adaptiveReferences(db, s)
	if err != nil || len(refs) != 1 || !refs[0].Available || refs[0].Content != string(resource.Content) {
		t.Fatalf("generic upload lost source text: %+v %v", refs, err)
	}
}

func TestAdaptiveFrozenQuotesSurviveIntentDocumentUpgrade(t *testing.T) {
	feedback := groundedFeedback()
	feedback.Gaps = nil
	request := adaptiveEvaluation{Intent: `{"text":"Keep it concise"}`, Artifacts: `[]`, Requirements: feedback.Requirements}
	proposal := adaptiveProposal{Feedback: feedback}
	if err := validateAdaptiveFeedback(request, proposal); err != nil {
		t.Fatal(err)
	}
	request.Intent = `{"version":2,"revision":1,"constraints":["Keep it concise","Continue the remaining steps"]}`
	if err := validateAdaptiveFeedback(request, proposal); err != nil {
		t.Fatalf("document upgrade erased original requirement: %v", err)
	}
	request.Intent = `{"version":2,"constraints":["Write a longer report"],"superseded":["Keep it concise"]}`
	if err := validateAdaptiveFeedback(request, proposal); err == nil {
		t.Fatal("superseded requirement accepted as active")
	}
}

func TestAdaptiveFeedbackAllowsOnlyDeclaredUpstreamRepairs(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	for _, tc := range []struct {
		name, symptom, target, kind string
		want                        bool
	}{
		{"upstream_prompt", "b", "a", "update_step", true},
		{"upstream_rerun", "b", "a", "rerun_step", true},
		{"upstream_replace", "b", "a", "replace_step", true},
		{"upstream_artifact_repair", "b", "a", "repair_artifacts", true},
		{"unrelated_artifact_repair", "a", "b", "repair_artifacts", false},
		{"downstream", "a", "b", "update_step", false},
		{"unknown", "b", "missing", "update_step", false},
		{"unrelated_skip", "b", "a", "skip_step", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := adaptiveEvaluation{Intent: `{"text":"Keep it concise"}`, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Artifacts: `[{"id":"observed","slotId":"result","stepId":"b","value":"repeated facts"}]`}
			p := updateProposal()
			p.Feedback = groundedFeedback()
			p.Feedback.Gaps[0].StepID = tc.symptom
			p.Feedback.Gaps[0].ArtifactIDs = []string{"observed"}
			p.Operations[0].GapID = "g1"
			p.Operations[0].StepID = tc.target
			p.Operations[0].Kind = tc.kind
			err := validateAdaptiveFeedback(request, p)
			if (err == nil) != tc.want {
				t.Fatalf("accepted=%v want=%v err=%v", err == nil, tc.want, err)
			}
		})
	}
}
