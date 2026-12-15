package paperlibrary

import (
	"encoding/json"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"lazymind/core/common/orm"
)

// BenchmarkSQLiteSnapshotStages is diagnostic. Measure the actual snapshot
// transaction and query callbacks separately from the filesystem and wire
// projection. BenchmarkSQLiteLibraryRead remains the end-to-end measurement.
func BenchmarkSQLiteSnapshotStages(b *testing.B) {
	b.Setenv("TEST_DB_DRIVER", "sqlite")
	b.Setenv("TEST_DB_DSN", "")
	db := orm.MigrateTestDB(b, legacyModels()...).DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	seedScaleLibrary(b, db, 10000)
	var queryStart time.Time
	elapsed := map[string]time.Duration{}
	if err := db.Callback().Query().Before("gorm:query").Register("bench:before", func(*gorm.DB) { queryStart = time.Now() }); err != nil {
		b.Fatal(err)
	}
	if err := db.Callback().Query().After("gorm:query").Register("bench:after", func(tx *gorm.DB) { elapsed[tx.Statement.Table] += time.Since(queryStart) }); err != nil {
		b.Fatal(err)
	}
	var storage, availability, encoding time.Duration
	for b.Loop() {
		docs := map[string]orm.Document{}
		var view View
		start := time.Now()
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			view, err = loadSnapshot(b.Context(), tx, "scale", "reader", nil, LoadOptions{OmitArchive: true, IncludeFolders: true}, docs)
			return err
		})
		if err != nil || len(view.Data.Papers) != 10000 {
			b.Fatalf("snapshot: %v", err)
		}
		middle := time.Now()
		files, err := originalAvailability(b.Context(), docs)
		if err != nil || len(files) != 10000 {
			b.Fatalf("probes: %v", err)
		}
		projected := time.Now()
		if _, err := json.Marshal(view); err != nil {
			b.Fatal(err)
		}
		storage += middle.Sub(start)
		availability += projected.Sub(middle)
		encoding += time.Since(projected)
	}
	report := func(key string, d time.Duration) {
		b.ReportMetric(float64(d.Nanoseconds())/float64(b.N)/1e6, "ms-"+key+"/op")
	}
	for table, d := range elapsed {
		report(table, d)
		storage -= d
	}
	report("snapshot-other", storage)
	report("file-probes", availability)
	report("json", encoding)
}
