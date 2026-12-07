package showcase

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompileCatalogBuildsLocalizedCasesAndHashedAssets(t *testing.T) {
	root := t.TempDir()
	definition := strings.Replace(
		validFeaturedYAML("multi", true),
		"  home: true\n",
		"  home: true\n  hot: true\n",
		1,
	)
	writeFeaturedSource(t, root, "multi", definition)
	writeLocale(t, root, "multi", "en-US", validLocaleYAML(true))
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 1 || len(definitions[0].Tasks) != 2 || len(definitions[0].Locales["en-US"].Tasks) != 2 {
		t.Fatalf("definitions = %#v", definitions)
	}
	definitions[0].Skill.BuiltinSkillUID = "bsk_demo"
	definitions[0].Skill.Version = "1.0.0"
	definitions[0].Skill.ArchiveSHA256 = strings.Repeat("a", 64)
	output := filepath.Join(t.TempDir(), "featured-skills")
	catalog, err := CompileCatalog(definitions, output)
	if err != nil {
		t.Fatal(err)
	}
	asset := catalog.Cases[0].Assets["cover"]
	if !strings.HasPrefix(asset.URL, "/showcase-assets/multi/1.0.0/") || asset.Width != 64 || asset.Height != 64 || asset.MIME != "image/png" {
		t.Fatalf("asset = %#v", asset)
	}
	if _, err := os.Stat(filepath.Join(output, "assets", "multi", "1.0.0", filepath.Base(asset.URL))); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(output, "catalog.json")
	if err := os.WriteFile(catalogPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCatalog(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	cases := loaded.ShowcaseCases("en-US")
	if len(cases) != 1 || cases[0].Type != TypeChat || cases[0].Provider != "LazyMind" || cases[0].Title != "English demo" || cases[0].DetailTitle != "English detail" || cases[0].Category != "Education" || len(cases[0].Tasks) != 2 {
		t.Fatalf("cases = %#v", cases)
	}
	if cases[0].BuiltinSkillUID != "bsk_demo" || cases[0].SourceURL != "https://example.test/multi.zip" {
		t.Fatalf("featured case is not bound to its configured Skill: %#v", cases[0])
	}
	if !cases[0].Hot {
		t.Fatalf("featured case hot = false, want true: %#v", cases[0])
	}
	if cases[0].Tasks[1].Result.Title != "English result" || cases[0].Tasks[1].Steps[0].Title != "Analyze" {
		t.Fatalf("task = %#v", cases[0].Tasks[1])
	}
}

func TestCompileCatalogExposesLocalizedLaunchAttachments(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("demo", false), "type: chat", "type: workflow", 1)
	body = strings.Replace(body, "skill:\n  source_url: https://example.test/demo.zip", "workflow:\n  workflow_ref: builtin:demo", 1)
	body = strings.Replace(body, "    role: cover\n", "    role: cover\n  notes:\n    file: assets/notes-zh.md\n    role: input\n  notes_en:\n    file: assets/notes-en.md\n    role: input\n", 1)
	body = strings.Replace(body, "      prompt: Run task\n", "      prompt: Run task\n      attachments: [notes]\n", 1)
	writeFeaturedSource(t, root, "demo", body)
	writeLocale(t, root, "demo", "en-US", strings.Replace(validLocaleYAML(false), "      prompt: Run task\n", "      prompt: Run task\n      attachments: [notes_en]\n", 1))
	for name, contents := range map[string]string{"notes-zh.md": "# 研究记录\n", "notes-en.md": "# Research notes\n"} {
		if err := os.WriteFile(filepath.Join(root, "demo", "assets", name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	catalog, err := CompileCatalog(definitions, output)
	if err != nil {
		t.Fatal(err)
	}
	for locale, name := range map[string]string{"zh-CN": "notes-zh.md", "en-US": "notes-en.md"} {
		files := catalog.ShowcaseCases(locale)[0].Tasks[0].Attachments
		if len(files) != 1 || files[0].Name != name || !strings.HasSuffix(files[0].URL, "-"+name) {
			t.Fatalf("%s attachments = %#v, want %s", locale, files, name)
		}
		relative := strings.TrimPrefix(files[0].URL, "/showcase-assets/")
		if _, err := os.Stat(filepath.Join(output, "assets", filepath.FromSlash(relative))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFeaturedCatalogPathCandidatesCoverLocalAndDesktopLayouts(t *testing.T) {
	localWorkingDirectory := filepath.Join(string(filepath.Separator), "repo", "backend", "core")
	local := featuredCatalogPathCandidates(localWorkingDirectory)
	if got, want := filepath.Clean(local[1]), filepath.Join(string(filepath.Separator), "repo", "skills", ".runtime", "featured-skills", "catalog.json"); got != want {
		t.Fatalf("local catalog path = %q, want %q", got, want)
	}
	desktopWorkingDirectory := filepath.Join(string(filepath.Separator), "resources", "runtime", "app", "backend", "core")
	desktop := featuredCatalogPathCandidates(desktopWorkingDirectory)
	if got, want := filepath.Clean(desktop[2]), filepath.Join(string(filepath.Separator), "resources", "runtime", "featured-skills", "catalog.json"); got != want {
		t.Fatalf("desktop catalog path = %q, want %q", got, want)
	}
}

func TestShowcaseCasesUseConfiguredPlacementOrder(t *testing.T) {
	root := t.TempDir()
	writeFeaturedSource(t, root, "first", strings.Replace(validFeaturedYAML("first", false), "order: 1", "order: 2", 1))
	writeFeaturedSource(t, root, "second", validFeaturedYAML("second", false))
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	for index := range definitions {
		definitions[index].Skill.BuiltinSkillUID = "bsk_" + definitions[index].ID
		definitions[index].Skill.Version = "1.0.0"
		definitions[index].Skill.ArchiveSHA256 = strings.Repeat("a", 64)
	}
	catalog, err := CompileCatalog(definitions, filepath.Join(t.TempDir(), "featured-skills"))
	if err != nil {
		t.Fatal(err)
	}
	cases := catalog.ShowcaseCases("zh-CN")
	if len(cases) != 2 || cases[0].ID != "second" || cases[1].ID != "first" {
		t.Fatalf("cases are not ordered by placement.order: %#v", cases)
	}
}

func TestLoadSourceDirectoryAppliesOptionalHomeOrdering(t *testing.T) {
	root := t.TempDir()
	writeFeaturedSource(t, root, "first", validFeaturedYAML("first", false))
	writeFeaturedSource(t, root, "second", strings.Replace(validFeaturedYAML("second", false), "order: 1", "order: 2", 1))
	ordering := "schema_version: 1\nhome:\n  chat: [missing, second]\n  work: []\n"
	if err := os.WriteFile(filepath.Join(root, orderingFilename), []byte(ordering), 0o644); err != nil {
		t.Fatal(err)
	}

	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	orderByID := make(map[string]int, len(definitions))
	for _, definition := range definitions {
		orderByID[definition.ID] = definition.Placement.Order
	}
	if orderByID["second"] != 1 || orderByID["first"] != 2 {
		t.Fatalf("configured order was not applied with fallback: %#v", orderByID)
	}
}

func TestLoadSourceDirectoryRejectsInvalidHomeOrderingSchema(t *testing.T) {
	root := t.TempDir()
	writeFeaturedSource(t, root, "demo", validFeaturedYAML("demo", false))
	if err := os.WriteFile(filepath.Join(root, orderingFilename), []byte("schema_version: 2\nhome: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadSourceDirectory(root)
	if err == nil || !strings.Contains(err.Error(), "unsupported schema") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadSourceDirectoryRejectsUnknownFieldsAndInvalidAssets(t *testing.T) {
	t.Run("unknown field", func(t *testing.T) {
		root := t.TempDir()
		writeFeaturedSource(t, root, "demo", validFeaturedYAML("demo", false)+"unknown_field: true\n")
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "field unknown_field not found") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("asset traversal", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "file: assets/cover.png", "file: ../cover.png", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "under assets/") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("missing asset", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "assets/cover.png", "assets/missing.png", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "missing.png") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("invalid MIME", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "demo")
		if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "assets", "cover.png"), []byte("not an image"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "featured.yaml"), []byte(validFeaturedYAML("demo", false)), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "unsupported MIME") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("invalid output type", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "output_type: report", "output_type: executable", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "unsupported output_type") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("invalid placement order", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "order: 1", "order: 0", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "placement.order must be positive") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("invalid type", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "type: chat", "type: agent", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "type must be chat, work, workflow, or page") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("missing provider", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "provider: LazyMind\n", "", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "provider is required") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("unsafe local Skill source", func(t *testing.T) {
		root := t.TempDir()
		body := strings.Replace(validFeaturedYAML("demo", false), "https://example.test/demo.zip", "../private-skill", 1)
		writeFeaturedSource(t, root, "demo", body)
		_, err := LoadSourceDirectory(root)
		if err == nil || !strings.Contains(err.Error(), "HTTP(S) URL or a relative path") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestCompileCatalogBuildsWorkflowCapabilityWithoutSkillBinding(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("test-workflow", false), "type: chat", "type: workflow", 1)
	body = strings.Replace(
		body,
		"skill:\n  source_url: https://example.test/test-workflow.zip\n",
		"workflow:\n  workflow_ref: builtin:test-workflow\n",
		1,
	)
	writeFeaturedSource(t, root, "test-workflow", body)

	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := CompileCatalog(definitions, filepath.Join(t.TempDir(), "featured-skills"))
	if err != nil {
		t.Fatal(err)
	}
	cases := catalog.ShowcaseCases("zh-CN")
	if len(cases) != 1 || cases[0].Type != TypeWorkflow || cases[0].WorkflowRef != "builtin:test-workflow" {
		t.Fatalf("workflow cases = %#v", cases)
	}
	if cases[0].BuiltinSkillUID != "" || cases[0].SourceURL != "" {
		t.Fatalf("Workflow capability unexpectedly contains a Skill binding: %#v", cases[0])
	}
}

func TestCompileCatalogBuildsSharedPaperReadingPage(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("paper-reading", false), "type: chat", "type: page\npage_action: open_paper_library", 1)
	body = strings.Replace(body, "skill:\n  source_url: https://example.test/paper-reading.zip\n", "", 1)
	body = strings.Split(body, "tasks:\n")[0]
	writeFeaturedSource(t, root, "paper-reading", body)
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := CompileCatalog(definitions, filepath.Join(t.TempDir(), "featured-skills"))
	if err != nil {
		t.Fatal(err)
	}
	cases := catalog.ShowcaseCases("zh-CN")
	if len(cases) != 1 || cases[0].Type != TypePage || cases[0].PageAction != PageActionOpenPaperLibrary || len(cases[0].Tasks) != 0 || cases[0].BuiltinSkillUID != "" || cases[0].WorkflowRef != "" {
		t.Fatalf("page cases = %#v", cases)
	}
	for _, invalid := range []string{
		strings.Replace(body, "open_paper_library", "https://example.test", 1),
		body + "skill:\n  source_url: https://example.test/skill.zip\n",
		body + "tasks:\n" + validTaskYAML("read"),
	} {
		writeFeaturedSource(t, root, "paper-reading", invalid)
		if _, err := LoadSourceDirectory(root); err == nil {
			t.Fatal("page accepted an unsupported action or an executable binding")
		}
	}
}

func TestCompileCatalogBuildsTopicExplainerPageAndPreservesChatOrder(t *testing.T) {
	root := t.TempDir()
	paperBody := strings.Replace(validFeaturedYAML("paper-reading", false), "type: chat", "type: page\npage_action: open_paper_library", 1)
	paperBody = strings.Replace(paperBody, "skill:\n  source_url: https://example.test/paper-reading.zip\n", "", 1)
	paperBody = strings.Split(paperBody, "tasks:\n")[0]
	writeFeaturedSource(t, root, "paper-reading", paperBody)

	explainerBody := strings.Replace(validFeaturedYAML("topic-explainer", false), "type: chat", "type: page\npage_action: open_topic_explainer", 1)
	explainerBody = strings.Replace(explainerBody, "order: 1", "order: 2", 1)
	explainerBody = strings.Replace(explainerBody, "skill:\n  source_url: https://example.test/topic-explainer.zip\n", "", 1)
	explainerBody = strings.Split(explainerBody, "tasks:\n")[0]
	writeFeaturedSource(t, root, "topic-explainer", explainerBody)

	workBody := strings.Replace(validFeaturedYAML("work-item", false), "type: chat", "type: workflow", 1)
	workBody = strings.Replace(workBody, "skill:\n  source_url: https://example.test/work-item.zip\n", "workflow:\n  workflow_ref: builtin:test-workflow\n", 1)
	writeFeaturedSource(t, root, "work-item", workBody)

	ordering := "schema_version: 1\nhome:\n  chat: [paper-reading, topic-explainer]\n  work: [paper-reading, work-item]\n"
	if err := os.WriteFile(filepath.Join(root, orderingFilename), []byte(ordering), 0o644); err != nil {
		t.Fatal(err)
	}

	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := CompileCatalog(definitions, filepath.Join(t.TempDir(), "featured-skills"))
	if err != nil {
		t.Fatal(err)
	}
	cases := catalog.ShowcaseCases("zh-CN")
	var explainer *ShowcaseCase
	for i := range cases {
		if cases[i].ID == "topic-explainer" {
			explainer = &cases[i]
			break
		}
	}
	if explainer == nil || explainer.Type != TypePage || explainer.PageAction != PageActionOpenTopicExplainer || explainer.FeaturedOrder != 2 || len(explainer.Tasks) != 0 || explainer.BuiltinSkillUID != "" || explainer.WorkflowRef != "" {
		t.Fatalf("explainer case = %#v", explainer)
	}
	for _, invalid := range []string{
		explainerBody + "skill:\n  source_url: https://example.test/skill.zip\n",
		explainerBody + "workflow:\n  workflow_ref: builtin:test-workflow\n",
		explainerBody + "tasks:\n" + validTaskYAML("explain"),
	} {
		writeFeaturedSource(t, root, "topic-explainer", invalid)
		if _, err := LoadSourceDirectory(root); err == nil {
			t.Fatal("topic-explainer page accepted an executable binding or tasks")
		}
	}
}

func TestLoadRepoFeaturedSkillsIncludesTopicExplainerSecondInChat(t *testing.T) {
	repoFeaturedDir := filepath.Join("..", "..", "..", "skills", "featured")
	if _, err := os.Stat(repoFeaturedDir); err != nil {
		t.Skipf("repo featured dir not found: %v", err)
	}
	definitions, err := LoadSourceDirectory(repoFeaturedDir)
	if err != nil {
		t.Fatalf("LoadSourceDirectory(%s) failed: %v", repoFeaturedDir, err)
	}
	byID := make(map[string]FeaturedDefinition, len(definitions))
	for _, def := range definitions {
		byID[def.ID] = def
	}
	paper, ok := byID["paper-reading"]
	if !ok || paper.Placement.Order != 1 {
		t.Fatalf("paper-reading = %#v (ok=%v)", paper.Placement, ok)
	}
	explainer, ok := byID["topic-explainer"]
	if !ok || explainer.Type != TypePage || explainer.PageAction != PageActionOpenTopicExplainer || explainer.Placement.Order != 2 || !explainer.Placement.Home || !explainer.Placement.Gallery {
		t.Fatalf("topic-explainer = %#v (ok=%v)", explainer, ok)
	}
	if _, hasEN := explainer.Locales["en-US"]; !hasEN {
		t.Fatalf("topic-explainer missing en-US locale")
	}
}

func TestLoadSourceDirectoryRejectsMixedSkillAndWorkflowBindings(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("demo", false), "type: chat", "type: workflow", 1)
	body = strings.Replace(body, "placement:\n", "workflow:\n  workflow_ref: builtin:test-workflow\nplacement:\n", 1)
	writeFeaturedSource(t, root, "demo", body)
	_, err := LoadSourceDirectory(root)
	if err == nil || !strings.Contains(err.Error(), "requires workflow and forbids skill") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadSourceDirectoryAcceptsLocalSkillSource(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("demo", false), "https://example.test/demo.zip", "featured/demo/skill", 1)
	writeFeaturedSource(t, root, "demo", body)
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(definitions) != 1 || definitions[0].Skill.SourceURL != "featured/demo/skill" {
		t.Fatalf("definitions = %#v", definitions)
	}
}

func TestCompileCatalogAcceptsNormalizedBuiltinSkillSource(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("demo", false), "https://example.test/demo.zip", "featured/demo/skill", 1)
	writeFeaturedSource(t, root, "demo", body)
	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	definitions[0].Skill.SourceURL = "builtin://featured/demo/skill"
	definitions[0].Skill.BuiltinSkillUID = "bsk_demo"
	definitions[0].Skill.Version = "1.0.0"
	definitions[0].Skill.ArchiveSHA256 = strings.Repeat("a", 64)
	if _, err := CompileCatalog(definitions, filepath.Join(t.TempDir(), "featured-skills")); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSourceDirectoryRejectsLocaleTaskDrift(t *testing.T) {
	root := t.TempDir()
	writeFeaturedSource(t, root, "demo", validFeaturedYAML("demo", true))
	writeLocale(t, root, "demo", "en-US", validLocaleYAML(false))
	_, err := LoadSourceDirectory(root)
	if err == nil || !strings.Contains(err.Error(), "task ids must match") {
		t.Fatalf("error = %v", err)
	}
}

func TestProductReportTemplateRequiresConfiguredSlots(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(validFeaturedYAML("demo", false), "template: generic_report_v1", "template: product_report_v1", 1)
	writeFeaturedSource(t, root, "demo", body)
	_, err := LoadSourceDirectory(root)
	if err == nil || !strings.Contains(err.Error(), "product result is incomplete") {
		t.Fatalf("error = %v", err)
	}
}

func TestCompileCatalogBuildsHTMLPreviewMetadata(t *testing.T) {
	root := t.TempDir()
	body := strings.Replace(
		validFeaturedYAML("demo", false),
		"assets:\n  cover:\n    file: assets/cover.png\n    role: cover\n",
		"assets:\n  cover:\n    file: assets/cover.png\n    role: cover\n  artwork:\n    file: assets/artwork.png\n    role: result\n  preview:\n    file: assets/preview.html\n    role: result\n",
		1,
	)
	body = strings.Replace(
		body,
		"template: generic_report_v1\n      eyebrow: Report\n      title: Result\n      summary: Result summary\n      highlights: [One]",
		"template: html_preview_v1\n      eyebrow: Preview\n      title: Interactive result\n      summary: Interactive result summary\n      html_asset: preview",
		1,
	)
	writeFeaturedSource(t, root, "demo", body)
	writePNG(t, filepath.Join(root, "demo", "assets", "artwork.png"))
	writeHTML(t, filepath.Join(root, "demo", "assets", "preview.html"), "{{asset_url:artwork}}")

	definitions, err := LoadSourceDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	definitions[0].Skill.BuiltinSkillUID = "bsk_demo"
	definitions[0].Skill.Version = "1.0.0"
	definitions[0].Skill.ArchiveSHA256 = strings.Repeat("a", 64)
	outputRoot := filepath.Join(t.TempDir(), "featured-skills")
	catalog, err := CompileCatalog(definitions, outputRoot)
	if err != nil {
		t.Fatal(err)
	}
	preview := catalog.Cases[0].Assets["preview"]
	result := catalog.Cases[0].Tasks[0].Result
	if preview.MIME != htmlAssetMIME || preview.Width != 0 || preview.Height != 0 {
		t.Fatalf("preview asset = %#v", preview)
	}
	if result.HTMLURL != preview.URL {
		t.Fatalf("HTML result = %#v", result)
	}
	compiledPath := filepath.Join(outputRoot, "assets", "demo", "1.0.0", filepath.Base(preview.URL))
	compiledBody, err := os.ReadFile(compiledPath)
	if err != nil {
		t.Fatal(err)
	}
	artworkURL := catalog.Cases[0].Assets["artwork"].URL
	if !bytes.Contains(compiledBody, []byte(artworkURL)) || bytes.Contains(compiledBody, []byte("{{asset_url:")) {
		t.Fatalf("compiled HTML did not resolve artwork URL: %s", compiledBody)
	}
}

func writeFeaturedSource(t *testing.T, root, id, body string) {
	t.Helper()
	dir := filepath.Join(root, id)
	writePNG(t, filepath.Join(dir, "assets", "cover.png"))
	if err := os.WriteFile(filepath.Join(dir, "featured.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeLocale(t *testing.T, root, id, locale, body string) {
	t.Helper()
	path := filepath.Join(root, id, "locales", locale+".yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writePNG(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for x := 0; x < 64; x++ {
		for y := 0; y < 64; y++ {
			img.Set(x, y, color.RGBA{R: 32, G: 96, B: 192, A: 255})
		}
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeHTML(t *testing.T, path, imageURL string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("<!doctype html><html><body><img src=\"" + imageURL + "\" alt=\"\"><button type=\"button\">Interactive preview</button></body></html>")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func validFeaturedYAML(id string, secondTask bool) string {
	tasks := validTaskYAML("plan")
	if secondTask {
		tasks += validTaskYAML("compare")
	}
	return "schema_version: 2\n" +
		"id: " + id + "\n" +
		"type: chat\n" +
		"version: 1.0.0\nstatus: published\ndefault_locale: zh-CN\nprovider: LazyMind\n" +
		"skill:\n  source_url: https://example.test/" + id + ".zip\n" +
		"placement:\n  home: true\n  gallery: true\n  order: 1\n" +
		"classification:\n  category: Demo\n  tags: [demo]\n" +
		"assets:\n  cover:\n    file: assets/cover.png\n    role: cover\n" +
		"presentation:\n  card:\n    title: Demo\n    description: Demo description\n    output_type: report\n    output_label: Report\n    cover_asset: cover\n    result_summary: Summary\n  detail:\n    title: Demo detail\n    description: Demo detail description\n" +
		"tasks:\n" + tasks
}

func validLocaleYAML(secondTask bool) string {
	tasks := localizedTaskYAML("plan")
	if secondTask {
		tasks += localizedTaskYAML("compare")
	}
	return "locale: en-US\n" +
		"classification:\n  category: Education\n  tags: [gaokao]\n" +
		"presentation:\n  card:\n    title: English demo\n    description: English description\n    output_type: report\n    output_label: Report\n    cover_asset: cover\n    result_summary: Summary\n  detail:\n    title: English detail\n    description: English detail description\n" +
		"tasks:\n" + tasks
}

func validTaskYAML(id string) string {
	return "  - id: " + id + "\n" +
		"    selector:\n      title: Plan\n      description: Plan description\n      output_label: Report\n" +
		"    launch:\n      prompt_short: User task\n      prompt: Run task\n" +
		"    replay:\n      steps:\n        - title: Analyze\n          description: Analyze inputs\n" +
		"    result:\n      template: generic_report_v1\n      eyebrow: Report\n      title: Result\n      summary: Result summary\n      highlights: [One]\n"
}

func localizedTaskYAML(id string) string {
	return strings.Replace(validTaskYAML(id), "title: Result", "title: English result", 1)
}
