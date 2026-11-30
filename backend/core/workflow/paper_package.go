package workflow

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
)

const paperPackageSnapshotFile = "paper-source.json"

func paperPackagePoolSlot(slot string) string {
	switch slot {
	case "write_document_document":
		return "write_document_pool"
	case "revise_document_document":
		return "revise_document_pool"
	case "redrawn_manuscript_document":
		return "data_analysis_pool"
	default:
		return ""
	}
}

func readPaperPackageSnapshot(directory, sourceHash string) (string, error) {
	raw, err := readImageExportCache(filepath.Join(directory, paperPackageSnapshotFile))
	var markdown string
	if err != nil || imageExportHash(raw) != sourceHash || json.Unmarshal(raw, &markdown) != nil || strings.TrimSpace(markdown) == "" {
		return "", errors.New("paper export snapshot unavailable")
	}
	return markdown, nil
}

func writePaperPackageDocuments(archive *zip.Writer, markdown string, images []imageExportSource, items []DocumentImageExportItem) error {
	paths := make(map[string]string, len(images))
	for i, source := range images {
		for _, reference := range source.References {
			paths[reference] = "figures/" + items[i].Filename
		}
	}
	document, references, err := paperPackageMarkdown(markdown, paths)
	if err != nil {
		return err
	}
	entry, err := archive.Create("paper.md")
	if err != nil {
		return err
	}
	if _, err = io.WriteString(entry, document); err != nil || references == "" {
		return err
	}
	entry, err = archive.Create("references/references.md")
	if err != nil {
		return err
	}
	_, err = io.WriteString(entry, references)
	return err
}
