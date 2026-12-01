package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

func TestAdaptiveEditorHistoryRemainsConversationLocal(t *testing.T) {
	db, s, candidate, _ := adaptiveEditableFixture(t)
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, candidate.ID, s.CreateUserID, `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var published orm.WorkflowConversationVersion
	if err := db.First(&published, "id=?", candidate.ID).Error; err != nil {
		t.Fatal(err)
	}
	var metadata struct {
		Data struct {
			PublishedWorkflowRef string `json:"publishedWorkflowRef"`
			CurrentRevisionID    string `json:"currentRevisionId"`
			CurrentRevisionNo    int64  `json:"currentRevisionNo"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata.Data.PublishedWorkflowRef == "" || metadata.Data.CurrentRevisionID != published.PublishedRevisionID || metadata.Data.CurrentRevisionNo == 0 {
		t.Fatal("online metadata missing", rec.Body.String())
	}
	var before orm.WorkflowSession
	if err := db.First(&before, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"expectedVersion":%d,"revisionId":%q}`, published.EditVersion, published.PublishedRevisionID)
	rec = adaptiveRequest(t, EditAdaptiveHistoricalVersion, "POST", s.ID, published.ID, s.CreateUserID, body)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var reply struct {
		Data struct {
			ID              string `json:"id"`
			SourceVersionID string `json:"sourceVersionId"`
			CanPublish      bool   `json:"canPublish"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Data.ID != published.ID || reply.Data.CanPublish {
		t.Fatal("history was overwritten", rec.Body.String())
	}
	var fork orm.WorkflowConversationVersion
	if err := db.First(&fork, "id=?", reply.Data.ID).Error; err != nil {
		t.Fatal(err)
	}
	var forkFiles map[string]string
	if err := json.Unmarshal([]byte(fork.FilesJSON), &forkFiles); err != nil {
		t.Fatal(err)
	}
	edit := map[string]any{"expectedVersion": fork.EditVersion, "workflowYaml": forkFiles["workflow.yaml"], "stateYaml": forkFiles["scenario/state.yml"] + "\n# local edit\n", "scenarioContent": forkFiles["scenario/scenario.md"] + "\nAdditional review requirement.", "scriptsContent": "{}", "stateLayoutContent": "{}", "summary": "Historical revision adjusted manually"}
	raw, _ := json.Marshal(edit)
	savedReply := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, fork.ID, s.CreateUserID, string(raw))
	if savedReply.Code != 200 {
		t.Fatal(savedReply.Body.String())
	}
	if err := db.First(&fork, "id=?", fork.ID).Error; err != nil {
		t.Fatal(err)
	}
	publishedReply := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, fork.ID, s.CreateUserID, fmt.Sprintf(`{"expectedVersion":%d}`, fork.EditVersion))
	if publishedReply.Code != 200 {
		t.Fatal(publishedReply.Body.String())
	}
	var after orm.WorkflowSession
	if err := db.First(&after, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.WorkflowRevisionID != before.WorkflowRevisionID || after.AdaptiveVersionID != before.AdaptiveVersionID {
		t.Fatal("editing history changed active run")
	}
	var source orm.WorkflowConversationVersion
	if err := db.First(&source, "id=?", published.ID).Error; err != nil {
		t.Fatal(err)
	}
	if source.RevisionID != published.RevisionID || source.PublishedRevisionID != published.PublishedRevisionID {
		t.Fatal("source version mutated")
	}
	rec = adaptiveRequest(t, EditAdaptiveHistoricalVersion, "POST", s.ID, published.ID, "other-user", body)
	if rec.Code != 404 {
		t.Fatal("ownership not enforced", rec.Code)
	}
	rec = adaptiveRequest(t, EditAdaptiveHistoricalVersion, "POST", s.ID, published.ID, s.CreateUserID, `{"expectedVersion":999,"revisionId":"missing"}`)
	if rec.Code != 409 {
		t.Fatal("stale edit not rejected", rec.Code)
	}
	// A revision belonging to another workflow is never a valid source.
	foreign := orm.WorkflowRevision{ID: "foreign", WorkflowResourceID: "another", RevisionNo: 9}
	if err := db.Create(&foreign).Error; err != nil {
		t.Fatal(err)
	}
	body = fmt.Sprintf(`{"expectedVersion":%d,"revisionId":"foreign"}`, source.EditVersion)
	rec = adaptiveRequest(t, EditAdaptiveHistoricalVersion, "POST", s.ID, published.ID, s.CreateUserID, body)
	if rec.Code != 404 {
		t.Fatal("foreign workflow revision accepted", rec.Code)
	}
}

func TestAdaptiveEditorInitialSnapshotCanBeEditedWithoutChangingBaseline(t *testing.T) {
	db, s, baseline, _ := adaptiveFixture(t)
	body := fmt.Sprintf(`{"expectedVersion":%d,"revisionId":%q}`, baseline.EditVersion, baseline.RevisionID)
	rec := adaptiveRequest(t, EditAdaptiveHistoricalVersion, "POST", s.ID, baseline.ID, s.CreateUserID, body)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var saved orm.WorkflowConversationVersion
	if err := db.First(&saved, "id=?", baseline.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Ordinal != 0 || saved.EditVersion != baseline.EditVersion || saved.FilesJSON != baseline.FilesJSON {
		t.Fatal("initial snapshot changed")
	}
}

func TestAdaptiveEditorRepairFencesResultsAndNeverWritesBeforeSave(t *testing.T) {
	for _, test := range []string{"valid", "invalid", "stale", "needs_input", "provider_failure"} {
		t.Run(test, func(t *testing.T) {
			db, s, v, _ := adaptiveEditableFixture(t)
			modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
			t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
			var files map[string]string
			if err := json.Unmarshal([]byte(v.FilesJSON), &files); err != nil {
				t.Fatal(err)
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if test == "provider_failure" {
					w.WriteHeader(502)
					return
				}
				state := strings.ReplaceAll(files["scenario/state.yml"], "Keep the user requirements.", "Preserve all user requirements and verify sources.")
				if test == "invalid" {
					state = "steps: [invalid"
				}
				if test == "stale" {
					if err := db.Model(&v).Update("edit_version", v.EditVersion+1).Error; err != nil {
						t.Error(err)
					}
				}
				output := map[string]any{"workflow_yaml": files["workflow.yaml"], "state_yaml": state, "scenario_md": "## a\nGenerate grounded source evidence.\n## b\nProduce result using source.\n"}
				if test == "needs_input" {
					output["needs_input"] = "请说明输出要求"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "succeeded", "output": output})
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			rec := adaptiveRequest(t, RepairAdaptiveVersion, "POST", s.ID, v.ID, s.CreateUserID, `{"expectedVersion":1,"target":"statemachine","hint":"检查输出"}`)
			if calls != 1 {
				t.Fatalf("unexpected model calls %d: %s", calls, rec.Body.String())
			}
			if test == "stale" {
				if rec.Code != 409 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			} else if test == "provider_failure" || test == "needs_input" {
				if rec.Code == 200 {
					t.Fatal("failure treated as success")
				}
			} else {
				var reply struct {
					Data struct {
						Valid bool `json:"valid"`
					} `json:"data"`
				}
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Data.Valid != (test == "valid") {
					t.Fatal(rec.Code, rec.Body.String())
				}
			}
			var saved orm.WorkflowConversationVersion
			if err := db.First(&saved, "id=?", v.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.FilesJSON != v.FilesJSON {
				t.Fatal("model result overwrote saved draft")
			}
		})
	}
}
