package workflow

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	workflowstore "lazymind/core/workflow/store"
)

// workflowCatalogSpec is the legacy catalog shape consumed by both the Workflow
// management page and the in-chat panel. The source of truth is now the pinned
// Workflow revision in Core, rather than the Python Chat process.
type workflowCatalogSpec map[string]any

func loadWorkflowCatalogSpec(r *http.Request, refOrID, revisionID string, includeRawFiles bool) (workflowCatalogSpec, error) {
	db := store.DB()
	if db == nil {
		return nil, errors.New("store not initialized")
	}
	repository := workflowstore.New(db)
	owner := store.UserID(r)
	pkg, err := repository.GetWorkflowPackage(r.Context(), owner, refOrID, revisionID)
	if err != nil {
		return nil, err
	}
	body := pkg.Files["workflow.yaml"]
	detachedSample := revisionID != "" && pkg.SourceType == "builtin" && len(pkg.Files) == 0 && len(pkg.CompiledGraph) > 0
	if detachedSample {
		// History bundles pin the compiled graph but omit the Workflow package.
		// The installed built-in supplies presentation only. The session still
		// resolves execution and artifacts against its original revision.
		head, err := repository.GetWorkflowPackage(r.Context(), owner, pkg.WorkflowRef, "")
		if err != nil {
			return nil, err
		}
		body = head.Files["workflow.yaml"]
	}
	if len(body) == 0 {
		return nil, errors.New("workflow.yaml missing from revision")
	}
	var spec workflowCatalogSpec
	if err := yaml.Unmarshal(body, &spec); err != nil {
		return nil, err
	}
	// Catalog ownership is authoritative; package YAML cannot impersonate a builtin.
	spec["source_type"] = pkg.SourceType
	spec["status"] = "published"
	spec["revision_no"] = pkg.RevisionNo
	// Source dates describe the exact committed package, not an import/restart.
	delete(spec, "updated_at")
	delete(spec, "source_commit")
	if pkg.SourceType == "builtin" {
		spec["revision_id"] = pkg.RevisionID
		if source, ok := builtinWorkflowSources[pkg.TreeHash]; ok {
			spec["updated_at"] = source.UpdatedAt
			spec["source_commit"] = source.Commit
		}
	}
	if detachedSample {
		applyWorkflowCatalogLocale(spec, r.Header.Get("Accept-Language"))
		return workflowCatalogSpec{
			"id": pkg.WorkflowID, "name": spec["name"], "source_type": pkg.SourceType,
			"status": "published", "revision_id": pkg.RevisionID, "revision_no": pkg.RevisionNo,
			"ui": spec["ui"], "slots": spec["slots"], "steps": spec["steps"],
		}, nil
	}
	if includeRawFiles {
		spec["workflow_yaml_raw"] = string(body)
		spec["state_yaml_raw"] = string(pkg.Files["scenario/state.yml"])
		spec["layout_raw"] = string(pkg.Files["scenario/layout.json"])
		spec["scenario_raw"] = string(pkg.Files["scenario/scenario.md"])
		spec["scripts_raw"] = workflowScriptsRaw(pkg.Files)
	}
	// A pinned user revision may predate step/tab synchronization. Read the
	// authored names before localization, then restore only its stage labels.
	var stages []workflowStepTabCandidate
	if strings.HasPrefix(pkg.WorkflowRef, "user:") {
		stages = workflowStepMetadata(spec, string(pkg.Files["scenario/state.yml"]))
	}
	applyWorkflowCatalogLocale(spec, r.Header.Get("Accept-Language"))
	if len(stages) > 0 {
		byID := make(map[string]workflowStepTabCandidate, len(stages))
		for _, stage := range stages {
			byID[stage.ID] = stage
		}
		for _, raw := range listValue(spec["steps"]) {
			step := catalogStringMap(raw)
			if stage, ok := byID[scalarAny(step["id"])]; ok {
				step["label"] = stage.displayName()
			}
		}
		for _, raw := range listValue(catalogStringMap(spec["ui"])["tabs"]) {
			tab := catalogStringMap(raw)
			if stage, ok := byID[stepTabID(tab)]; ok {
				stage.applyTabLabel(tab)
			}
		}
	}
	return spec, nil
}

func workflowScriptsRaw(files map[string][]byte) string {
	paths := make([]string, 0)
	for path := range files {
		if strings.HasPrefix(path, "scripts/") {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	scripts := make(map[string]string, len(paths))
	for _, path := range paths {
		scripts[path] = string(files[path])
	}
	body, _ := json.Marshal(scripts)
	return string(body)
}

// workflowTranslation selects presentation metadata for the requested UI language.
func workflowTranslation[T any](locales map[string]T, acceptLanguage string) T {
	language := strings.ToLower(strings.TrimSpace(strings.Split(acceptLanguage, ",")[0]))
	for key, value := range locales {
		keyLower := strings.ToLower(key)
		if language == keyLower || (len(language) >= 2 && strings.HasPrefix(keyLower, language[:2])) {
			return value
		}
	}
	var zero T
	return zero
}

func applyWorkflowCatalogLocale(spec workflowCatalogSpec, acceptLanguage string) {
	selected := catalogStringMap(workflowTranslation(catalogStringMap(spec["i18n"]), acceptLanguage))
	if selected == nil {
		return
	}
	if name, ok := selected["name"].(string); ok && name != "" {
		spec["name"] = name
	}
	if description, ok := selected["description"].(string); ok && description != "" {
		spec["description"] = description
	}
	applyCatalogLabels(spec["steps"], selected["steps"])
	applyCatalogLabels(spec["slots"], selected["slots"])
	if ui := catalogStringMap(spec["ui"]); ui != nil {
		applyCatalogLabels(ui["tabs"], selected["tabs"])
		tabs, _ := ui["tabs"].([]any)
		translations := catalogStringMap(selected["tabs"])
		for _, value := range tabs {
			tab := catalogStringMap(value)
			id, _ := tab["id"].(string)
			if reason, ok := catalogStringMap(translations[id])["skip_reason"].(string); ok && reason != "" {
				tab["skip_reason"] = reason
			}
		}
	}
}

func applyCatalogLabels(itemsValue, translationsValue any) {
	items, _ := itemsValue.([]any)
	translations := catalogStringMap(translationsValue)
	for _, value := range items {
		item := catalogStringMap(value)
		id, _ := item["id"].(string)
		translated := catalogStringMap(translations[id])
		if label, ok := translated["label"].(string); ok && label != "" {
			item["label"] = label
		}
	}
}

func catalogStringMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case workflowCatalogSpec:
		return map[string]any(typed)
	default:
		return nil
	}
}

func writeWorkflowCatalogJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}

// GetWorkflowInfo serves a session's pinned revision when revision_id is supplied;
// catalog callers without a revision continue to read the current head.
func GetWorkflowInfo(w http.ResponseWriter, r *http.Request) {
	workflowID := strings.TrimSpace(common.PathVar(r, "workflow_id"))
	if workflowID == "" {
		common.ReplyErr(w, "workflow_id required", http.StatusBadRequest)
		return
	}
	spec, err := loadWorkflowCatalogSpec(r, workflowID, strings.TrimSpace(r.URL.Query().Get("revision_id")), true)
	if err != nil {
		if errors.Is(err, workflowstore.ErrNotFound) {
			common.ReplyErr(w, "workflow not found", http.StatusNotFound)
			return
		}
		common.ReplyErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeWorkflowCatalogJSON(w, spec)
}

// ListWorkflows serves the legacy built-in catalog used by the management UI.
// Published user Workflows are listed by the versioned Workflow facade and also
// have authoring rows in the draft list; including them here would duplicate
// those rows and incorrectly label them as built-in.
func ListWorkflows(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	var resources []orm.WorkflowResource
	err := db.WithContext(r.Context()).
		Where("status = 'active' AND source_type = 'builtin' AND owner_user_id = ''").
		Order("plugin_ref ASC").Find(&resources).Error // workflow-naming: persistence
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.ReplyErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	workflows := make([]workflowCatalogSpec, 0, len(resources))
	for _, resource := range resources {
		spec, loadErr := loadWorkflowCatalogSpec(r, resource.WorkflowRef, "", false)
		if loadErr != nil {
			common.ReplyErr(w, loadErr.Error(), http.StatusInternalServerError)
			return
		}
		workflows = append(workflows, spec)
	}
	writeWorkflowCatalogJSON(w, map[string]any{"workflows": workflows})
}
