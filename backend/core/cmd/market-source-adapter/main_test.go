package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"
)

const markdownCatalog = `knowledge_market_items:
  - id: test-notices
    source_adapter: generic_markdown
    source_options:
      include: ['^docs/.*\.md$']
      exclude: ['private\.md$']
      front_matter: true
      strip_front_matter: true
      title_fields: [title]
      display_name_template: '{{title}}.md'
`

func tabularCatalog(extension, options string) string {
	return fmt.Sprintf(`knowledge_market_items:
  - id: test-notices
    source_adapter: generic_tabular
    source_options:
      input_extensions: ['.%s']
      title_fields: [title]
      document_template: '# {{title}}: {{body}}'
%s`, extension, options)
}

func TestMarkdownKeepsCatalogTitleAndOriginalPath(t *testing.T) {
	root := t.TempDir()
	catalog := filepath.Join(root, "catalog.yaml")
	input := filepath.Join(root, "input")
	output := filepath.Join(root, "output")
	put(t, catalog, markdownCatalog)
	const original = "---\ntitle: 阅览室通知\n---\n周六 14:30 开放。\n"
	reading := filepath.Join(input, "docs", "reading-room.md")
	put(t, reading, original)
	put(t, filepath.Join(input, "docs", "private.md"), "private draft")
	put(t, filepath.Join(input, "elsewhere.md"), "not selected")
	result := adaptFixture(t, catalog, input, output)
	if len(result.Documents) != 1 || result.Documents[0] != (document{
		Path: "docs/reading-room.md", SourcePath: "docs/reading-room.md", Title: "阅览室通知.md",
	}) {
		t.Fatalf("unexpected adapted documents: %+v", result.Documents)
	}
	body := read(t, filepath.Join(output, "docs", "reading-room.md"))
	if strings.Contains(body, "title:") || !strings.Contains(body, "14:30") || read(t, reading) != original {
		t.Fatalf("expected only the adapted copy to have its front matter removed, got %q", body)
	}
	if _, err := os.Stat(filepath.Join(output, "docs", "private.md")); !os.IsNotExist(err) {
		t.Fatalf("excluded document reached the output: %v", err)
	}
}

func TestTabularRowsKeepIdentityAcrossOrderAndTitleChanges(t *testing.T) {
	type row struct {
		ID    int64  `json:"id" parquet:"id"`
		Title string `json:"title" parquet:"title"`
		Body  string `json:"body" parquet:"body"`
	}
	for _, extension := range []string{"jsonl", "parquet"} {
		t.Run(extension, func(t *testing.T) {
			root := t.TempDir()
			catalog := filepath.Join(root, "catalog.yaml")
			put(t, catalog, tabularCatalog(extension, "      stable_id_fields: [id]\n"))
			filename := "notices." + extension
			write := func(release string, rows []row) string {
				input := filepath.Join(root, release)
				if err := os.Mkdir(input, 0o700); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(input, filename)
				if extension == "parquet" {
					if err := parquet.WriteFile(target, rows); err != nil {
						t.Fatal(err)
					}
				} else {
					var data bytes.Buffer
					encoder := json.NewEncoder(&data)
					for _, row := range rows {
						if err := encoder.Encode(row); err != nil {
							t.Fatal(err)
						}
					}
					put(t, target, data.String())
				}
				return input
			}
			first := row{9007199254740992, "open", "opens at 14:30"}
			second := row{9007199254740993, "closed", "closed on Monday"}
			v1 := write("v1", []row{first, second})
			first.Title, first.Body = "new-open", "opens at 15:00"
			v2 := write("v2", []row{second, first})
			byTitle := func(input, output string) map[string]document {
				report := adaptFixture(t, catalog, input, output)
				documents := make(map[string]document)
				for _, doc := range report.Documents {
					if doc.SourcePath != filename || !strings.HasPrefix(doc.Path, "rows/") || !strings.HasSuffix(doc.Path, ".md") {
						t.Fatalf("unexpected row provenance or identity: %+v", doc)
					}
					documents[doc.Title] = doc
				}
				if len(documents) != 2 {
					t.Fatalf("want exactly two distinct row documents: %+v", report.Documents)
				}
				return documents
			}
			prior := byTitle(v1, filepath.Join(root, "output-v1"))
			output := filepath.Join(root, "output-v2")
			next := byTitle(v2, output)
			if prior["open.md"].Path == "" || prior["open.md"].Path == prior["closed.md"].Path ||
				prior["open.md"].Path != next["new-open.md"].Path || prior["closed.md"] != next["closed.md"] {
				t.Fatalf("row paths changed with order or title: v1=%+v v2=%+v", prior, next)
			}
			if body := read(t, filepath.Join(output, filepath.FromSlash(next["new-open.md"].Path))); !strings.Contains(body, "15:00") {
				t.Fatalf("the changed row body was not exported: %q", body)
			}
		})
	}
}

func TestBadSnapshotsLeaveNoOutput(t *testing.T) {
	const stableFields = "      stable_id_fields: [id]\n"
	for _, scenario := range []struct {
		name, catalog string
		files         map[string]string
	}{
		{"empty", markdownCatalog, nil},
		{"no-stable-columns", tabularCatalog("jsonl", ""), map[string]string{"rows.jsonl": `{"id":1,"title":"a"}`}},
		{"missing-row-identity", tabularCatalog("jsonl", stableFields), map[string]string{"rows.jsonl": `{"title":"a"}`}},
		{"duplicate-row-identity", tabularCatalog("jsonl", stableFields), map[string]string{
			"a.jsonl": `{"id":1,"title":"first"}`, "b.jsonl": `{"id":1,"title":"second"}`,
		}},
		{"duplicate-file-path", markdownCatalog, map[string]string{"docs/Note.md": "first", "docs/note.md": "second"}},
		{"symbolic-link", markdownCatalog, map[string]string{"docs/reading-room.md": "content"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			catalog := filepath.Join(root, "catalog.yaml")
			put(t, catalog, scenario.catalog)
			input := filepath.Join(root, "input")
			if err := os.Mkdir(input, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, data := range scenario.files {
				put(t, filepath.Join(input, filepath.FromSlash(name)), data)
			}
			if scenario.name == "duplicate-file-path" {
				if files, err := os.ReadDir(filepath.Join(input, "docs")); err == nil && len(files) == 1 {
					t.Skip("the local filesystem is case insensitive")
				}
			}
			if scenario.name == "symbolic-link" {
				if err := os.Symlink(catalog, filepath.Join(input, "unused-link")); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("symbolic links unavailable: %v", err)
					}
					t.Fatal(err)
				}
			}
			output := filepath.Join(root, "output")
			var stdout bytes.Buffer
			if err := run(t.Context(), cliArgs(catalog, input, output), &stdout); err == nil || stdout.Len() != 0 {
				t.Fatalf("invalid input produced output %q or reported success: %v", stdout.String(), err)
			}
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatalf("failed adaptation exposed its output directory: %v", err)
			}
		})
	}
}

func adaptFixture(t *testing.T, catalog, input, output string) report {
	t.Helper()
	var stdout bytes.Buffer
	if err := run(t.Context(), cliArgs(catalog, input, output), &stdout); err != nil {
		t.Fatal(err)
	}
	var result report
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("unexpected report %q: %v", stdout.String(), err)
	}
	return result
}

func cliArgs(catalog, input, output string) []string {
	return []string{"--catalog", catalog, "--item-id", "test-notices", "--source-dir", input, "--output-dir", output}
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
