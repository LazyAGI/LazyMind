package paperlibrary

import (
	"encoding/json"
	"errors"
	"math"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// ValidNoteSource applies the same geometry and size bounds to live and restored notes.
func ValidNoteSource(source *NoteSource) bool {
	if source == nil {
		return true
	}
	if !ValidID(source.AttachmentID) || strings.TrimSpace(source.AttachmentID) != source.AttachmentID || source.Page < 1 || source.Page > 100000 || len(source.Quote) > 64<<10 || len(source.Rects) > 50 {
		return false
	}
	switch source.Color {
	case "", "red", "orange", "yellow", "green", "blue", "indigo", "purple", "rainbow":
	default:
		return false
	}
	validRect := func(rect [4]float64, maximum float64) bool {
		for _, coordinate := range rect {
			if math.IsNaN(coordinate) || math.IsInf(coordinate, 0) || coordinate < 0 || coordinate > maximum {
				return false
			}
		}
		return rect[0] < rect[2] && rect[1] < rect[3]
	}
	for _, rect := range source.Rects {
		if !validRect(rect, 1) {
			return false
		}
	}
	return source.BBox == nil || validRect(*source.BBox, 100000)
}

// A backup can legitimately omit a detached PDF. Keep its historical quote
// and coordinates, but never associate them with another paper's attachment.
func snapshotNoteSource(tx *gorm.DB, dataset, paper string, raw json.RawMessage, historical, legacy bool) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "{}", nil
	}
	var source NoteSource
	if err := json.Unmarshal(raw, &source); err != nil || !ValidNoteSource(&source) {
		if legacy || string(raw) == "{}" {
			return "{}", nil
		}
		return "", errors.New("invalid note source")
	}
	var attachment orm.PaperLibraryAttachment
	err := tx.Where("dataset_id=? AND id=?", dataset, source.AttachmentID).Take(&attachment).Error
	if err != nil && !(historical && errors.Is(err, gorm.ErrRecordNotFound)) {
		return "", err
	}
	if err == nil && (attachment.PaperID != paper || attachment.Kind != "pdf") {
		return "", errors.New("note source belongs to a different paper or is not a PDF")
	}
	return string(rawJSON(source)), nil
}
