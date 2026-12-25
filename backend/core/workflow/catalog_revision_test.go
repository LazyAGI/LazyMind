package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"

	"lazymind/core/common/orm"
)

func TestWorkflowCatalogLocalizesPresentation(t *testing.T) {
	for _, language := range []string{"zh-CN", "en-US"} {
		t.Run(language, func(t *testing.T) {
			tab := map[string]any{"id": "prompts", "label": "Page Prompts", "skip_reason": "Quick generation skips prompt planning."}
			spec := workflowCatalogSpec{
				"description": "Generate slides from a plan.",
				"ui":          map[string]any{"tabs": []any{tab}},
				"i18n": map[string]any{"zh-CN": map[string]any{
					"description": "根据方案生成幻灯片。",
					"tabs": map[string]any{
						"prompts": map[string]any{"label": "每页提示词", "skip_reason": "快速生成跳过提示词规划。"},
					},
				}},
			}
			applyWorkflowCatalogLocale(spec, language)
			wantSkipReason := "Quick generation skips prompt planning."
			wantDescription := "Generate slides from a plan."
			if language == "zh-CN" {
				wantSkipReason = "快速生成跳过提示词规划。"
				wantDescription = "根据方案生成幻灯片。"
			}
			if tab["skip_reason"] != wantSkipReason {
				t.Fatalf("skip reason=%q want=%q", tab["skip_reason"], wantSkipReason)
			}
			if spec["description"] != wantDescription {
				t.Fatalf("description=%q want=%q", spec["description"], wantDescription)
			}
		})
	}
}

func TestWorkflowCatalogReadsPinnedRevisionInsteadOfLatestHead(t *testing.T) {
	db := newHandlerTestDB(t)
	seedCatalogWorkflow(t, db, "versioned-ui")
	// Publishing changes the head, never the configuration bound to an older run.
	body := []byte("id: versioned-ui\nname: Version Two\nslots:\n  - {id: review, type: text}\nui:\n  tabs:\n    - {id: review, label: Review, slots: [{id: review}]}\n    - {id: result, label: Result, slots: []}\ni18n:\n  zh-CN:\n    tabs:\n      review: {label: 审核}\n")
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	for _, row := range []any{
		&orm.WorkflowRevision{ID: "revision-v2", WorkflowResourceID: "resource-versioned-ui", RevisionNo: 2, TreeHash: hash, CreatedAt: now},
		&orm.WorkflowRevision{ID: "sample-runtime-revision", WorkflowResourceID: "resource-versioned-ui",
			RevisionNo: 3, TreeHash: "sample-tree", CompiledGraph: json.RawMessage(`{"schema_version":"3"}`), CreatedAt: now},
		&orm.WorkflowBlob{Hash: hash, Size: int64(len(body)), Content: body, CreatedAt: now},
		&orm.WorkflowRevisionEntry{RevisionID: "revision-v2", Path: "workflow.yaml", EntryType: "file", BlobHash: &hash, Size: int64(len(body))},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&orm.WorkflowResource{}).Where("id = ?", "resource-versioned-ui").Updates(map[string]any{"head_revision_id": "revision-v2", "version": 2}).Error; err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, revision, language, wantName, wantTabs string
		wantRevision                                 string
	}{
		{"old run", "revision-versioned-ui", "en-US", "Test Workflow", "result", "revision-versioned-ui"},
		{"new run", "revision-v2", "en-US", "Version Two", "review,result", "revision-v2"},
		{"new localized run", "revision-v2", "zh-CN", "Version Two", "review,result", "revision-v2"},
		{"catalog without pin", "", "en-US", "Version Two", "review,result", "revision-v2"},
		{"detached history sample", "sample-runtime-revision", "zh-CN", "Version Two", "review,result", "sample-runtime-revision"},
		{"old localized run after reading new", "revision-versioned-ui", "zh-CN", "测试工作流", "result", "revision-versioned-ui"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/workflows/versioned-ui?revision_id="+tc.revision, nil)
			req = mux.SetURLVars(req, map[string]string{"workflow_id": "versioned-ui"})
			req.Header.Set("X-User-Id", "user-1")
			req.Header.Set("Accept-Language", tc.language)
			rec := httptest.NewRecorder()
			GetWorkflowInfo(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var spec struct {
				Name       string `json:"name"`
				RevisionID string `json:"revision_id"`
				UI         struct {
					Tabs []struct{ ID, Label string } `json:"tabs"`
				} `json:"ui"`
				Raw string `json:"workflow_yaml_raw"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, tab := range spec.UI.Tabs {
				ids = append(ids, tab.ID)
			}
			if spec.RevisionID != tc.wantRevision {
				t.Fatalf("wrong revision marker: got %q, want %q", spec.RevisionID, tc.wantRevision)
			}
			if spec.Name != tc.wantName || strings.Join(ids, ",") != tc.wantTabs {
				t.Fatalf("wrong revision: name=%q tabs=%v", spec.Name, ids)
			}
			if tc.revision == "revision-v2" && spec.Raw != string(body) {
				t.Fatal("raw files must come from the same pinned revision as the UI")
			}
			if tc.revision == "sample-runtime-revision" && spec.Raw != "" {
				t.Fatal("a sample must not receive head files as though they were pinned")
			}
			if tc.language == "zh-CN" && tc.wantName == "Version Two" && spec.UI.Tabs[0].Label != "审核" {
				t.Fatalf("pinned revision was not localized: %#v", spec.UI.Tabs)
			}
		})
	}
}

func TestWorkflowCatalogDoesNotFallbackForUnavailablePinnedRevision(t *testing.T) {
	db := newHandlerTestDB(t)
	seedCatalogWorkflow(t, db, "protected-ui")
	if err := db.Model(&orm.WorkflowResource{}).Where("id = ?", "resource-protected-ui").Update("owner_user_id", "owner").Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&orm.WorkflowResource{ID: "other-resource", WorkflowRef: "user:other-ui", WorkflowID: "other-ui", RelativeRoot: "user/other-ui", OwnerUserID: "owner", OwnerScope: "user", SourceType: "user", Status: "active", HeadRevisionID: "other-revision"},
		&orm.WorkflowRevision{ID: "other-revision", WorkflowResourceID: "other-resource", RevisionNo: 1},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ owner, workflow, revision string }{
		{"owner", "protected-ui", "missing-revision"},
		{"owner", "protected-ui", "other-revision"},
		{"another-user", "protected-ui", "revision-protected-ui"},
		{"owner", "another-workflow", "revision-protected-ui"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/workflows/"+tc.workflow+"?revision_id="+tc.revision, nil)
		req = mux.SetURLVars(req, map[string]string{"workflow_id": tc.workflow})
		req.Header.Set("X-User-Id", tc.owner)
		rec := httptest.NewRecorder()
		GetWorkflowInfo(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("request %#v: status=%d body=%s", tc, rec.Code, rec.Body.String())
		}
	}
}

func TestCustomWorkflowStepNamesSurviveAlignmentAndCatalogLocale(t *testing.T) {
	const specYAML = `id: risk
name: Risks
steps:
  - {id: summarize_evidence}
  - {id: assess_risks, label: Assess Risks}
  - {id: publish_risk_register}
  - {id: report, label: Old report}
ui:
  tabs:
    - {id: assess_risks, label: Assess Risks, slots: [{id: risks}]}
    - {id: register, step_id: publish_risk_register, label: 风险登记册, slots: [{id: register}]}
    - {id: report, label: 风险可视化报告, slots: [{id: chart}]}
i18n:
  zh-CN:
    steps:
      report: {label: 旧名称}
    tabs:
      report: {label: 旧标题, skip_reason: 说明}
`
	const stateYAML = `steps:
  summarize_evidence: {outputs: [evidence]}
  assess_risks: {outputs: [risks]}
  publish_risk_register: {outputs: [register]}
  report: {label: 测试, outputs: [chart]}
transitions:
  __start__: [{to: summarize_evidence}]
  summarize_evidence: [{to: assess_risks}]
  assess_risks: [{to: report}]
  report: [{to: publish_risk_register}]
  publish_risk_register: [{to: __end__}]
`
	want := map[string]string{"summarize_evidence": "summarize_evidence", "assess_risks": "assess_risks", "publish_risk_register": "publish_risk_register", "report": "测试"}
	aligned, changed, err := alignWorkflowUITabsWithStateSteps(specYAML, stateYAML)
	if err != nil || !changed {
		t.Fatalf("alignment: changed=%v err=%v", changed, err)
	}
	var alignedDoc map[string]any
	if err := yaml.Unmarshal([]byte(aligned), &alignedDoc); err != nil {
		t.Fatal(err)
	}
	tabs := listValue(mapValue(alignedDoc["ui"])["tabs"])
	if len(tabs) != len(want) {
		t.Fatalf("missing tabs: %+v", tabs)
	}
	for _, raw := range tabs {
		tab := mapValue(raw)
		if tab["label"] != want[scalarAny(tab["step_id"])] {
			t.Errorf("aligned tab: %+v", tab)
		}
	}
	// The terminal stage can also be bound by its own ID with no step_id.
	implicit := strings.Replace(specYAML, "id: register, step_id: publish_risk_register", "id: publish_risk_register", 1)
	if body, _, err := alignWorkflowUITabsWithStateSteps(implicit, stateYAML); err != nil || strings.Contains(body, "label: 风险登记册") {
		t.Errorf("implicit stage kept a stale title: %v\n%s", err, body)
	}
	// Exercise the read path for a previously published revision, before alignment was fixed.
	db := newHandlerTestDB(t)
	seedCatalogWorkflow(t, db, "risk")
	if err := db.Model(&orm.WorkflowResource{}).Where("id = ?", "resource-risk").Updates(map[string]any{
		"plugin_ref": "user:owner:risk", "source_type": "user", "owner_user_id": "owner",
	}).Error; err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{"workflow.yaml": implicit, "scenario/state.yml": stateYAML} {
		hash := sha256.Sum256([]byte(content))
		key := hex.EncodeToString(hash[:])
		if err := db.Create(&orm.WorkflowBlob{Hash: key, Content: []byte(content), Size: int64(len(content))}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&orm.WorkflowRevisionEntry{}).Where("revision_id = ? AND path = ?", "revision-risk", path).
			Updates(map[string]any{"blob_hash": key, "size": len(content)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/workflows/risk", nil)
	req.Header.Set("X-User-Id", "owner")
	req.Header.Set("Accept-Language", "zh-CN")
	spec, err := loadWorkflowCatalogSpec(req, "risk", "revision-risk", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range listValue(spec["steps"]) {
		step := mapValue(raw)
		if step["label"] != want[scalarAny(step["id"])] {
			t.Errorf("catalog step: %+v", step)
		}
	}
	for _, raw := range listValue(mapValue(spec["ui"])["tabs"]) {
		tab := mapValue(raw)
		id := scalarAny(tab["step_id"])
		if id == "" {
			id = scalarAny(tab["id"])
		}
		if tab["label"] != want[id] || (id == "report" && tab["skip_reason"] != "说明") {
			t.Errorf("catalog tab: %+v", tab)
		}
	}
	if spec["workflow_yaml_raw"] != implicit {
		t.Fatal("catalog mutated the source declaration")
	}
}
