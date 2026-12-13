package orm

import "testing"

func TestWorkflowAttemptCanonicalCancellation(t *testing.T) {
	db := MigrateTestDB(t, &WorkflowSessionStep{})
	step := WorkflowSessionStep{ID: "attempt", Status: "cancelled"}
	if err := db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.Model(&WorkflowSessionStep{}).Select("status").Where("id = ?", step.ID).Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored != "canceled" {
		t.Fatalf("new status=%s", stored)
	}
	// Simulate an old database without rewriting its terminal receipts.
	if err := db.Exec("UPDATE plugin_session_steps SET status = 'cancelled' WHERE id = ?", step.ID).Error; err != nil {
		t.Fatal(err)
	}
	var loaded WorkflowSessionStep
	if err := db.First(&loaded, "id = ?", step.ID).Error; err != nil {
		t.Fatal(err)
	}
	if loaded.Status != "canceled" {
		t.Fatalf("loaded status=%s", loaded.Status)
	}
}
