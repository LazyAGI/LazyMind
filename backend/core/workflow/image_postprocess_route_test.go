package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestResolveImagePostprocessControl(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&orm.WorkflowRevision{}); err != nil {
		t.Fatalf("migrate workflow_revisions: %v", err)
	}

	const (
		sessionID  = "sess-image-route"
		revisionID = "rev-image-route"
		graphHash  = "hash-image-route"
	)

	createGraphRevision := func(t *testing.T, id string, revisionNo int64, terminalTools []string) {
		t.Helper()
		graph := graphengine.CompiledStateGraph{
			SchemaVersion: graphengine.SchemaVersion,
			GraphHash:     graphHash,
			Nodes: map[string]graphengine.CompiledNode{
				"generate_image": {
					ID:            "generate_image",
					TerminalTools: terminalTools,
				},
			},
		}
		raw, err := json.Marshal(graph)
		if err != nil {
			t.Fatalf("marshal graph: %v", err)
		}
		rev := orm.WorkflowRevision{
			ID:                 id,
			WorkflowResourceID: "res-image-workflow",
			RevisionNo:         revisionNo,
			CompiledGraph:      raw,
			GraphSchemaVersion: graphengine.SchemaVersion,
			GraphHash:          graphHash,
		}
		if err := db.Create(&rev).Error; err != nil {
			t.Fatalf("create workflow revision: %v", err)
		}
	}

	createGraphRevision(t, revisionID, 1, []string{"select_image_postprocess_route"})
	createGraphRevision(t, "rev-no-terminal-tool", 2, nil)

	saveRouting := func(t *testing.T, slotRevID, body string) string {
		t.Helper()
		snap, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal routing body: %v", err)
		}
		row := orm.WorkflowSlotRevision{
			ID:              slotRevID,
			SessionID:       sessionID,
			SlotID:          "workflow_routing",
			ContentSnapshot: snap,
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("create routing revision: %v", err)
		}
		return "sha256:" + controlstore.Hash(snap)
	}

	baseSession := func() *orm.WorkflowSession {
		return &orm.WorkflowSession{
			ID:                 sessionID,
			WorkflowRef:        "builtin:image-workflow",
			WorkflowRevisionID: revisionID,
			GraphSchemaVersion: graphengine.SchemaVersion,
			GraphHash:          graphHash,
		}
	}

	baseAttempt := func(slotRevID, contentHash string) executor.AttemptContext {
		return executor.AttemptContext{
			StepID:   "generate_image",
			Metadata: map[string]string{"executor_host": graphengine.ExternalModelExecutor},
			Inputs: map[string]any{
				"workflow_routing": map[string]any{
					"source_type":        "artifact",
					"source_revision_id": slotRevID,
					"content_hash":       contentHash,
				},
			},
		}
	}

	t.Run("routes static workflows to __end__", func(t *testing.T) {
		for _, route := range []string{"CREATE_NEW", "KB_STYLE", "REFERENCE_GENERATE"} {
			slotRevID := "slot-static-" + route
			hash := saveRouting(t, slotRevID, "WORKFLOW: "+route+"\nREQUIRES: image_generator\n")
			got, err := ResolveImagePostprocessControl(context.Background(), db.DB, baseSession(), baseAttempt(slotRevID, hash))
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", route, err)
			}
			if got == nil || got.NextStep != "__end__" {
				t.Fatalf("%s: got %+v, want __end__", route, got)
			}
		}
	})

	t.Run("routes edit and animated workflows to enhance_image", func(t *testing.T) {
		for _, route := range []string{
			"FIND_AND_EDIT", "EDIT_UPLOAD", "CREATE_ANIMATED", "ANIMATE_UPLOAD",
			"CREATE_STATIC_MEME", "CREATE_ANIMATED_MEME", "CREATE_MEME_PACK",
		} {
			slotRevID := "slot-enhance-" + route
			hash := saveRouting(t, slotRevID, "  WORKFLOW : "+route+" \r\n")
			got, err := ResolveImagePostprocessControl(context.Background(), db.DB, baseSession(), baseAttempt(slotRevID, hash))
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", route, err)
			}
			if got == nil || got.NextStep != "enhance_image" {
				t.Fatalf("%s: got %+v, want enhance_image", route, got)
			}
		}
	})

	t.Run("skips non-matching workflow, step, host, or graph node", func(t *testing.T) {
		slotRevID := "slot-skip"
		hash := saveRouting(t, slotRevID, "WORKFLOW: CREATE_NEW\n")
		cases := []struct {
			name   string
			mutate func(*orm.WorkflowSession, *executor.AttemptContext)
		}{
			{"other workflow", func(s *orm.WorkflowSession, _ *executor.AttemptContext) { s.WorkflowRef = "builtin:ppt-workflow" }},
			{"other step", func(_ *orm.WorkflowSession, a *executor.AttemptContext) { a.StepID = "analyze_request" }},
			{"non-external host", func(_ *orm.WorkflowSession, a *executor.AttemptContext) { a.Metadata["executor_host"] = "hosted" }},
			{"missing terminal tool", func(s *orm.WorkflowSession, _ *executor.AttemptContext) {
				s.WorkflowRevisionID = "rev-no-terminal-tool"
			}},
		}
		for _, tc := range cases {
			s := baseSession()
			a := baseAttempt(slotRevID, hash)
			tc.mutate(s, &a)
			got, err := ResolveImagePostprocessControl(context.Background(), db.DB, s, a)
			if err != nil || got != nil {
				t.Fatalf("%s: got (%+v, %v), want (nil, nil)", tc.name, got, err)
			}
		}
	})

	t.Run("rejects invalid, missing, or modified routing artifacts", func(t *testing.T) {
		validRevID := "slot-valid-for-hash"
		saveRouting(t, validRevID, "WORKFLOW: CREATE_NEW\n")
		dupRevID := "slot-dup"
		dupHash := saveRouting(t, dupRevID, "WORKFLOW: CREATE_NEW\nWORKFLOW: KB_STYLE\n")
		badRouteRevID := "slot-unsupported"
		badRouteHash := saveRouting(t, badRouteRevID, "WORKFLOW: UNKNOWN_MODE\n")

		cases := []struct {
			name     string
			attempt  executor.AttemptContext
			wantCode string
		}{
			{
				name: "missing binding",
				attempt: executor.AttemptContext{
					StepID:   "generate_image",
					Metadata: map[string]string{"executor_host": graphengine.ExternalModelExecutor},
					Inputs:   map[string]any{},
				},
				wantCode: "INVALID_IMAGE_WORKFLOW_ROUTING",
			},
			{
				name:     "hash mismatch",
				attempt:  baseAttempt(validRevID, "sha256:0000000000000000000000000000000000000000000000000000000000000000"),
				wantCode: "ATTEMPT_INPUT_CHANGED",
			},
			{
				name:     "duplicate WORKFLOW line",
				attempt:  baseAttempt(dupRevID, dupHash),
				wantCode: "INVALID_IMAGE_WORKFLOW_ROUTING",
			},
			{
				name:     "unsupported workflow route",
				attempt:  baseAttempt(badRouteRevID, badRouteHash),
				wantCode: "INVALID_IMAGE_WORKFLOW_ROUTING",
			},
		}
		for _, tc := range cases {
			_, err := ResolveImagePostprocessControl(context.Background(), db.DB, baseSession(), tc.attempt)
			var rej *controlstore.Error
			if !errors.As(err, &rej) || rej.Code != tc.wantCode {
				t.Fatalf("%s: got err %v, want rejection code %s", tc.name, err, tc.wantCode)
			}
		}
	})
}
