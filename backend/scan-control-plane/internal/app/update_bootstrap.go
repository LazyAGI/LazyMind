package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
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
