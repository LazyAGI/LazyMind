package workflowtool

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func TestImagePublisherUsesTrustedContextAndReplaysOnePublication(t *testing.T) {
	var calls atomic.Int32
	service, input := workflowToolFixture(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		var payload struct {
			Trusted map[string]any `json:"trusted_context"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload.Trusted["revision"] != "pinned-revision" || payload.Trusted["step_id"] != "classify_request" || payload.Trusted["source_count"] != float64(0) {
			t.Fatalf("lost authoritative context: %+v", payload.Trusted)
		}
		return toolResponse(`{"result":{"status":"ok","publication_outputs":[{"slot":"route_plan","content_type":"json","seq":1,"value":{"route":"meme","delivery_mode":"static","has_upload":false}}]}}`), nil
	})
	if err := service.DB.AutoMigrate(&orm.WorkflowHumanArtifact{}, &orm.WorkflowEvent{}); err != nil {
		t.Fatal(err)
	}
	var revision orm.WorkflowRevision
	if err := service.DB.First(&revision, "id=?", "pinned-revision").Error; err != nil {
		t.Fatal(err)
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		t.Fatal(err)
	}
	node := graph.Nodes["write"]
	delete(graph.Nodes, "write")
	node.ID = "classify_request"
	node.Outputs, node.RequiredOutputs = []string{"route_plan"}, []string{"route_plan"}
	node.Execution.Tools = []graphengine.ExecutionTool{{Name: "classify_image_request", Source: "package"}}
	graph.Nodes[node.ID] = node
	if err := service.DB.Model(&revision).Update("compiled_graph", graph.JSON()).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.DB.Model(&orm.WorkflowSessionStep{}).Where("id=?", "attempt").Update("step_id", node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.DB.Model(&orm.WorkflowOutbox{}).Where("id=?", "outbox").Update("payload_json", json.RawMessage(`{"operation":"execute","declared_output_types":{"route_plan":"json"},"launch_request":"Create three orange cat memes"}`)).Error; err != nil {
		t.Fatal(err)
	}
	content := "id: portable\nslots:\n  - {id: route_plan, type: json, cardinality: single}\n"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	if err := service.DB.Create(&orm.WorkflowBlob{Hash: hash, Content: []byte(content), Size: int64(len(content))}).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.DB.Model(&orm.WorkflowRevisionEntry{}).Where("revision_id=? AND path=?", revision.ID, "workflow.yaml").Update("blob_hash", hash).Error; err != nil {
		t.Fatal(err)
	}
	input.ToolName, input.Arguments = "classify_image_request", map[string]any{"route": "meme"}
	for i := 0; i < 2; i++ {
		result, err := service.Call(t.Context(), "owner", "run", "attempt", input)
		if err != nil || result.Error != nil {
			t.Fatalf("publication/replay failed: %+v %v", result, err)
		}
		public := result.Result.(map[string]any)
		if public["publication_outputs"] != nil || public["artifact"].(map[string]any)["saved"] != true {
			t.Fatalf("publisher must acknowledge its own committed output: %+v", public)
		}
	}
	var count int64
	if err := service.DB.Model(&orm.WorkflowHumanArtifact{}).Count(&count).Error; err != nil || count != 1 || calls.Load() != 1 {
		t.Fatalf("duplicate publication or execution: count=%d calls=%d err=%v", count, calls.Load(), err)
	}
	if err := service.DB.Model(&orm.WorkflowSession{}).Where("id=?", "run").Update("status", "stopped").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.Call(t.Context(), "owner", "run", "attempt", input); err == nil {
		t.Fatal("stopped execution replay must not publish")
	}
}
