package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type updateBootstrapContext struct {
	TransactionID, Owner string
	Databases            map[string]string
}

func loadUpdateBootstrap(tx, owner, raw string) (*updateBootstrapContext, error) {
	if tx == "" && owner == "" && raw == "" {
		return nil, nil
	}
	decoded, err := hex.DecodeString(tx)
	if err != nil || len(decoded) != 16 || len(tx) != 32 || owner == "" || len(owner) > 256 || len(raw) > 256*1024 {
		return nil, errors.New("update_bootstrap_invalid")
	}
	var storage struct {
		Version   int
		Databases map[string]string
	}
	if json.Unmarshal([]byte(raw), &storage) != nil || storage.Version != 2 {
		return nil, errors.New("update_bootstrap_invalid")
	}
	return &updateBootstrapContext{tx, owner, storage.Databases}, nil
}

func (b *updateBootstrapContext) forwardMigration() bool {
	return b != nil && os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_FORWARD") == "1"
}

func loadCoreBootstrap() (*updateBootstrapContext, error) {
	b, err := loadUpdateBootstrap(os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION"), os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_OWNER"), os.Getenv("LAZYMIND_UPDATE_BOOTSTRAP_STORAGE"))
	if err != nil {
		return nil, err
	}
	if b != nil && os.Getenv("LAZYMIND_RUNTIME_MODE") != "local" {
		return nil, errors.New("update_bootstrap_invalid")
	}
	if b != nil {
		dsn := os.Getenv("ACL_DB_DSN")
		if os.Getenv("ACL_DB_DRIVER") != "sqlite" || !filepath.IsAbs(b.Databases["core"]) ||
			(dsn != "sqliteproxy://core" && filepath.Clean(dsn) != filepath.Clean(b.Databases["core"])) {
			return nil, errors.New("update_bootstrap_invalid")
		}
		statePath := os.Getenv("LAZYMIND_STATE_SQLITE_PATH")
		if statePath == "" {
			statePath = filepath.Join(os.Getenv("LAZYMIND_STATE_SQLITE_DIR"), "core_state.db")
		}
		if !filepath.IsAbs(statePath) || filepath.Clean(statePath) != filepath.Clean(b.Databases["core-state"]) {
			return nil, errors.New("update_bootstrap_invalid")
		}
	}
	return b, nil
}
