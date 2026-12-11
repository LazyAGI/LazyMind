package migrate

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestAdaptiveAssessmentLeaseMigrationRoundTrip(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var db *sql.DB
			if driver == "postgres" {
				dsn := os.Getenv(migrationPostgresDSNEnv)
				if dsn == "" {
					t.Skip("requires disposable PostgreSQL")
				}
				db = createTemporaryPostgresDatabase(t, dsn, "adaptive_assessment_lease")
			} else {
				db = openRawSQLite(t, filepath.Join(t.TempDir(), "lease.db"))
			}
			if _, err := db.Exec(`CREATE TABLE workflow_adaptive_assessments(id TEXT PRIMARY KEY, session_id TEXT NOT NULL, task_id TEXT NOT NULL, phase TEXT NOT NULL);
CREATE UNIQUE INDEX uk_adaptive_assessment_task ON workflow_adaptive_assessments(session_id,task_id);
INSERT INTO workflow_adaptive_assessments VALUES('original','session','task','evaluating');`); err != nil {
				t.Fatal(err)
			}
			base := filepath.Join("..", "migrations", "dev_mode", "v0_3", "20261201022848_workflow_assessment_lease")
			for range 2 {
				execMigrationFileForDriver(t, db, base+".up.sql", driver)
				var version int64
				var boundary string
				var lease any
				if err := db.QueryRow(`SELECT claim_state_version,boundary_task_id,lease_expires_at FROM workflow_adaptive_assessments WHERE id='original'`).Scan(&version, &boundary, &lease); err != nil || version != 0 || boundary != "" || lease != nil {
					t.Fatalf("unsafe existing-row defaults: %d %q %v %v", version, boundary, lease, err)
				}
				if _, err := db.Exec(`UPDATE workflow_adaptive_assessments SET claim_state_version=7,boundary_task_id='boundary',lease_expires_at=CURRENT_TIMESTAMP WHERE id='original'`); err != nil {
					t.Fatal(err)
				}
				execMigrationFileForDriver(t, db, base+".down.sql", driver)
				var phase string
				if err := db.QueryRow(`SELECT phase FROM workflow_adaptive_assessments WHERE id='original'`).Scan(&phase); err != nil || phase != "evaluating" {
					t.Fatalf("rollback lost original assessment: %s %v", phase, err)
				}
				if _, err := db.Exec(`INSERT INTO workflow_adaptive_assessments VALUES('duplicate','session','task','evaluating')`); err == nil {
					t.Fatal("rollback lost task uniqueness")
				}
			}
		})
	}
}
