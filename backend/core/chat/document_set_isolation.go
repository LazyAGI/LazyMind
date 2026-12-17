package chat

import "gorm.io/gorm"

// ExcludeDocumentSets keeps general-purpose conversation consumers from
// copying reader answers outside their source-bound history. A conversation
// owner alone cannot grant access to the documents (or their old bytes).
// Apply this to a conversations query before loading any histories.
func ExcludeDocumentSets(db *gorm.DB) *gorm.DB {
	return db.Where("COALESCE(source_type, '') <> ?", documentSetSource)
}
