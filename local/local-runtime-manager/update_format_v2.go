package main

import (
	"context"
	_ "embed"
	"os"
	"slices"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

//go:embed update-format-v2.json
var updateFormatRecipe []byte

// V2 binds storage locations. Each service owns its schema and migration history.
func inspectStoredUpdateFormat(ctx context.Context, storage *UpdateStorageSnapshot, ragDisabled bool) (string, bool, error) {
	var optional []string
	if ragDisabled {
		optional = []string{"scan", "scan-state"}
	}
	profile, err := inspectStorageWithOptionalScan(ctx, storage, optional)
	// Only the service migration runner decides whether its database is dirty.
	return profile, false, err
}

func recordedOptionalDatabases(record *desktopupdate.NativeRecord, storage *UpdateStorageSnapshot) []string {
	if len(record.WantedComponents) != 0 {
		return storage.OptionalAbsent
	}
	if !record.SourceHadRAG {
		return []string{"scan", "scan-state"}
	}
	return nil
}

func inspectRecordedUpdateFormat(ctx context.Context, record *desktopupdate.NativeRecord) (string, error) {
	storage := nativeStorageSnapshot(record)
	return inspectStorageWithOptionalScan(ctx, storage, recordedOptionalDatabases(record, storage))
}

func inspectStorageWithOptionalScan(ctx context.Context, storage *UpdateStorageSnapshot, optional []string) (string, error) {
	if storage == nil || storage.Version != 2 || len(storage.Databases) != len(updateDatabaseFamilies) || storage.SegmentStore != "SQLiteStore" {
		return "", updateStateFailure("unsupported_storage")
	}
	seen := map[string]bool{}
	for _, family := range updateDatabaseFamilies {
		file, err := boundUpdateDatabasePath(storage.Databases[family], family, slices.Contains(optional, family), seen)
		if err != nil {
			return "", err
		}
		if file != "" {
			if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
				return "", updateStateFailure("data_unknown")
			}
		}
	}
	return desktopupdate.ServiceMigrationProfile(), ctx.Err()
}

func measuredComponentMetadata(paths RuntimePaths, components map[string]string) (map[string]desktopupdate.ComponentDescriptor, error) {
	result := map[string]desktopupdate.ComponentDescriptor{}
	if len(components) == 0 {
		return result, nil
	}
	catalog, err := loadPythonComponentCatalogForUpdate(paths)
	if err != nil || catalog == nil {
		return nil, updateStateFailure("component_state_unknown")
	}
	for id, revision := range components {
		e := catalog.Components[id]
		if e.Revision != revision {
			return nil, updateStateFailure("component_state_unknown")
		}
		result[id] = desktopupdate.ComponentDescriptor{ID: id, Revision: e.Revision, SHA256: e.SHA256, Tag: e.Tag, PythonABI: e.PythonABI, BaseFingerprint: e.BaseFingerprint, Packages: e.Packages, Platform: e.Platform, Arch: e.Arch}
	}
	return result, nil
}
