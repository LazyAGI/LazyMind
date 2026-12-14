package doc

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common/orm"
)

func TestProcessingPublicationRetriesSQLiteBusy(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", orm.DriverSQLite)
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "dataset", "dataset", "general_algo", "owner", now)
	base := orm.BaseModel{CreateUserID: "owner", CreatedAt: now, UpdatedAt: now}
	documents := []orm.Document{
		{ID: "doc-one", DatasetID: "dataset", ResourceVersion: 1, DisplayName: "one.txt", BaseModel: base},
		{ID: "doc-two", DatasetID: "dataset", ResourceVersion: 1, DisplayName: "two.txt", BaseModel: base},
	}
	tasks := []orm.Task{
		{ID: "task-one", DocID: "doc-one", DatasetID: "dataset", BaseModel: base},
		{ID: "task-two", DocID: "doc-two", DatasetID: "dataset", BaseModel: base},
	}
	if err := db.Create(&documents).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	documentUpdates := 0
	if err := db.Callback().Update().Before("gorm:update").Register("test:publication-sqlite-busy", func(tx *gorm.DB) {
		if tx.Statement.Table == "documents" {
			documentUpdates++
			if documentUpdates == 2 {
				_ = tx.AddError(errors.New("database is locked (517)"))
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	results := []addResultItem{
		{CoreTaskID: "task-one", DocID: "external-one", TaskID: "remote-one"},
		{CoreTaskID: "task-two", DocID: "external-two", TaskID: "remote-two"},
	}
	published, err := bindExternalBatchAddResults("dataset", tasks, documents, []documentExt{
		{StoredPath: "/one.txt"}, {StoredPath: "/two.txt"},
	}, results)
	if err != nil {
		t.Fatal(err)
	}
	if documentUpdates != 4 || len(published) != 2 {
		t.Fatalf("want one complete retry with two results, got %d updates and %d results", documentUpdates, len(published))
	}
	for _, result := range results {
		var task orm.Task
		if err := db.First(&task, "id = ?", result.CoreTaskID).Error; err != nil {
			t.Fatal(err)
		}
		if task.LazyllmTaskID != result.TaskID {
			t.Fatalf("task %s was bound to %q, want %q", task.ID, task.LazyllmTaskID, result.TaskID)
		}
	}
}

func TestProcessingPublicationRejectsDeletedMovedAndChangedOwnership(t *testing.T) {
	for _, change := range []string{"deleted document", "deleted dataset", "deleted task", "moved document", "version changed"} {
		t.Run(change, func(t *testing.T) {
			db := newDocumentTestDB(t)
			now := time.Now().UTC()
			seedDocumentServiceDatasetWithKBAndAlgo(t, db, "dataset", "dataset", "general_algo", "owner", now)
			document := orm.Document{ID: "doc", DatasetID: "dataset", ResourceVersion: 1, DisplayName: "source.txt", BaseModel: orm.BaseModel{CreateUserID: "owner", CreatedAt: now, UpdatedAt: now}}
			task := orm.Task{ID: "task", DocID: "doc", DatasetID: "dataset", BaseModel: document.BaseModel}
			if err := db.Create(&document).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&task).Error; err != nil {
				t.Fatal(err)
			}
			switch change {
			case "deleted document":
				db.Model(&orm.Document{}).Where("id = ?", document.ID).Update("deleted_at", now)
			case "deleted dataset":
				db.Model(&orm.Dataset{}).Where("id = ?", "dataset").Update("deleted_at", now)
			case "deleted task":
				db.Model(&task).Update("deleted_at", now)
			case "moved document":
				db.Model(&orm.Document{}).Where("id = ?", document.ID).Update("dataset_id", "other")
			case "version changed":
				db.Model(&orm.Document{}).Where("id = ?", document.ID).Update("resource_version", 2)
			}
			result, err := bindExternalBatchAddResults("dataset", []orm.Task{task}, []orm.Document{document}, []documentExt{{StoredPath: "/source.txt"}}, []addResultItem{{CoreTaskID: "task", DocID: "external", TaskID: "external-task"}})
			if err == nil || len(result) != 0 {
				t.Fatalf("stale publication reported success: %+v %v", result, err)
			}
			var stored orm.Task
			db.Where("id = ?", "task").Take(&stored)
			if stored.LazyllmTaskID != "" {
				t.Fatal("stale task published")
			}
		})
	}
}
