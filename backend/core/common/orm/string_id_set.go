package orm

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

// StringIDSet is the right-hand operand of "IN ?" on a string column.
// Leave ordinary queries unchanged. Large SQLite bindings are quadratic;
// PostgreSQL's extended protocol rejects more than 65535 parameters.
// Keep room for other predicates and bind the selected IDs once, without
// interpolating values or splitting a read into multiple snapshots.
func StringIDSet(db *gorm.DB, ids []string) any {
	if len(ids) < 512 {
		return ids
	}
	var subquery string
	switch db.Dialector.Name() {
	case DriverSQLite:
		subquery = "(SELECT value FROM json_each(?))"
	case DriverPostgres:
		if len(ids) < 32768 {
			return ids
		}
		subquery = "(SELECT json_array_elements_text(CAST(? AS json)))"
	default:
		return ids
	}
	// JSON replaces malformed UTF-8, and JSON1 may truncate at NUL. Never
	// silently turn an invalid ID into a different document's identity.
	for _, id := range ids {
		if !utf8.ValidString(id) || strings.IndexByte(id, 0) >= 0 {
			return ids
		}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return ids
	}
	return gorm.Expr(subquery, string(raw))
}
