package orm

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestStringIDSetPostgresDryRun(t *testing.T) {
	// No DSN, real connection or migration. Verify the final driver arguments.
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: &sql.DB{}}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 70000)
	for i := range ids {
		ids[i] = fmt.Sprintf("id-%05d", i)
	}
	copy(ids, []string{"", "1", "01", "蘋果🍎", "?", "a&b", "x') OR 1=1 --", "\\", "1", "a\nb"})
	for _, n := range []int{0, 2, 10000, 32767} {
		if !reflect.DeepEqual(StringIDSet(db, ids[:n]), ids[:n]) {
			t.Fatalf("changed ordinary list of %d elements", n)
		}
	}
	for _, n := range []int{32768, 65533, 65535, len(ids)} {
		keys := StringIDSet(db, ids[:n])
		var states []AcademicUserPaperState
		var items []PaperImportItem
		var jobs []AsyncJob
		for _, q := range []*gorm.DB{
			db.Where("user_id=? AND dataset_id=? AND paper_id IN ?", "reader", "dataset", keys).Find(&states),
			db.Where("library_paper_id IN ? AND status IN ?", keys, []string{"succeeded", "skipped"}).Find(&items),
			db.Where("job_type=? AND resource_type=? AND resource_id IN ?", "type", "document_pdf_ir", keys).Find(&jobs),
		} {
			stmt := q.Statement
			if q.Error != nil || len(stmt.Vars) != 3 || !strings.Contains(stmt.SQL.String(), " IN (SELECT json_array_elements_text(CAST($") || strings.Contains(stmt.SQL.String(), "OR 1=1") {
				t.Fatalf("%d IDs: params=%d SQL=%.250s err=%v", n, len(stmt.Vars), stmt.SQL.String(), q.Error)
			}
			found := false
			for _, arg := range stmt.Vars {
				raw, ok := arg.(string)
				if !ok || !strings.HasPrefix(raw, "[") {
					continue
				}
				var decoded []string
				if err := json.Unmarshal([]byte(raw), &decoded); err != nil || !reflect.DeepEqual(decoded, ids[:n]) {
					t.Fatalf("changed identifiers: %v", err)
				}
				found = true
			}
			if !found {
				t.Fatal("missing ID parameter")
			}
		}
	}
	for _, bad := range []string{"a\x00b", "\xff"} {
		ids[0] = bad
		if !reflect.DeepEqual(StringIDSet(db, ids), ids) {
			t.Fatal("silently remapped invalid text")
		}
	}
}
