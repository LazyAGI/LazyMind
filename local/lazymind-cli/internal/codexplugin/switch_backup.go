package codexplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/pelletier/go-toml/v2"
)

// SwitchBackup keeps the source and native cache for this plugin only. The
// caller holds the Codex profile integration lock through install and recovery.
type SwitchBackup struct {
	directory          string
	profile            string
	config             []byte
	marketPath         string
	market             string
	marketHadPlugin    bool
	directories        []pluginDirectoryBackup
	previous           Installation
	previousRegistered bool
}

type pluginDirectoryBackup struct {
	live, saved string
}

func SaveSwitchBackup(profile string) (*SwitchBackup, error) {
	root, marketPath, err := Paths()
	if err != nil {
		return nil, err
	}
	market, err := readMarketplace(marketPath)
	if err != nil {
		return nil, err
	}
	config, err := os.ReadFile(filepath.Join(profile, "config.toml"))
	if err != nil {
		return nil, err
	}
	backup := &SwitchBackup{
		profile: profile, config: config, marketPath: marketPath, market: market["name"].(string),
	}
	backup.previous, err = Read()
	if err == nil {
		var document Configuration
		err = toml.Unmarshal(config, &document)
		backup.previousRegistered, _ = document.Registration(backup.previous.Marketplace)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// readMarketplace prepares the product entry in memory. Check the original
	// file to know whether rollback needs to remove an entry written by Install.
	marketData, err := os.ReadFile(marketPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		var original struct {
			Plugins []struct{ Name string }
		}
		if err := json.Unmarshal(marketData, &original); err != nil {
			return nil, err
		}
		for _, plugin := range original.Plugins {
			backup.marketHadPlugin = backup.marketHadPlugin || plugin.Name == Name
		}
	}
	backup.directory, err = os.MkdirTemp("", "lazymind-codex-switch-")
	if err != nil {
		return nil, err
	}
	cache := filepath.Join(profile, "plugins", "cache", backup.market, Name)
	for _, live := range []string{root, cache} {
		item := pluginDirectoryBackup{live: live}
		if info, statErr := os.Lstat(live); statErr == nil {
			if !info.IsDir() {
				backup.Close()
				return nil, fmt.Errorf("cannot back up Codex plugin directory %s", live)
			}
			item.saved = filepath.Join(backup.directory, fmt.Sprint(len(backup.directories)))
			if err := os.CopyFS(item.saved, os.DirFS(live)); err != nil {
				backup.Close()
				return nil, err
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			backup.Close()
			return nil, statErr
		}
		backup.directories = append(backup.directories, item)
	}
	return backup, nil
}

func (b *SwitchBackup) Close() { _ = os.RemoveAll(b.directory) }

func (b *SwitchBackup) PreviousHome() string {
	if b.previousRegistered {
		return b.previous.Home
	}
	return ""
}

func (b *SwitchBackup) Restore(home string) error {
	current, err := Read()
	if err == nil && current.Home == home && current.Profile == b.profile {
		for _, item := range b.directories {
			if err := item.restore(); err != nil {
				return err
			}
		}
		if !b.marketHadPlugin {
			if err := b.removeMarketEntry(); err != nil {
				return err
			}
		}
	} else if current != b.previous || err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("Codex plugin registration changed during the switch")
	}
	return b.restoreConfig()
}

func (b *SwitchBackup) removeMarketEntry() error {
	market, err := readMarketplace(b.marketPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(b.marketPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	entries := market["plugins"].([]any)
	for i, entry := range entries {
		if entry.(map[string]any)["name"] == Name {
			market["plugins"] = append(entries[:i], entries[i+1:]...)
			return writeJSON(b.marketPath, market)
		}
	}
	return nil
}

func (b *SwitchBackup) restoreConfig() error {
	path := filepath.Join(b.profile, "config.toml")
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var before, after map[string]any
	if err := toml.Unmarshal(b.config, &before); err != nil {
		return err
	}
	if err := toml.Unmarshal(body, &after); err != nil {
		return err
	}
	keys := map[string]string{"plugins": Name + "@" + b.market, "mcp_servers": "lazymind"}
	saved := make(map[string]any, len(keys))
	for group, key := range keys {
		saved[group] = takeConfigEntry(before, group, key)
		// The native plugin install never adds a standalone MCP entry. A new
		// entry written while Codex restarts belongs to the current config.
		table, _ := after[group].(map[string]any)
		if group != "mcp_servers" || table[key] == nil || reflect.DeepEqual(table[key], saved[group]) {
			takeConfigEntry(after, group, key)
		} else {
			delete(saved, group)
		}
	}
	if reflect.DeepEqual(before, after) {
		return writeAtomic(path, b.config)
	}
	for group, key := range keys {
		if value := saved[group]; value != nil {
			table, _ := after[group].(map[string]any)
			if table == nil {
				table = make(map[string]any)
				after[group] = table
			}
			table[key] = value
		}
	}
	body, err = toml.Marshal(after)
	if err != nil {
		return err
	}
	return writeAtomic(path, body)
}

func takeConfigEntry(config map[string]any, group, key string) any {
	table, _ := config[group].(map[string]any)
	value := table[key]
	delete(table, key)
	if len(table) == 0 {
		delete(config, group)
	}
	return value
}

func (b pluginDirectoryBackup) restore() error {
	if b.saved == "" {
		return os.RemoveAll(b.live)
	}
	staging, err := os.MkdirTemp(filepath.Dir(b.live), ".lazymind-restore-")
	if err != nil {
		return err
	}
	preserve := false
	defer func() {
		if !preserve {
			_ = os.RemoveAll(staging)
		}
	}()
	restore, displaced := filepath.Join(staging, "restore"), filepath.Join(staging, "displaced")
	if err := os.CopyFS(restore, os.DirFS(b.saved)); err != nil {
		return err
	}
	moveErr := os.Rename(b.live, displaced)
	if moveErr != nil && !errors.Is(moveErr, os.ErrNotExist) {
		return moveErr
	}
	if err := os.Rename(restore, b.live); err != nil {
		if moveErr == nil {
			rollbackErr := os.Rename(displaced, b.live)
			preserve = rollbackErr != nil
			return errors.Join(err, rollbackErr)
		}
		return err
	}
	return nil
}
