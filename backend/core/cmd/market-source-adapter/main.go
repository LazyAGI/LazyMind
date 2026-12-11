// market-source-adapter materializes a catalog item's already unpacked local snapshot.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
	"lazymind/core/knowledge_market/source"
)

type catalogItem struct {
	ID      string         `yaml:"id"`
	Adapter string         `yaml:"source_adapter"`
	Options source.Options `yaml:"source_options"`
}

type document struct {
	Path       string `json:"path"`
	SourcePath string `json:"source_path"`
	Title      string `json:"title"`
}

type report struct {
	Documents []document `json:"documents"`
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("market-source-adapter", flag.ContinueOnError)
	catalog := flags.String("catalog", "", "knowledge market catalog YAML file")
	itemID := flags.String("item-id", "", "catalog item ID")
	sourceDir := flags.String("source-dir", "", "fixed, already unpacked local source snapshot")
	outputDir := flags.String("output-dir", "", "new directory for adapted files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *catalog == "" || *itemID == "" || *sourceDir == "" || *outputDir == "" || flags.NArg() != 0 {
		return errors.New("--catalog, --item-id, --source-dir and --output-dir are required")
	}
	item, err := loadItem(*catalog, *itemID)
	if err != nil {
		return err
	}
	adapter, err := source.New(item.Adapter, item.Options)
	if err != nil {
		return err
	}
	if adapter == nil {
		return fmt.Errorf("catalog item %q has no source adapter", item.ID)
	}
	if adapter.ID() == source.AdapterGenericTabular {
		fields, _ := item.Options["stable_id_fields"].([]any)
		if len(fields) == 0 {
			return errors.New("tabular prebuilt publication requires stable_id_fields")
		}
	}
	input, output, err := snapshotPaths(*sourceDir, *outputDir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(input)
	if err != nil {
		return err
	}
	defer root.Close()

	files, err := snapshotFiles(ctx, root.FS())
	if err != nil {
		return err
	}
	files = source.Filter(files, adapter)
	if len(files) == 0 {
		return errors.New("no source files matched the catalog adapter")
	}
	work, err := os.MkdirTemp(filepath.Dir(output), ".market-source-adapter-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	staged := filepath.Join(work, "snapshot")
	originals := make(map[string]bool, len(files))
	for i := range files {
		file := &files[i]
		digest := sha256.New()
		file.Size, err = copyFile(root, file.Path, filepath.Join(staged, filepath.FromSlash(file.Path)), digest)
		if err != nil {
			return err
		}
		file.SHA256 = hex.EncodeToString(digest.Sum(nil))
		originals[file.Path] = true
	}
	units, err := adapter.Materialize(ctx, staged, files)
	if err != nil {
		return err
	}
	if len(units) == 0 {
		return errors.New("the catalog adapter produced no documents")
	}
	resultDir := filepath.Join(work, "adapted")
	result, err := exportDocuments(staged, resultDir, adapter.ID(), units, originals)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := requireMissing(output); err != nil {
		return err
	}
	if err := json.NewEncoder(stdout).Encode(result); err != nil {
		return err
	}
	return os.Rename(resultDir, output)
}

func loadItem(filename, itemID string) (catalogItem, error) {
	var catalog struct {
		Items []catalogItem `yaml:"knowledge_market_items"`
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return catalogItem{}, err
	}
	if err := yaml.Unmarshal(data, &catalog); err != nil {
		return catalogItem{}, err
	}
	var selected catalogItem
	for _, item := range catalog.Items {
		if strings.TrimSpace(item.ID) != itemID {
			continue
		}
		if selected.ID != "" {
			return catalogItem{}, fmt.Errorf("duplicate catalog item %q", itemID)
		}
		selected = item
	}
	if selected.ID == "" {
		return catalogItem{}, fmt.Errorf("unknown catalog item %q", itemID)
	}
	return selected, nil
}

func snapshotPaths(sourceDir, outputDir string) (string, string, error) {
	info, err := os.Lstat(filepath.Clean(sourceDir))
	if err != nil {
		return "", "", err
	}
	if !info.IsDir() {
		return "", "", errors.New("source-dir must be a directory, not a symbolic link")
	}
	input, err := absoluteRealPath(sourceDir)
	if err != nil {
		return "", "", err
	}
	outputDir = filepath.Clean(outputDir)
	parent, err := absoluteRealPath(filepath.Dir(outputDir))
	if err != nil {
		return "", "", err
	}
	output := filepath.Join(parent, filepath.Base(outputDir))
	if relative, err := filepath.Rel(input, output); err == nil && filepath.IsLocal(relative) {
		return "", "", errors.New("output-dir must be outside the source snapshot")
	}
	return input, output, requireMissing(output)
}

func absoluteRealPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func requireMissing(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("output-dir already exists")
	}
	return nil
}

func snapshotFiles(ctx context.Context, root fs.FS) ([]source.FileEntry, error) {
	var files []source.FileEntry
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if entry.IsDir() && strings.EqualFold(entry.Name(), ".git") {
			return fs.SkipDir
		}
		if !safeRelativePath(name) || strings.HasPrefix(strings.ToLower(name), ".ingest_") {
			return fmt.Errorf("unsafe source path %q", name)
		}
		if !entry.IsDir() {
			if !entry.Type().IsRegular() {
				return fmt.Errorf("source path %q is not a regular file", name)
			}
			files = append(files, source.FileEntry{Path: name})
		}
		return nil
	})
	return files, err
}

func exportDocuments(staged, destination, adapterID string, units []source.IngestUnit, originals map[string]bool) (report, error) {
	root, err := os.OpenRoot(staged)
	if err != nil {
		return report{}, err
	}
	defer root.Close()
	var result report
	seen := make(map[string]bool, len(units))
	for _, unit := range units {
		relative, err := filepath.Rel(staged, unit.LocalPath)
		local := filepath.ToSlash(relative)
		if err != nil || !safeRelativePath(local) {
			return report{}, errors.New("catalog adapter produced an unsafe file path")
		}
		original := unit.SourcePath
		if original == "" {
			original = local
		}
		if !originals[original] || strings.TrimSpace(unit.DisplayName) == "" {
			return report{}, fmt.Errorf("catalog adapter produced a document without a source or title: %q", original)
		}
		path := original
		if adapterID == source.AdapterGenericTabular {
			if unit.StableID == "" {
				return report{}, fmt.Errorf("tabular document in %q needs a nonempty stable_id_fields key", original)
			}
			path = "rows/" + unit.StableID + ".md"
		}
		key := strings.ToLower(path)
		if !safeRelativePath(path) || seen[key] {
			return report{}, fmt.Errorf("unsafe or duplicate document path %q for source %q", path, original)
		}
		seen[key] = true
		if _, err := copyFile(root, local, filepath.Join(destination, filepath.FromSlash(path)), io.Discard); err != nil {
			return report{}, err
		}
		result.Documents = append(result.Documents, document{Path: path, SourcePath: original, Title: unit.DisplayName})
	}
	sort.Slice(result.Documents, func(i, j int) bool { return result.Documents[i].Path < result.Documents[j].Path })
	return result, nil
}

func safeRelativePath(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(filepath.FromSlash(name)) &&
		!strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func copyFile(root *os.Root, name, destination string, extra io.Writer) (int64, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("source path %q is not a regular file", name)
	}
	in, err := root.Open(name)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(io.MultiWriter(out, extra), in)
	return n, errors.Join(err, out.Close())
}
