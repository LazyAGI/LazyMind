package doc

import (
	"encoding/json"
	"io"
	"os"

	"lazymind/core/pdfir"
)

// Only a read-scoped supplement. Never split or renumber the canonical blocks
// used by notes, table links and previously saved reading positions.
type evidenceRegion struct {
	Parent string `json:"parent_block_id"`
	Page   int    `json:"page"`
	Text   string `json:"text"`
}

func (s *pdfIRResponse) addEvidencePages() {
	if s.Status != "ready" || s.Document == nil || s.SourceSHA256 == "" || s.SourceSHA256 != s.Document.SourceSHA256 {
		return
	}
	regionsForSource := s.sourceRegions()
	// Do not expose table or image claims based on the containing paragraph.
	var regions []evidenceRegion
	for _, r := range regionsForSource {
		if r.Kind == "body_text" {
			regions = append(regions, evidenceRegion{Parent: r.ParentBlockID, Page: r.Page, Text: r.Text})
		}
	}
	if len(regions) == 0 {
		return
	}
	candidate := *s
	candidate.EvidencePages = regions
	if encoded, err := json.Marshal(candidate); err == nil && int64(len(encoded)) <= pdfIRMaxArtifactBytes {
		s.EvidencePages = regions
	}
}

func (s *pdfIRResponse) sourceRegions() []pdfir.SourceRegion {
	raw := s.Artifact.archive
	if raw == nil {
		f, err := os.Open(s.Artifact.RawPath)
		if err != nil {
			return nil
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, pdfir.MaxArchiveBytes+1))
		if err != nil || int64(len(raw)) > pdfir.MaxArchiveBytes {
			return nil
		}
	}
	precise, err := pdfir.ProjectSourcePrecision(*s.Document, raw)
	if err != nil {
		return nil
	}
	if precise.Precision == nil {
		return nil
	}
	return precise.Precision.Regions
}
