package asyncjob

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/orm"
)

// newRepoTestDB creates a SQLite test database.
func newRepoTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return orm.OpenTestDB(t).DB
}

// TestIsUniqueConflict detects duplicate/unique constraint errors.
func TestIsUniqueConflict(t *testing.T) {
	// nil
	if isUniqueConflict(nil) {
		t.Fatal("nil should not be unique conflict")
	}
	// "duplicate"
	if !isUniqueConflict(errors.New("duplicate key error")) {
		t.Fatal("duplicate should be detected")
	}
	// "unique constraint"
	if !isUniqueConflict(errors.New("UNIQUE constraint failed")) {
		t.Fatal("unique constraint should be detected")
	}
	// "unique violation"
	if !isUniqueConflict(errors.New("unique violation")) {
		t.Fatal("unique violation should be detected")
	}
	// generic error
	if isUniqueConflict(errors.New("generic error")) {
		t.Fatal("generic error should not be unique conflict")
	}
}

// TestWithUpdateLockSQLite returns the DB without locking clause for SQLite.
func TestWithUpdateLockSQLite(t *testing.T) {
	db := newRepoTestDB(t)
	result := withUpdateLock(db)
	if result == nil {
		t.Fatal("should return non-nil db for SQLite")
	}
}

// TestWithClaimLockSQLite returns the DB without locking clause for SQLite.
func TestWithClaimLockSQLite(t *testing.T) {
	db := newRepoTestDB(t)
	result := withClaimLock(db)
	if result == nil {
		t.Fatal("should return non-nil db for SQLite")
	}
}

// seedStaleJob inserts a terminal async job row that still occupies the unique
// (job_type, idempotency_key) index.
func seedStaleJob(t *testing.T, db *gorm.DB, jobType, idempotencyKey, status string) *orm.AsyncJob {
	t.Helper()
	now := time.Now().UTC()
	row := &orm.AsyncJob{
		ID:               "job_stale_" + status,
		JobType:          jobType,
		Status:           status,
		IdempotencyKey:   idempotencyKey,
		PayloadJSON:      json.RawMessage(`{"old":true}`),
		ErrorCode:        "old_error",
		ErrorMessage:     "old error message",
		ErrorDetailsJSON: json.RawMessage(`{"old":true}`),
		ResultJSON:       json.RawMessage(`{"old":true}`),
		ProgressCurrent:  7,
		ProgressTotal:    9,
		AttemptCount:     2,
		MaxAttempts:      2,
		NextRunAt:        now,
		LockedBy:         "old-worker",
		LockUntil:        &now,
		StartedAt:        &now,
		FinishedAt:       &now,
		HeartbeatAt:      &now,
		CreateUserID:     "old-user",
		CreateUserName:   "Old User",
		CreatedAt:        now.Add(-time.Hour),
		UpdatedAt:        now,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("seed stale job: %v", err)
	}
	return row
}

func TestEnqueueReusesFailedJob(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.retry", "key-1", string(StatusFailed))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.retry",
		IdempotencyKey: "key-1",
		ResourceType:   "resource",
		ResourceID:     "r-new",
		Payload:        map[string]string{"hello": "world"},
		MaxAttempts:    3,
		CreateUserID:   "u-new",
		CreateUserName: "User New",
	})
	if err != nil {
		t.Fatalf("enqueue after failed job: %v", err)
	}
	if job.ID != seed.ID {
		t.Fatalf("expected same job id %s, got %s", seed.ID, job.ID)
	}
	if job.Status != string(StatusPending) {
		t.Fatalf("status = %q, want pending", job.Status)
	}
	if job.AttemptCount != 0 || job.MaxAttempts != 3 {
		t.Fatalf("attempts = %d, max = %d, want 0/3", job.AttemptCount, job.MaxAttempts)
	}
	if job.ErrorCode != "" || job.ErrorMessage != "" || job.ErrorDetailsJSON != nil || job.ResultJSON != nil {
		t.Fatalf("terminal fields not cleared: %+v", job)
	}
	if job.StartedAt != nil || job.FinishedAt != nil || job.HeartbeatAt != nil || job.LockUntil != nil {
		t.Fatalf("execution fields not cleared: %+v", job)
	}
	if job.ProgressCurrent != 0 || job.ProgressTotal != 0 {
		t.Fatalf("progress not reset: %d/%d", job.ProgressCurrent, job.ProgressTotal)
	}
	if job.ResourceID != "r-new" || job.CreateUserID != "u-new" || job.LockedBy != "" {
		t.Fatalf("resource/user fields not refreshed: %+v", job)
	}
	if !job.CreatedAt.Truncate(time.Microsecond).Equal(seed.CreatedAt.Truncate(time.Microsecond)) {
		t.Fatalf("created_at changed: %v -> %v", seed.CreatedAt.Truncate(time.Microsecond), job.CreatedAt.Truncate(time.Microsecond))
	}
	var payload map[string]string
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["hello"] != "world" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).
		Where("job_type = ? AND idempotency_key = ?", "test.retry", "key-1").
		Count(&count).Error; err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 row for the key, got %d", count)
	}
}

func TestEnqueueReusesCanceledJob(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.retry", "key-1", string(StatusCanceled))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.retry",
		IdempotencyKey: "key-1",
		Payload:        map[string]string{"hello": "world"},
		CreateUserID:   "u-new",
	})
	if err != nil {
		t.Fatalf("enqueue after canceled job: %v", err)
	}
	if job.ID != seed.ID || job.Status != string(StatusPending) || job.AttemptCount != 0 {
		t.Fatalf("canceled job not reset: %+v", job)
	}
	if job.ErrorMessage != "" || job.FinishedAt != nil {
		t.Fatalf("terminal fields not cleared: %+v", job)
	}
}

func TestCancelResourceJobsCancelsActiveJobs(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	now := time.Now().UTC()
	lockUntil := now.Add(time.Minute)
	rows := []orm.AsyncJob{
		{ID: "job_pending", JobType: "test.cancel", Status: string(StatusPending), ResourceType: "draft", ResourceID: "d1", MaxAttempts: 3, NextRunAt: now, CreatedAt: now, UpdatedAt: now},
		{ID: "job_running", JobType: "test.cancel", Status: string(StatusRunning), ResourceType: "draft", ResourceID: "d1", MaxAttempts: 3, NextRunAt: now, LockedBy: "worker", LockUntil: &lockUntil, CreatedAt: now, UpdatedAt: now},
		{ID: "job_other", JobType: "test.cancel", Status: string(StatusPending), ResourceType: "draft", ResourceID: "d2", MaxAttempts: 3, NextRunAt: now, CreatedAt: now, UpdatedAt: now},
	}
	for i := range rows {
		if err := db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("create job %s: %v", rows[i].ID, err)
		}
	}

	affected, err := CancelResourceJobs(context.Background(), db, "test.cancel", "draft", "d1", "user stopped")
	if err != nil {
		t.Fatalf("cancel resource jobs: %v", err)
	}
	if affected != 2 {
		t.Fatalf("affected = %d, want 2", affected)
	}
	for _, id := range []string{"job_pending", "job_running"} {
		var got orm.AsyncJob
		if err := db.First(&got, "id = ?", id).Error; err != nil {
			t.Fatalf("load job %s: %v", id, err)
		}
		if got.Status != string(StatusCanceled) || got.ErrorCode != ErrorCodeCanceled || got.ErrorMessage != "user stopped" || got.LockedBy != "" || got.LockUntil != nil || got.FinishedAt == nil {
			t.Fatalf("job %s not canceled cleanly: %+v", id, got)
		}
	}
	var other orm.AsyncJob
	if err := db.First(&other, "id = ?", "job_other").Error; err != nil {
		t.Fatalf("load other job: %v", err)
	}
	if other.Status != string(StatusPending) {
		t.Fatalf("other job should stay pending: %+v", other)
	}
}

func TestEnqueueCreatesNewJobWhenKeyFree(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.retry", "key-other", string(StatusFailed))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.retry",
		IdempotencyKey: "key-new",
		Payload:        map[string]string{"hello": "world"},
		CreateUserID:   "u-new",
	})
	if err != nil {
		t.Fatalf("enqueue with fresh key: %v", err)
	}
	if job.ID == seed.ID {
		t.Fatalf("expected a new job id, reused %s", seed.ID)
	}
	if job.Status != string(StatusPending) {
		t.Fatalf("status = %q, want pending", job.Status)
	}
}

// TestEnqueueReusesSucceededJobByDefault verifies the default behavior keeps
// reusing a previously succeeded job for the same idempotency key.
func TestEnqueueReusesSucceededJobByDefault(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.batch", "key-1", string(StatusSucceeded))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.batch",
		IdempotencyKey: "key-1",
		Payload:        map[string]string{"hello": "world"},
		CreateUserID:   "u-new",
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if job.ID != seed.ID {
		t.Fatalf("expected reused job %s, got %s", seed.ID, job.ID)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).
		Where("job_type = ? AND idempotency_key = ?", "test.batch", "key-1").
		Count(&count).Error; err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 row for the key, got %d", count)
	}
}

// TestEnqueueSkipSucceededRetiresAndCreatesFreshJob verifies that
// SkipSucceeded retires the succeeded history row (its idempotency key is
// released so the row is kept) and creates a fresh pending job.
func TestEnqueueSkipSucceededRetiresAndCreatesFreshJob(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.batch", "key-1", string(StatusSucceeded))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.batch",
		IdempotencyKey: "key-1",
		Payload:        map[string]string{"hello": "world"},
		CreateUserID:   "u-new",
		SkipSucceeded:  true,
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if job.ID == seed.ID {
		t.Fatalf("expected a fresh job, reused succeeded %s", seed.ID)
	}
	if job.Status != string(StatusPending) {
		t.Fatalf("status = %q, want pending", job.Status)
	}

	var retired orm.AsyncJob
	if err := db.First(&retired, "id = ?", seed.ID).Error; err != nil {
		t.Fatalf("load retired job: %v", err)
	}
	wantKey := "completed-job:" + seed.ID
	if retired.IdempotencyKey != wantKey {
		t.Fatalf("retired idempotency_key = %q, want %q", retired.IdempotencyKey, wantKey)
	}
	if retired.Status != string(StatusSucceeded) {
		t.Fatalf("retired job status changed to %q", retired.Status)
	}

	var count int64
	if err := db.Model(&orm.AsyncJob{}).
		Where("job_type = ? AND idempotency_key = ?", "test.batch", "key-1").
		Count(&count).Error; err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected the fresh job to hold the key, got %d rows", count)
	}
}

func TestEnqueueSkipSucceededWithNearLimitKeyCanRetryRepeatedly(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	key := strings.Repeat("b", 123) // bibliography's three resource IDs nearly fill varchar(128)
	seedStaleJob(t, db, "academic.bibliography_completion", key, string(StatusSucceeded))
	for attempt := 0; attempt < 2; attempt++ {
		job, err := Enqueue(context.Background(), db, EnqueueRequest{
			JobType: "academic.bibliography_completion", IdempotencyKey: key,
			Payload: map[string]string{"paper_id": "paper"}, SkipSucceeded: true,
		})
		if err != nil || job.IdempotencyKey != key {
			t.Fatalf("retry %d: job=%+v err=%v", attempt, job, err)
		}
		if err := db.Model(job).Update("status", string(StatusSucceeded)).Error; err != nil {
			t.Fatal(err)
		}
	}
	var jobs []orm.AsyncJob
	if err := db.Order("created_at,id").Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("expected two archived jobs and one fresh job, got %d", len(jobs))
	}
	for _, job := range jobs {
		if len(job.IdempotencyKey) > 128 {
			t.Fatalf("archived key exceeds database limit: %d", len(job.IdempotencyKey))
		}
	}
}

// TestEnqueueSkipSucceededStillReusesActiveJob verifies that SkipSucceeded
// keeps deduplicating pending/running jobs so a concurrent duplicate request
// cannot start two batches.
func TestEnqueueSkipSucceededStillReusesActiveJob(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	seed := seedStaleJob(t, db, "test.batch", "key-1", string(StatusPending))

	job, err := Enqueue(context.Background(), db, EnqueueRequest{
		JobType:        "test.batch",
		IdempotencyKey: "key-1",
		Payload:        map[string]string{"hello": "world"},
		CreateUserID:   "u-new",
		SkipSucceeded:  true,
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if job.ID != seed.ID {
		t.Fatalf("expected the active job to be reused, got %s", job.ID)
	}
}

func TestEnqueueParticipatesInImmediateTransaction(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	rollback := errors.New("test rollback")
	err := common.ImmediateTransactionWithSQLiteBusyRetry(t.Context(), db, func(tx *gorm.DB) error {
		first, err := EnqueueInTransaction(t.Context(), tx, EnqueueRequest{JobType: "fixture", IdempotencyKey: "same", Payload: map[string]any{}})
		if err != nil {
			return err
		}
		second, err := EnqueueInTransaction(t.Context(), tx, EnqueueRequest{JobType: "fixture", IdempotencyKey: "same", Payload: map[string]any{}})
		if err != nil {
			return err
		}
		if first.ID != second.ID {
			t.Fatal("transactional enqueue lost idempotency")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("transaction failed before deliberate rollback: %v", err)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("enqueue escaped caller rollback")
	}
}

// A worker can commit between Enqueue's idempotency read and its insert. SQLite
// must retry that entire transaction with a fresh WAL snapshot, not lose the job.
func TestEnqueueSurvivesConcurrentWriter(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	var wrote atomic.Bool
	if err := db.Callback().Query().After("gorm:query").Register("test:enqueue_writer", func(tx *gorm.DB) {
		if tx.Statement.Table != "async_jobs" || !wrote.CompareAndSwap(false, true) {
			return
		}
		tx.AddError(db.Create(&orm.AsyncJob{ID: "other-worker", JobType: "fixture", Status: "succeeded", IdempotencyKey: "other"}).Error)
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Callback().Query().Remove("test:enqueue_writer") })
	req := EnqueueRequest{JobType: "fixture", IdempotencyKey: "projection", Payload: map[string]string{"session": "owned"}}
	job, err := Enqueue(t.Context(), db, req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Enqueue(t.Context(), db, req)
	if err != nil || again.ID != job.ID {
		t.Fatalf("retry lost idempotency: %v %v", again, err)
	}
	var persisted orm.AsyncJob
	if err := db.Where("id = ?", job.ID).Take(&persisted).Error; err != nil {
		t.Fatal(err)
	}
	if !wrote.Load() || persisted.Status != "pending" || string(persisted.PayloadJSON) != `{"session":"owned"}` {
		t.Fatalf("job was lost or changed after writer contention: %+v", persisted)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("expected one projection and one competing write, got %d: %v", count, err)
	}
}

func TestEnqueueSurvivesConcurrentDatabaseWrite(t *testing.T) {
	db := orm.MigrateTestDB(t, &orm.AsyncJob{}).DB
	wrote := false
	if err := db.Callback().Create().Before("gorm:create").Register("test:concurrent_enqueue_write", func(tx *gorm.DB) {
		row, ok := tx.Statement.Dest.(*orm.AsyncJob)
		if !ok || row.JobType != "test.enqueue" || wrote {
			return
		}
		wrote = true
		// Advance SQLite's WAL after Enqueue has read its idempotency snapshot,
		// as the background job runner can do before the pending row is inserted.
		now := time.Now().UTC()
		tx.AddError(db.Create(&orm.AsyncJob{
			ID: "concurrent-writer", JobType: "test.other", Status: string(StatusPending),
			IdempotencyKey: "other", PayloadJSON: json.RawMessage(`{}`), MaxAttempts: 1,
			NextRunAt: now, CreatedAt: now, UpdatedAt: now,
		}).Error)
	}); err != nil {
		t.Fatal(err)
	}
	req := EnqueueRequest{JobType: "test.enqueue", IdempotencyKey: "projection", Payload: map[string]string{"session": "paused"}}
	job, err := Enqueue(t.Context(), db, req)
	if !wrote {
		t.Fatal("concurrent write did not run")
	}
	if err != nil {
		t.Fatalf("enqueue lost the job after a concurrent write: %v", err)
	}
	replayed, err := Enqueue(t.Context(), db, req)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != job.ID || job.Status != string(StatusPending) {
		t.Fatalf("enqueue must persist one pending job and reuse it: first=%+v replayed=%+v", job, replayed)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected one projection and one independent writer, got %d jobs", count)
	}
}
