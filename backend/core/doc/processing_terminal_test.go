package doc

import (
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestProcessingProjectsCurrentFailureToItsStage(t *testing.T) {
	cases := []struct {
		name, level, code, message, parse, index, stage, explanation string
	}{
		{"paper.pdf", ProcessingLevelParsed, "KeyAuthError", "401 for https://mineru.net/api/v4/file-urls/batch", "failed", "pending", "parse", "检查或更新 MinerU API Key"},
		{"other-paper.pdf", ProcessingLevelParsed, "AllKeysExhaustedError", "LazyMindMineruPDFReader: all keys exhausted", "failed", "pending", "parse", "检查或更新 MinerU API Key"},
		{"figure.png", ProcessingLevelIndexed, "RuntimeError", "[_DocumentStore] Failed to upsert segments for group block", "succeeded", "failed", "index", "向量索引"},
		{"notes.txt", ProcessingLevelIndexed, "RuntimeError", "[_DocumentStore] Failed to upsert segments for group block", "succeeded", "failed", "index", "向量索引"},
		{"broken.pdf", ProcessingLevelIndexed, "ValueError", "PDF extraction failed", "failed", "pending", "parse", "PDF extraction failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			db := newDocumentTestDB(t)
			now := time.Now().UTC()
			seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
			document := orm.Document{ID: "doc", DatasetID: "ds", DisplayName: tc.name, LazyllmDocID: "remote"}
			state := newDocumentProcessingState("ds", "doc", now)
			state.ParseStatus = "running"
			if tc.level == ProcessingLevelIndexed && tc.stage == "parse" {
				state.IndexStatus, state.ChunkStatus = "queued", "running"
			}
			task := orm.Task{ID: "core-task", DatasetID: "ds", DocID: "doc", TaskType: string(TaskTypeParse),
				LazyllmTaskID: "remote-task", BaseModel: orm.BaseModel{CreatedAt: now, UpdatedAt: now}, Ext: mustJSON(taskExt{ProcessingLevel: tc.level, ProcessingRevision: 1, TaskState: string(TaskStateRunning)})}
			remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: task.LazyllmTaskID, DocID: document.LazyllmDocID, KbID: "kb",
				Status: "FAILED", ErrorCode: &tc.code, ErrorMsg: &tc.message, CreatedAt: now, UpdatedAt: now}
			for _, row := range []any{&document, &state, &task, &remote} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			observed, _, diagnostic, err := ObserveDocumentProcessingDetails(t.Context(), db.DB, db.DB, document)
			if err != nil || diagnostic == nil || diagnostic.Stage != tc.stage || !strings.Contains(diagnostic.Message, tc.explanation) ||
				observed.ParseStatus != tc.parse || (tc.index == "failed" && observed.IndexStatus != tc.index) {
				t.Fatalf("projection: parse %s, index %s, diagnostic %+v, error %v", observed.ParseStatus, observed.IndexStatus, diagnostic, err)
			}
			rows := []mergedDocRow{{DocID: document.ID, DocumentStage: "FAILED", Type: "FILE"}}
			if err := applyDocumentProcessingStages(t.Context(), document.DatasetID, rows); err != nil {
				t.Fatal(err)
			}
			if rows[0].ProcessingError == nil || rows[0].ProcessingError.Stage != tc.stage ||
				(tc.stage == "index" && rows[0].DocumentStage != "SUCCESS") {
				t.Fatalf("list projection: %+v", rows[0])
			}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			syncProcessingTaskStates(r, "ds")
			if err := db.Where("dataset_id = ? AND document_id = ?", "ds", "doc").Take(&state).Error; err != nil {
				t.Fatal(err)
			}
			if state.ParseStatus != tc.parse || state.IndexStatus != tc.index {
				t.Fatalf("persisted: %+v", state)
			}
			if tc.stage == "parse" && (state.ParseErrorCode != tc.code || !strings.Contains(state.ParseErrorMessage, tc.explanation)) {
				t.Fatalf("persisted failure lost cause: %+v", state)
			}
			// Core records a new attempt before its remote receipt exists.
			// The previous attempt's late update must be ignored.
			newer := orm.Task{ID: "retry", DatasetID: "ds", DocID: "doc", TaskType: string(TaskTypeReparse),
				Ext:       mustJSON(taskExt{ProcessingLevel: tc.level, ProcessingRevision: 1, TaskState: string(TaskStateCreating)}),
				BaseModel: orm.BaseModel{CreatedAt: now.Add(time.Minute)}}
			if err := db.Create(&newer).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&state).Updates(map[string]any{"parse_status": "running", "parse_error_code": "", "parse_error_message": ""}).Error; err != nil {
				t.Fatal(err)
			}
			syncProcessingTaskStates(r, "ds")
			if err := db.Where("dataset_id = ? AND document_id = ?", "ds", "doc").Take(&state).Error; err != nil || state.ParseStatus != "running" || state.ParseErrorMessage != "" {
				t.Fatalf("old failure overwrote retry: %+v, %v", state, err)
			}
			if tc.code == "KeyAuthError" {
				newer.LazyllmTaskID = "retry-remote"
				if err := db.Save(&newer).Error; err != nil {
					t.Fatal(err)
				}
				retry := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: newer.LazyllmTaskID, DocID: document.LazyllmDocID,
					KbID: "kb", Status: "SUCCESS", CreatedAt: newer.CreatedAt}
				if err := db.Create(&retry).Error; err != nil {
					t.Fatal(err)
				}
				syncProcessingTaskStates(r, "ds")
				if err := db.Where("dataset_id = ? AND document_id = ?", "ds", "doc").Take(&state).Error; err != nil ||
					state.ParseStatus != "succeeded" || state.ParseErrorMessage != "" || state.ParseErrorCode != "" {
					t.Fatalf("successful retry did not clear authentication failure: %+v, %v", state, err)
				}
			}
		})
	}
}

func TestProcessingPollKeepsTerminalResultWhenAnOlderObservationArrives(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	document := orm.Document{ID: "doc", DatasetID: "ds", LazyllmDocID: "remote"}
	state := newDocumentProcessingState("ds", "doc", now)
	state.ParseStatus, state.IndexStatus = "running", "queued"
	task := orm.Task{ID: "submitted", DatasetID: "ds", DocID: "doc", TaskType: string(TaskTypeParse), LazyllmTaskID: "remote-task",
		BaseModel: orm.BaseModel{CreatedAt: now}, Ext: mustJSON(taskExt{ProcessingLevel: ProcessingLevelIndexed, ProcessingRevision: 1})}
	draft := orm.Task{ID: "draft", DatasetID: "ds", DocID: "doc", TaskType: string(TaskTypeReparse),
		BaseModel: orm.BaseModel{CreatedAt: now.Add(time.Second)}, Ext: mustJSON(taskExt{TaskState: string(TaskStateCreating)})}
	remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: task.LazyllmTaskID, DocID: "remote", KbID: "kb", Status: "WAITING", CreatedAt: now}
	for _, row := range []any{&document, &state, &task, &draft, &remote} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var paused atomic.Bool
	waitingRead, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	const callback = "test:pause-waiting-index-poll"
	if err := db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		rows, ok := tx.Statement.Dest.(*[]readonlyorm.LazyLLMDocServiceTaskRow)
		if ok && len(*rows) == 1 && (*rows)[0].Status == "WAITING" && paused.CompareAndSwap(false, true) {
			close(waitingRead)
			<-resume
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Query().Remove(callback)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	go func() {
		syncProcessingTaskStates(r, "ds")
		close(done)
	}()
	defer func() { close(resume); <-done }()
	select {
	case <-waitingRead:
	case <-time.After(2 * time.Second):
		t.Fatal("a newer unsubmitted draft masked the accepted index attempt")
	}
	if err := db.Model(&remote).Update("status", "SUCCESS").Error; err != nil {
		t.Fatal(err)
	}
	syncProcessingTaskStates(r, "ds")
	// Release the old snapshot before asserting the persisted result.
	resume <- struct{}{}
	<-done
	if err := db.Where("dataset_id = ? AND document_id = ?", "ds", "doc").Take(&state).Error; err != nil ||
		state.ParseStatus != "succeeded" || state.IndexStatus != "succeeded" {
		t.Fatalf("earlier poll overwrote terminal state: %+v %v", state, err)
	}
}
