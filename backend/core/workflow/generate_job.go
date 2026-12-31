package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"lazymind/core/algo"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/graphengine"
)

type generatedWorkflowSkeleton struct {
	ID    string `yaml:"id"`
	Name  string `yaml:"name"`
	Slots []struct {
		ID string `yaml:"id"`
	} `yaml:"slots"`
	Steps []struct {
		ID    string `yaml:"id"`
		Label string `yaml:"label"`
	} `yaml:"steps"`
}

type workflowStepTabCandidate struct {
	ID      string
	Label   string
	Outputs []string
}

func repairDiagnosticsPayload(items []repairDiagnostic) []map[string]any {
	payload := make([]map[string]any, 0, len(items))
	for _, item := range items {
		encoded, _ := json.Marshal(item)
		var diagnostic map[string]any
		_ = json.Unmarshal(encoded, &diagnostic)
		payload = append(payload, diagnostic)
	}
	return payload
}

const workflowDraftGenerateJobType = "workflow_draft_generate"
const workflowDraftRepairJobType = "workflow_draft_repair"

const (
	generateStatusGenerating   = "generating"
	generateStatusBriefDone    = "brief_done"
	generateStatusSkeletonDone = "skeleton_done"
	generateStatusStateDone    = "state_done"
	generateStatusDone         = "done"
	generateStatusFailed       = "failed"
	generateStatusRepairing    = "repairing"
	generateStatusAnalyzing    = "analyzing"
	generateStatusNeedsConfirm = "needs_confirmation"
	generateStatusRejected     = "rejected"
)

const (
	generateErrInvalidPayload = "invalid_payload"
	generateErrDraftNotFound  = "draft_not_found"
	generateErrAlgoFailed     = "algo_failed"
	generateErrSaveFailed     = "save_failed"
	generateErrCanceled       = "generation_canceled"
)

var errWorkflowDraftGenerationCanceled = errors.New("workflow draft generation canceled")

const (
	generatePhaseDesignBrief     = "design_brief"
	generatePhaseSkeleton        = "skeleton"
	generatePhaseStateMachine    = "state_machine"
	generatePhaseScenarioScripts = "scenario_scripts"
)

type workflowDraftGeneratePayload struct {
	DraftID               string            `json:"draft_id"`
	Name                  string            `json:"name"`
	Description           string            `json:"description,omitempty"`
	StartPhase            string            `json:"start_phase,omitempty"`
	SkillContent          string            `json:"skill_content,omitempty"`
	SkillPackage          map[string]any    `json:"skill_package,omitempty"`
	SourceSkillRevisionID string            `json:"source_skill_revision_id,omitempty"`
	SelectedCandidateJSON string            `json:"selected_candidate_json,omitempty"`
	ReusableScripts       map[string]string `json:"reusable_scripts,omitempty"`
	UserID                string            `json:"user_id"`
}

type workflowDraftRepairPayload struct {
	DraftID                 string                    `json:"draft_id"`
	UserID                  string                    `json:"user_id"`
	Target                  string                    `json:"target"`      // 'statemachine' | 'ui' | 'scenario'
	RepairHint              string                    `json:"repair_hint"` // optional
	Warnings                []string                  `json:"warnings,omitempty"`
	Diagnostics             []map[string]any          `json:"diagnostics,omitempty"`
	PrevStatus              string                    `json:"prev_status"`
	DraftVersion            int                       `json:"draft_version"`
	Mode                    string                    `json:"mode,omitempty"`
	RepairRunID             string                    `json:"repair_run_id,omitempty"`
	EditContext             *algo.WorkflowEditContext `json:"edit_context,omitempty"`
	PreserveCurrentWorkflow bool                      `json:"preserve_current_workflow,omitempty"`
}

type workflowRepairSnapshot struct {
	WorkflowYAML string            `json:"workflow_yaml"`
	StateYAML    string            `json:"state_yaml"`
	ScenarioMD   string            `json:"scenario_md"`
	Scripts      map[string]string `json:"scripts"`
}

func mergeWorkflowRepairResponse(base workflowRepairSnapshot, resp *algo.RepairStateMachineResponse) workflowRepairSnapshot {
	if resp == nil {
		return cloneWorkflowRepairSnapshot(base)
	}
	next := cloneWorkflowRepairSnapshot(base)
	if strings.TrimSpace(resp.WorkflowYAML) != "" {
		next.WorkflowYAML = resp.WorkflowYAML
	}
	if strings.TrimSpace(resp.StateYAML) != "" {
		next.StateYAML = resp.StateYAML
	}
	if strings.TrimSpace(resp.ScenarioMD) != "" {
		next.ScenarioMD = resp.ScenarioMD
	}
	if len(resp.Scripts) > 0 {
		if next.Scripts == nil {
			next.Scripts = map[string]string{}
		}
		for path, content := range resp.Scripts {
			next.Scripts[path] = content
		}
	}
	if next.WorkflowYAML != base.WorkflowYAML || next.StateYAML != base.StateYAML {
		next.WorkflowYAML = bindRepairedWorkflowTabs(base, next)
	}
	return next
}

func cloneWorkflowRepairSnapshot(value workflowRepairSnapshot) workflowRepairSnapshot {
	value.Scripts = cloneStringMap(value.Scripts)
	return value
}

func cloneStringMap(value map[string]string) map[string]string {
	if value == nil {
		return nil
	}
	cloned := make(map[string]string, len(value))
	for key, item := range value {
		cloned[key] = item
	}
	return cloned
}

func scriptsFromDraft(scriptsJSON string) map[string]string {
	var scripts map[string]string
	if json.Unmarshal([]byte(scriptsJSON), &scripts) != nil {
		return map[string]string{}
	}
	if scripts == nil {
		return map[string]string{}
	}
	return scripts
}

// RegisterWorkflowDraftGenerateJob registers the async job handler.
// Call this once at startup (e.g. from main.go).
func RegisterWorkflowDraftGenerateJob() {
	asyncjob.Register(workflowDraftGenerateJobType, handleWorkflowDraftGenerateJob)
	asyncjob.Register(workflowDraftRepairJobType, handleWorkflowDraftRepairJob)
}

func handleWorkflowDraftGenerateJob(ctx context.Context, job asyncjob.Job, reporter asyncjob.Reporter) (asyncjob.Result, error) {
	var payload workflowDraftGeneratePayload
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return asyncjob.Result{ErrorCode: generateErrInvalidPayload}, fmt.Errorf("decode payload: %w", err)
	}

	db := store.DB()
	if db == nil {
		return asyncjob.Result{ErrorCode: generateErrDraftNotFound}, fmt.Errorf("store not initialised")
	}
	var draft orm.WorkflowDraft
	if err := db.WithContext(ctx).Where("id = ? AND created_by = ? AND deleted_at IS NULL", payload.DraftID, payload.UserID).First(&draft).Error; err != nil {
		return asyncjob.Result{ErrorCode: generateErrDraftNotFound}, fmt.Errorf("draft not found: %w", err)
	}
	if err := ensureGenerateJobActive(ctx, db, job); err != nil {
		return asyncjob.Result{ErrorCode: generateErrCanceled}, err
	}

	progressTotal := int64(4)
	if strings.TrimSpace(draft.GenerateStatus) == generateStatusDone {
		reportGenerateProgress(reporter, progressTotal, progressTotal)
		return asyncjob.Result{}, nil
	}

	startPhase := normalizeGenerateStartPhase(payload.StartPhase)
	if job.AttemptCount > 1 {
		startPhase = bestGenerateResumePhase(draft, startPhase)
	}
	if err := validateGenerateResumePoint(draft, startPhase); err != nil {
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("resume point invalid: %s", err))
		return asyncjob.Result{ErrorCode: "generation_resume_invalid"}, fmt.Errorf("resume point invalid: %w", err)
	}
	model, modelErr := resolveWorkflowModel(ctx, db, payload.UserID)
	if modelErr != nil {
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, modelErr.Error())
		return asyncjob.Result{ErrorCode: modelErr.Code, Permanent: modelErr.Code == "MODEL_NOT_CONFIGURED"}, modelErr
	}
	llmConfig := model.Config

	progress := generateProgressBase(startPhase)
	if startPhase == generatePhaseDesignBrief && len(payload.SkillPackage) > 0 && payload.SelectedCandidateJSON == "" {
		progressTotal = 5
	}
	reportGenerateProgress(reporter, progress, progressTotal)

	if startPhase == generatePhaseDesignBrief && len(payload.SkillPackage) > 0 && payload.SelectedCandidateJSON == "" {
		analysisResp, analysisErr := algo.AnalyzeSkill(ctx, algo.AnalyzeSkillRequest{Name: draft.Name, SkillPackage: payload.SkillPackage, LLMConfig: llmConfig})
		if analysisErr != nil {
			_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("phase-1 analysis: %s", analysisErr))
			return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, analysisErr
		}
		if err := ensureGenerateJobActive(ctx, db, job); err != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, err
		}
		analysisResp.ToolMappings = reconcileDetectedCapabilityMappings(analysisResp.ToolMappings, detectSkillCapabilityRequirementsFromSnapshot(workflowSourceSkillSnapshot{Files: skillPackageFiles(payload.SkillPackage)}))
		analysisID := uuid.NewString()
		candidatesJSON, _ := json.Marshal(analysisResp.Candidates)
		coverageJSON, _ := json.Marshal(analysisResp.Coverage)
		toolsJSON, _ := json.Marshal(analysisResp.ToolMappings)
		scriptsJSON, _ := json.Marshal(analysisResp.Scripts)
		packageJSON, _ := json.Marshal(manifestOnlySkillPackage(payload.SkillPackage))
		now := time.Now().UTC()
		analysis := orm.WorkflowGenerationAnalysis{ID: analysisID, DraftID: draft.ID, UserID: payload.UserID, SourceType: "skill", SourceSkillID: draft.SourceSkillID, SourceSkillRevisionID: payload.SourceSkillRevisionID, SourceSkillRevisionNo: draft.SourceSkillRevisionNo, SourceSkillTreeHash: draft.SourceSkillTreeHash, Status: analysisResp.Verdict, VerdictCode: analysisResp.VerdictCode, VerdictMessage: analysisResp.Message, CandidatesJSON: string(candidatesJSON), CoverageReportJSON: string(coverageJSON), ToolMappingReportJSON: string(toolsJSON), ScriptReportJSON: string(scriptsJSON), SourcePackageJSON: string(packageJSON), CreatedAt: now, UpdatedAt: now}
		if analysisResp.Verdict == "generatable" && len(analysisResp.Candidates) > 0 {
			selected, _ := json.Marshal(map[string]any{"candidate": analysisResp.Candidates[0], "tool_mappings": analysisResp.ToolMappings, "scripts": analysisResp.Scripts})
			payload.SelectedCandidateJSON = string(selected)
			if id, ok := analysisResp.Candidates[0]["id"].(string); ok {
				analysis.SelectedCandidateID = id
			}
		}
		payload.ReusableScripts = reusableSkillScripts(payload.SkillPackage, analysisResp.Scripts)
		if err := db.WithContext(ctx).Create(&analysis).Error; err != nil {
			return asyncjob.Result{ErrorCode: generateErrSaveFailed}, err
		}
		status := generateStatusAnalyzing
		switch analysisResp.Verdict {
		case "needs_confirmation":
			status = generateStatusNeedsConfirm
		case "rejected":
			status = generateStatusRejected
		default:
			status = generateStatusGenerating
		}
		analysisUpdates := map[string]any{"source_analysis_id": analysisID, "generate_status": status, "generate_error": analysisResp.Message, "updated_at": now}
		if warning := ignoredScriptWarning(analysisResp.Scripts); warning != "" {
			analysisUpdates["generate_warning"] = warning
		}
		if err := saveGeneratedDraftUpdates(ctx, db, draft.ID, job, analysisUpdates); err != nil {
			if errors.Is(err, errWorkflowDraftGenerationCanceled) {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, err
			}
			return asyncjob.Result{ErrorCode: generateErrSaveFailed}, err
		}
		draft.SourceAnalysisID = analysisID
		if status == generateStatusNeedsConfirm || status == generateStatusRejected {
			return asyncjob.Result{}, nil
		}
		progress = 1
		reportGenerateProgress(reporter, progress, progressTotal)
	}

	// ── Phase 0: Design Brief ────────────────────────────────────────────────
	// Generate a design brief (Markdown) that describes slots, steps, and flow.
	// Subsequent phases receive this brief as an authoritative reference so that
	// slot IDs remain consistent across phases.
	// On failure we fall back gracefully (brief stays empty) so existing drafts are unaffected.
	designBrief := draft.DesignBriefContent
	if shouldRunGeneratePhase(startPhase, generatePhaseDesignBrief) {
		briefResp, briefErr := algo.DesignBrief(ctx, algo.DesignBriefRequest{
			Name:             draft.Name,
			Description:      payload.Description,
			SkillContent:     payload.SkillContent,
			SkillPackage:     payload.SkillPackage,
			WorkflowAnalysis: payload.SelectedCandidateJSON,
			LLMConfig:        llmConfig,
		})
		if err := ensureGenerateJobActive(ctx, db, job); err != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, err
		}
		if briefErr != nil {
			// Non-fatal: log and continue without a brief.
			if err := saveGeneratedDraftUpdates(ctx, db, payload.DraftID, job, map[string]any{
				"generate_warning": fmt.Sprintf("phase0 design_brief: %s", briefErr),
				"updated_at":       time.Now().UTC(),
			}); errors.Is(err, errWorkflowDraftGenerationCanceled) {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, err
			}
		} else {
			designBrief = briefResp.DesignBrief
			if err := saveGeneratedDraftUpdates(ctx, db, payload.DraftID, job, map[string]any{
				"design_brief_content": designBrief,
				"generate_status":      generateStatusBriefDone,
				"updated_at":           time.Now().UTC(),
			}); err != nil {
				if errors.Is(err, errWorkflowDraftGenerationCanceled) {
					return asyncjob.Result{ErrorCode: generateErrCanceled}, err
				}
				return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("save design_brief: %w", err)
			}
		}
		progress++
		reportGenerateProgress(reporter, progress, progressTotal)
	}
	// ── Phase 1: Skeleton ────────────────────────────────────────────────────
	skeletonResp := &algo.GenerateSkeletonResponse{WorkflowYAML: draft.WorkflowYAMLContent}
	if shouldRunGeneratePhase(startPhase, generatePhaseSkeleton) {
		var err error
		skeletonResp, err = algo.GenerateSkeleton(ctx, algo.GenerateSkeletonRequest{
			Name:             draft.Name,
			Description:      payload.Description,
			SkillContent:     payload.SkillContent,
			SkillPackage:     payload.SkillPackage,
			WorkflowAnalysis: payload.SelectedCandidateJSON,
			DesignBrief:      designBrief,
			LLMConfig:        llmConfig,
		})
		if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
		}
		if err != nil {
			_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("phase1 skeleton: %s", err))
			return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, fmt.Errorf("phase1 skeleton: %w", err)
		}
		if err := validateGeneratedWorkflowSkeleton(skeletonResp.WorkflowYAML); err != nil {
			repaired, repairErr := repairGeneratedSkeleton(ctx, skeletonResp.WorkflowYAML, designBrief, llmConfig)
			if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
			}
			if repairErr == nil {
				skeletonResp.WorkflowYAML = repaired
				err = validateGeneratedWorkflowSkeleton(skeletonResp.WorkflowYAML)
			}
			if err != nil {
				_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("phase1 skeleton invalid: %s", err))
				return asyncjob.Result{ErrorCode: "generation_skeleton_invalid"}, fmt.Errorf("phase1 skeleton invalid: %w", err)
			}
		}
		skeletonUpdates := map[string]any{
			"generate_status": generateStatusSkeletonDone,
			"updated_at":      time.Now().UTC(),
		}
		skeletonResp.WorkflowYAML = ensureGeneratedWorkflowIDAvailable(ctx, db, draft, skeletonResp.WorkflowYAML)
		setWorkflowYAMLUpdate(skeletonUpdates, skeletonResp.WorkflowYAML)
		if err := saveGeneratedDraftUpdates(ctx, db, payload.DraftID, job, skeletonUpdates); err != nil {
			if errors.Is(err, errWorkflowDraftGenerationCanceled) {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, err
			}
			_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("save skeleton: %s", err))
			return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("save skeleton: %w", err)
		}
		progress++
		reportGenerateProgress(reporter, progress, progressTotal)
	}

	// ── Phase 2: State Machine ───────────────────────────────────────────────
	stateResp := &algo.GenerateStateMachineResponse{StateYAML: draft.StateYAMLContent}
	if shouldRunGeneratePhase(startPhase, generatePhaseStateMachine) {
		var err error
		stateResp, err = algo.GenerateStateMachine(ctx, algo.GenerateStateMachineRequest{
			Name:             draft.Name,
			WorkflowYAML:     skeletonResp.WorkflowYAML,
			DesignBrief:      designBrief,
			WorkflowAnalysis: payload.SelectedCandidateJSON,
			LLMConfig:        llmConfig,
		})
		if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
		}
		if err != nil {
			_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("phase2 state_machine: %s", err))
			return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, fmt.Errorf("phase2 state_machine: %w", err)
		}
	}
	// Use the (possibly slot-repaired) workflow_yaml returned by Phase 2.
	// Falls back to Phase 1 output when Phase 2 did not modify it.
	finalWorkflowYAML := skeletonResp.WorkflowYAML
	if stateResp.WorkflowYAML != "" {
		finalWorkflowYAML = stateResp.WorkflowYAML
	}
	var skillCapabilityMappings map[string]any
	if mappings := requiredCapabilityMappingsForDraft(db, draft.ID, draft.SourceAnalysisID); mappings != nil {
		skillCapabilityMappings = mappings
		var injected []string
		finalWorkflowYAML, stateResp.StateYAML, injected = injectSkillCapabilitiesIntoWorkflow(finalWorkflowYAML, stateResp.StateYAML, mappings)
		if len(injected) > 0 {
			stateResp.Warnings = append(stateResp.Warnings, "已根据 Skill 依赖补齐 Workflow 工具/能力声明: "+strings.Join(injected, ", "))
		}
	}
	if alignedWorkflowYAML, changed, alignErr := alignGeneratedWorkflowTabs(finalWorkflowYAML, stateResp.StateYAML); alignErr == nil && changed {
		finalWorkflowYAML = alignedWorkflowYAML
		stateResp.Warnings = append(stateResp.Warnings, "已补齐 Workflow 步骤页签，使界面步骤与实际执行步骤一致")
	}
	if err := validateGeneratedWorkflowSkeleton(finalWorkflowYAML); err != nil {
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, fmt.Sprintf("phase2 workflow invalid: %s", err))
		return asyncjob.Result{ErrorCode: "generation_skeleton_invalid"}, fmt.Errorf("phase2 workflow invalid: %w", err)
	}
	stateDiagnostics := diagnoseWorkflowWithProfile(finalWorkflowYAML, stateResp.StateYAML, "", "{}", graphengine.ProfileGenerationPhase)
	if hasDiagnosticErrorsForTarget(stateDiagnostics, "statemachine") {
		repairResp, repairErr := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
			WorkflowYAML: finalWorkflowYAML,
			StateYAML:    stateResp.StateYAML,
			RepairHint:   "Fix the generated workflow.yaml and scenario/state.yml so the graph compiler has no errors. Return complete final YAML.",
			Diagnostics:  repairDiagnosticsPayload(stateDiagnostics),
			Target:       "statemachine",
			LLMConfig:    llmConfig,
		})
		if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
		}
		if repairErr == nil {
			if repairResp.WorkflowYAML != "" {
				finalWorkflowYAML = repairResp.WorkflowYAML
			}
			if repairResp.StateYAML != "" {
				stateResp.StateYAML = repairResp.StateYAML
			}
			if alignedWorkflowYAML, changed, alignErr := alignGeneratedWorkflowTabs(finalWorkflowYAML, stateResp.StateYAML); alignErr == nil && changed {
				finalWorkflowYAML = alignedWorkflowYAML
			}
			stateDiagnostics = diagnoseWorkflowWithProfile(finalWorkflowYAML, stateResp.StateYAML, "", "{}", graphengine.ProfileGenerationPhase)
		}
	}
	if hasDiagnosticErrorsForTarget(stateDiagnostics, "statemachine") {
		message := "phase2 state_machine validation failed: " + diagnosticsJSON(stateDiagnostics)
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, message)
		return asyncjob.Result{ErrorCode: "generation_state_invalid"}, fmt.Errorf("%s", message)
	}
	if shouldRunGeneratePhase(startPhase, generatePhaseStateMachine) {
		var stepIOWarnings []string
		finalWorkflowYAML, stateResp.StateYAML, stepIOWarnings = finalizeStepIOAfterStateMachine(ctx, finalWorkflowYAML, stateResp.StateYAML, llmConfig)
		if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
		}
		if len(stepIOWarnings) > 0 {
			stateResp.Warnings = append(stateResp.Warnings, stepIOWarnings...)
		}
		stateUpdates := map[string]any{
			"state_yaml_content": stateResp.StateYAML,
			"generate_status":    generateStatusStateDone,
			"updated_at":         time.Now().UTC(),
		}
		setWorkflowYAMLUpdate(stateUpdates, finalWorkflowYAML)
		if len(stateResp.Warnings) > 0 {
			stateUpdates["generate_warning"] = strings.Join(stateResp.Warnings, "; ")
		}
		if err := saveGeneratedDraftUpdates(ctx, db, payload.DraftID, job, stateUpdates); err != nil {
			if errors.Is(err, errWorkflowDraftGenerationCanceled) {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, err
			}
			return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("save state_machine: %w", err)
		}
		progress++
		reportGenerateProgress(reporter, progress, progressTotal)
	}

	// ── Phase 3: Scenario + Scripts ──────────────────────────────────────────
	scenarioResp, err := algo.GenerateScenarioScripts(ctx, algo.GenerateScenarioScriptsRequest{
		Name:          draft.Name,
		WorkflowYAML:  finalWorkflowYAML,
		StateYAML:     stateResp.StateYAML,
		DesignBrief:   designBrief,
		SourceScripts: payload.ReusableScripts,
		LLMConfig:     llmConfig,
	})
	if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
		return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
	}
	if err != nil {
		message := fmt.Sprintf("phase3 scenario_scripts failed: %s", err)
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, message)
		return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, fmt.Errorf("%s", message)
	}
	if err := validateGeneratedScenarioContent(scenarioResp.ScenarioMD, stateResp.StateYAML); err != nil {
		repaired, repairErr := repairGeneratedScenario(ctx, finalWorkflowYAML, stateResp.StateYAML, scenarioResp.ScenarioMD, err, llmConfig)
		if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
		}
		if repairErr == nil {
			scenarioResp.ScenarioMD = repaired
			err = validateGeneratedScenarioContent(scenarioResp.ScenarioMD, stateResp.StateYAML)
		}
		if err != nil {
			message := fmt.Sprintf("phase3 scenario_scripts invalid: %s", err)
			_ = markGenerateFailedForAttempt(db, payload.DraftID, job, message)
			return asyncjob.Result{ErrorCode: "generation_scenario_invalid"}, fmt.Errorf("%s", message)
		}
	}

	// Encode scripts map as JSON string for storage.
	scriptsJSON := "{}"
	finalScripts := map[string]string{}
	for path, content := range payload.ReusableScripts {
		finalScripts[path] = content
	}
	for path, content := range scenarioResp.Scripts {
		finalScripts[path] = content
	}
	if len(finalScripts) > 0 {
		if b, jerr := json.Marshal(finalScripts); jerr == nil {
			scriptsJSON = string(b)
		}
	}
	if withBoundaries, changed := injectExecutionBoundariesIntoStateSteps(stateResp.StateYAML); changed {
		stateResp.StateYAML = withBoundaries
	}
	if skillCapabilityMappings != nil {
		var injected []string
		finalWorkflowYAML, stateResp.StateYAML, injected = injectSkillCapabilitiesIntoWorkflow(finalWorkflowYAML, stateResp.StateYAML, skillCapabilityMappings)
		if len(injected) > 0 {
			scenarioResp.Warnings = append(scenarioResp.Warnings, "已在最终校验前补齐 Skill 依赖工具/能力声明: "+strings.Join(injected, ", "))
		}
	}
	if alignedWorkflowYAML, changed, alignErr := alignGeneratedWorkflowTabs(finalWorkflowYAML, stateResp.StateYAML); alignErr == nil && changed {
		finalWorkflowYAML = alignedWorkflowYAML
	}
	finalDiagnostics := diagnoseWorkflowWithProfile(finalWorkflowYAML, stateResp.StateYAML, scenarioResp.ScenarioMD, scriptsJSON, graphengine.ProfilePublish)
	if hasDiagnosticErrors(finalDiagnostics) {
		var issues []string
		for _, diagnostic := range finalDiagnostics {
			if diagnostic.Severity == "error" {
				issues = append(issues, diagnostic.Path+": "+diagnostic.Message)
			}
		}
		// UI and graph repair use different prompts, but both consume the same
		// authoritative Go diagnostics and are revalidated with publish rules.
		for _, target := range []string{"ui", "statemachine"} {
			if !hasDiagnosticErrorsForTarget(finalDiagnostics, target) {
				continue
			}
			repairResp, repairErr := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
				WorkflowYAML: finalWorkflowYAML,
				StateYAML:    stateResp.StateYAML,
				RepairHint:   "Automatically fix all post-generation validation errors. Preserve intended behavior and return a complete valid result.",
				Warnings:     issues,
				Diagnostics:  repairDiagnosticsPayload(finalDiagnostics),
				Target:       target,
				LLMConfig:    llmConfig,
			})
			if cancelErr := ensureGenerateJobActive(ctx, db, job); cancelErr != nil {
				return asyncjob.Result{ErrorCode: generateErrCanceled}, cancelErr
			}
			if repairErr != nil {
				continue
			}
			if repairResp.StateYAML != "" {
				stateResp.StateYAML = repairResp.StateYAML
			}
			if repairResp.WorkflowYAML != "" {
				finalWorkflowYAML = repairResp.WorkflowYAML
			}
			if withBoundaries, changed := injectExecutionBoundariesIntoStateSteps(stateResp.StateYAML); changed {
				stateResp.StateYAML = withBoundaries
			}
			if skillCapabilityMappings != nil {
				finalWorkflowYAML, stateResp.StateYAML, _ = injectSkillCapabilitiesIntoWorkflow(finalWorkflowYAML, stateResp.StateYAML, skillCapabilityMappings)
			}
			if alignedWorkflowYAML, changed, alignErr := alignGeneratedWorkflowTabs(finalWorkflowYAML, stateResp.StateYAML); alignErr == nil && changed {
				finalWorkflowYAML = alignedWorkflowYAML
			}
			finalDiagnostics = diagnoseWorkflowWithProfile(finalWorkflowYAML, stateResp.StateYAML, scenarioResp.ScenarioMD, scriptsJSON, graphengine.ProfilePublish)
		}
	}
	if hasDiagnosticErrors(finalDiagnostics) {
		message := "generation validation failed: " + diagnosticsJSON(finalDiagnostics)
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, message)
		return asyncjob.Result{ErrorCode: "generation_coverage_incomplete"}, fmt.Errorf("%s", message)
	}
	var diagnosticWarnings []string
	for _, diagnostic := range finalDiagnostics {
		if diagnostic.Severity == "warning" {
			diagnosticWarnings = append(diagnosticWarnings, diagnostic.Message)
		}
	}
	if err := updateWorkflowGenerationScriptAudit(db.WithContext(ctx), payload.DraftID, draft.SourceAnalysisID, "", finalScripts); err != nil {
		message := fmt.Sprintf("save generated script audit: %s", err)
		_ = markGenerateFailedForAttempt(db, payload.DraftID, job, message)
		return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("%s", message)
	}

	finalUpdates := map[string]any{
		"state_yaml_content": stateResp.StateYAML,
		"scenario_content":   scenarioResp.ScenarioMD,
		"scripts_content":    scriptsJSON,
		"generate_status":    generateStatusDone,
		"generate_error":     "",
		"generate_warning":   mergeWarnings(mergeWarnings(currentGenerateWarning(db, payload.DraftID), strings.Join(scenarioResp.Warnings, "; ")), strings.Join(diagnosticWarnings, "; ")),
		"version":            gorm.Expr("version + 1"),
		"updated_at":         time.Now().UTC(),
	}
	setWorkflowYAMLUpdate(finalUpdates, finalWorkflowYAML)
	if err := saveGeneratedDraftUpdates(ctx, db, payload.DraftID, job, finalUpdates); err != nil {
		if errors.Is(err, errWorkflowDraftGenerationCanceled) {
			return asyncjob.Result{ErrorCode: generateErrCanceled}, err
		}
		return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("save scenario_scripts: %w", err)
	}
	reportGenerateProgress(reporter, progressTotal, progressTotal)

	return asyncjob.Result{}, nil
}

func reportGenerateProgress(reporter asyncjob.Reporter, current, total int64) {
	if reporter == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = reporter.SetProgress(ctx, current, total)
	_ = reporter.Heartbeat(ctx)
}

func ensureGenerateJobActive(ctx context.Context, db *gorm.DB, job asyncjob.Job) error {
	if strings.TrimSpace(job.ID) == "" {
		return nil
	}
	var row orm.AsyncJob
	if err := db.WithContext(ctx).Select("status").Where("id = ?", job.ID).First(&row).Error; err != nil {
		return err
	}
	if row.Status == string(asyncjob.StatusCanceled) {
		return errWorkflowDraftGenerationCanceled
	}
	return nil
}

func saveGeneratedDraftUpdates(ctx context.Context, db *gorm.DB, draftID string, job asyncjob.Job, updates map[string]any) error {
	if err := ensureGenerateJobActive(ctx, db, job); err != nil {
		return err
	}
	return db.WithContext(ctx).Model(&orm.WorkflowDraft{}).Where("id = ? AND deleted_at IS NULL", draftID).Updates(updates).Error
}

func ensureGeneratedWorkflowIDAvailable(ctx context.Context, db *gorm.DB, draft orm.WorkflowDraft, workflowYAML string) string {
	workflowID := extractWorkflowID(workflowYAML)
	if strings.TrimSpace(workflowID) == "" {
		return workflowYAML
	}
	availableID := nextGeneratedWorkflowID(ctx, db, draft.CreatedBy, draft.ID, workflowID)
	if availableID == workflowID {
		return workflowYAML
	}
	return replaceWorkflowYAMLID(workflowYAML, availableID)
}

func nextGeneratedWorkflowID(ctx context.Context, db *gorm.DB, userID, draftID, sourceID string) string {
	base := strings.Trim(strings.TrimSpace(sourceID), "-")
	if base == "" {
		base = "workflow"
	}
	if len(base) > 245 {
		base = strings.TrimRight(base[:245], "-")
	}
	for index := 1; ; index++ {
		candidate := base
		if index > 1 {
			candidate = base + "-" + strconv.Itoa(index)
		}
		var draftCount int64
		db.WithContext(ctx).Model(&orm.WorkflowDraft{}).
			Where("created_by = ? AND plugin_id = ? AND deleted_at IS NULL AND id <> ?", userID, candidate, draftID). // workflow-naming: persistence
			Count(&draftCount)
		var resourceCount int64
		db.WithContext(ctx).Model(&orm.WorkflowResource{}).
			Where("owner_user_id = ? AND plugin_id = ? AND source_draft_id <> ?", userID, candidate, draftID). // workflow-naming: persistence
			Count(&resourceCount)
		if draftCount == 0 && resourceCount == 0 {
			return candidate
		}
	}
}

func generateProgressBase(startPhase string) int64 {
	switch startPhase {
	case generatePhaseSkeleton:
		return 1
	case generatePhaseStateMachine:
		return 2
	case generatePhaseScenarioScripts:
		return 3
	default:
		return 0
	}
}

func bestGenerateResumePhase(draft orm.WorkflowDraft, requested string) string {
	best := generatePhaseDesignBrief
	if strings.TrimSpace(draft.DesignBriefContent) != "" {
		best = generatePhaseSkeleton
	}
	if validateGeneratedWorkflowSkeleton(draft.WorkflowYAMLContent) == nil {
		best = generatePhaseStateMachine
		diagnostics := diagnoseWorkflowWithProfile(
			draft.WorkflowYAMLContent,
			draft.StateYAMLContent,
			"",
			"{}",
			graphengine.ProfileGenerationPhase,
		)
		if !hasDiagnosticErrorsForTarget(diagnostics, "statemachine") {
			best = generatePhaseScenarioScripts
		}
	}
	if requested == "" {
		return best
	}
	if generatePhaseRank(best) > generatePhaseRank(requested) {
		return best
	}
	return requested
}

func manifestOnlySkillPackage(pkg map[string]any) map[string]any {
	b, _ := json.Marshal(pkg)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if files, ok := out["files"].([]any); ok {
		for _, raw := range files {
			if file, ok := raw.(map[string]any); ok {
				delete(file, "content")
			}
		}
	}
	return out
}

func ignoredScriptWarning(report map[string]any) string {
	var ignored []string
	for path, raw := range report {
		item, _ := raw.(map[string]any)
		if item["classification"] == "unsupported" {
			reason, _ := item["reason"].(string)
			ignored = append(ignored, fmt.Sprintf("%s (%s)", path, reason))
		}
	}
	sort.Strings(ignored)
	if len(ignored) == 0 {
		return ""
	}
	return "已忽略不安全脚本: " + strings.Join(ignored, "; ")
}

func mergeWarnings(existing, added string) string {
	existing = strings.TrimSpace(existing)
	added = strings.TrimSpace(added)
	if existing == "" {
		return added
	}
	if added == "" {
		return existing
	}
	return existing + "; " + added
}

func validateGeneratedWorkflowSkeleton(workflowYAML string) error {
	if strings.TrimSpace(workflowYAML) == "" {
		return fmt.Errorf("workflow_yaml is empty")
	}
	var doc generatedWorkflowSkeleton
	if err := yaml.Unmarshal([]byte(workflowYAML), &doc); err != nil {
		return fmt.Errorf("workflow_yaml invalid: %w", err)
	}
	if strings.TrimSpace(doc.ID) == "" {
		return fmt.Errorf("workflow id is required")
	}
	if strings.TrimSpace(doc.Name) == "" {
		return fmt.Errorf("workflow name is required")
	}
	if len(doc.Slots) == 0 {
		return fmt.Errorf("at least one slot is required")
	}
	for index, slot := range doc.Slots {
		if strings.TrimSpace(slot.ID) == "" {
			return fmt.Errorf("slots[%d].id is required", index)
		}
	}
	if len(doc.Steps) == 0 {
		return fmt.Errorf("at least one step is required")
	}
	for index, step := range doc.Steps {
		if strings.TrimSpace(step.ID) == "" {
			return fmt.Errorf("steps[%d].id is required", index)
		}
	}
	return nil
}

// Generation knows that new single-producer pages are steps. Publishing an old
// draft lacks that provenance: an unbound, titled result page may be intentional.
func alignGeneratedWorkflowTabs(workflowYAML, stateYAML string) (string, bool, error) {
	return alignWorkflowTabs(workflowYAML, stateYAML, true)
}

func alignWorkflowUITabsWithStateSteps(workflowYAML, stateYAML string) (string, bool, error) {
	return alignWorkflowTabs(workflowYAML, stateYAML, false)
}

func ownsWorkflowTabTitle(tab map[string]any) bool {
	return tab["label_source"] == "tab" || tab["slot_scope"] == "selected" || len(listValue(tab["status_step_ids"])) > 1
}

// Match the complete output set, regardless of the page's widget order.
// A repeated output set is ambiguous and must not imply ownership.
func tabMaterialsKey(ids []string) string {
	ordered := slices.Clone(ids)
	slices.Sort(ordered)
	return strings.Join(ordered, "\x00")
}

func bindGeneratedStepTabs(doc map[string]any, steps []workflowStepTabCandidate, previous []any) bool {
	byID := make(map[string]workflowStepTabCandidate, len(steps))
	producer := make(map[string]string, len(steps))
	for _, step := range steps {
		byID[step.ID] = step
		key := tabMaterialsKey(step.Outputs)
		if _, seen := producer[key]; seen {
			producer[key] = ""
		} else if key != "" {
			producer[key] = step.ID
		}
	}
	changed := false
	for _, raw := range listValue(doc["steps"]) {
		decl := mapValue(raw)
		if step, ok := byID[scalarAny(decl["id"])]; ok && decl["label"] != nil && decl["label"] != step.displayName() {
			decl["label"] = step.displayName()
			changed = true
		}
	}
	existing := map[string]bool{}
	for _, raw := range previous {
		existing[scalarAny(mapValue(raw)["id"])] = true
	}
	for _, raw := range listValue(mapValue(doc["ui"])["tabs"]) {
		tab := mapValue(raw)
		if tab == nil || ownsWorkflowTabTitle(tab) {
			continue
		}
		step, bound := byID[stepTabID(tab)]
		if !bound {
			// Never appropriate a pre-existing result page during node repair.
			if scalarAny(tab["step_id"]) != "" || existing[scalarAny(tab["id"])] {
				continue
			}
			step = byID[producer[tabMaterialsKey(materialIDsFromList(tab["slots"]))]]
			if step.ID == "" {
				continue
			}
			tab["step_id"] = step.ID
			changed = true
		}
		if len(step.Outputs) > 0 && tab["label"] != step.displayName() {
			tab["label"] = step.displayName()
			changed = true
		}
	}
	return changed
}

// Node integration can change the presentation without going through the
// generation pipeline. Leave its layout, tab order and slot definitions intact.
func bindRepairedWorkflowTabs(base, next workflowRepairSnapshot) string {
	var before, after map[string]any
	if yaml.Unmarshal([]byte(base.WorkflowYAML), &before) != nil || yaml.Unmarshal([]byte(next.WorkflowYAML), &after) != nil {
		return next.WorkflowYAML
	}
	previous := listValue(mapValue(before["ui"])["tabs"])
	if bindGeneratedStepTabs(after, workflowStepMetadata(after, next.StateYAML), previous) {
		if out, err := yaml.Marshal(after); err == nil {
			return string(out)
		}
	}
	return next.WorkflowYAML
}

func alignWorkflowTabs(workflowYAML, stateYAML string, generated bool) (string, bool, error) {
	if strings.TrimSpace(workflowYAML) == "" || strings.TrimSpace(stateYAML) == "" {
		return workflowYAML, false, nil
	}
	var workflowDoc map[string]any
	if err := yaml.Unmarshal([]byte(workflowYAML), &workflowDoc); err != nil {
		return workflowYAML, false, err
	}
	steps := workflowStepTabCandidates(workflowDoc, stateYAML)
	if len(steps) == 0 {
		return workflowYAML, false, nil
	}
	slotDefs := workflowSlotDefsByID(workflowDoc["slots"])
	ui := mapValue(workflowDoc["ui"])
	if ui == nil {
		ui = map[string]any{}
	}
	existingTabs := listValue(ui["tabs"])
	oldTabsYAML, _ := yaml.Marshal(existingTabs)
	changed := generated && bindGeneratedStepTabs(workflowDoc, steps, nil)
	// A shared or independent page can combine materials from several steps.
	// Expanding it into one page per step would discard its layout and title.
	customLayout := false
	for _, raw := range existingTabs {
		tab := mapValue(raw)
		if !ownsWorkflowTabTitle(tab) {
			continue
		}
		key := tabMaterialsKey(materialIDsFromList(tab["slots"]))
		if !slices.ContainsFunc(steps, func(s workflowStepTabCandidate) bool {
			return tabMaterialsKey(s.Outputs) == key && (scalarAny(tab["step_id"]) == "" || stepTabID(tab) == s.ID)
		}) {
			customLayout = true
			break
		}
	}
	if len(steps) == 1 || customLayout {
		for _, raw := range existingTabs {
			tab := mapValue(raw)
			for _, step := range steps {
				if stepTabID(tab) == step.ID {
					step.applyTabLabel(tab)
					break
				}
			}
		}
		if after, _ := yaml.Marshal(existingTabs); !changed && string(after) == string(oldTabsYAML) {
			return workflowYAML, false, nil
		}
		out, err := yaml.Marshal(workflowDoc)
		return string(out), true, err
	}
	nextTabs := make([]any, 0, len(steps))
	usedExisting := map[int]bool{}
	existingStepByIndex := map[int]string{}
	alignedByStep := map[string]any{}
	stepIDs := map[string]bool{}
	for _, step := range steps {
		stepIDs[step.ID] = true
	}
	for _, step := range steps {
		tab, index := findExistingTabForStep(existingTabs, step, usedExisting, stepIDs)
		slotIDs := step.Outputs
		if len(slotIDs) == 0 && tab != nil {
			slotIDs = materialIDsFromList(tab["slots"])
		}
		// Approval and side-effect-only steps have no material to display. Never
		// borrow another step's outputs: exposed materials may appear only once.
		if len(slotIDs) == 0 {
			continue
		}
		if tab == nil {
			tab = map[string]any{}
		} else {
			usedExisting[index] = true
			existingStepByIndex[index] = step.ID
		}
		step.applyTabLabel(tab)
		tab["id"] = step.ID
		tab["step_id"] = step.ID
		if strings.TrimSpace(scalarAny(tab["layout"])) == "" {
			tab["layout"] = "vertical"
		}
		tab["slots"] = workflowTabSlotDefs(slotIDs, slotDefs)
		alignedByStep[step.ID] = tab
	}
	// Explicit UI order is independent of node declarations. Retain the existing
	// relative order, inserting missing pages before their later flow candidates.
	// A legacy result-only UI therefore expands to flow order, while an authored
	// result-first or parallel-branch layout is not silently rearranged at publish.
	for index := range existingTabs {
		if id, ok := existingStepByIndex[index]; ok {
			nextTabs = append(nextTabs, alignedByStep[id])
		}
	}
	for i, step := range steps {
		tab, exists := alignedByStep[step.ID]
		if !exists {
			continue
		}
		present := false
		for _, raw := range nextTabs {
			if mapValue(raw)["step_id"] == step.ID {
				present = true
				break
			}
		}
		if present {
			continue
		}
		later := map[string]bool{}
		for _, candidate := range steps[i+1:] {
			later[candidate.ID] = true
		}
		at := len(nextTabs)
		for index, raw := range nextTabs {
			if later[scalarAny(mapValue(raw)["step_id"])] {
				at = index
				break
			}
		}
		nextTabs = append(nextTabs, nil)
		copy(nextTabs[at+1:], nextTabs[at:])
		nextTabs[at] = tab
	}
	if len(nextTabs) == 0 {
		return workflowYAML, false, nil
	}
	nextTabsYAML, _ := yaml.Marshal(nextTabs)
	if !changed && string(oldTabsYAML) == string(nextTabsYAML) {
		return workflowYAML, false, nil
	}
	ui["tabs"] = nextTabs
	workflowDoc["ui"] = ui
	out, err := yaml.Marshal(workflowDoc)
	if err != nil {
		return workflowYAML, false, err
	}
	return string(out), true, nil
}

// Match the editor and panel: an explicit binding wins, then the tab ID.
func stepTabID(tab map[string]any) string {
	if id := scalarAny(tab["step_id"]); id != "" {
		return id
	}
	return scalarAny(tab["id"])
}

func (step workflowStepTabCandidate) displayName() string {
	if step.Label != "" {
		return step.Label
	}
	return step.ID
}

// A dedicated stage uses the editor name, including its ID fallback. A result
// page, a review of another step's artifacts or a shared tab owns its title.
func (step workflowStepTabCandidate) applyTabLabel(tab map[string]any) {
	if title := scalarAny(tab["label"]); title != "" {
		// A page matched by outputs alone owns its title. Preserve this fact
		// before normalization assigns the producer's ID and step_id.
		if (stepTabID(tab) != step.ID && title != step.displayName()) || len(step.Outputs) == 0 {
			tab["label_source"] = "tab"
		}
		if ownsWorkflowTabTitle(tab) {
			return
		}
	}
	tab["label"] = step.displayName()
}

// The graph editor reads state.yml and falls back to the node ID. A legacy
// declaration in workflow.yaml is authoritative only if there is no graph node.
func workflowStepMetadata(workflowDoc map[string]any, stateYAML string) []workflowStepTabCandidate {
	stateSteps := stateStepsByID(stateYAML)
	stepsRaw := listValue(workflowDoc["steps"])
	steps := make([]workflowStepTabCandidate, 0, len(stepsRaw))
	for _, raw := range stepsRaw {
		stepMap := catalogStringMap(raw)
		if stepMap == nil {
			continue
		}
		id := strings.TrimSpace(scalarAny(stepMap["id"]))
		if id == "" {
			continue
		}
		state, inGraph := stateSteps[id]
		label := scalarAny(state["label"])
		if !inGraph {
			label = scalarAny(stepMap["label"])
		}
		steps = append(steps, workflowStepTabCandidate{
			ID:      id,
			Label:   label,
			Outputs: materialIDsFromList(state["outputs"]),
		})
	}
	return steps
}

func workflowStepTabCandidates(workflowDoc map[string]any, stateYAML string) []workflowStepTabCandidate {
	steps := workflowStepMetadata(workflowDoc, stateYAML)
	// Use the shared graph compiler for deterministic default presentation order.
	// It understands both state step formats, branches and virtual terminals.
	// Nodes missing from a partial order retain declaration order at the end.
	workflowYAML, err := yaml.Marshal(workflowDoc)
	if err != nil {
		return steps
	}
	compiled := graphengine.Compile(string(workflowYAML), stateYAML, "", graphengine.ProfileEditor)
	if compiled.Graph != nil {
		rank := map[string]int{}
		for i, id := range compiled.Graph.StaticOrder {
			rank[id] = i
		}
		sort.SliceStable(steps, func(i, j int) bool {
			left, leftKnown := rank[steps[i].ID]
			right, rightKnown := rank[steps[j].ID]
			if leftKnown != rightKnown {
				return leftKnown
			}
			return leftKnown && left < right
		})
	}
	return steps
}

func stateStepsByID(stateYAML string) map[string]map[string]any {
	var stateDoc map[string]any
	if err := yaml.Unmarshal([]byte(stateYAML), &stateDoc); err != nil {
		return nil
	}
	out := map[string]map[string]any{}
	switch rawSteps := stateDoc["steps"].(type) {
	case map[string]any:
		for stepID, raw := range rawSteps {
			out[stepID] = mapValue(raw)
		}
	case []any:
		for _, raw := range rawSteps {
			stepMap := mapValue(raw)
			stepID := strings.TrimSpace(scalarAny(stepMap["id"]))
			if stepID != "" {
				out[stepID] = stepMap
			}
		}
	}
	return out
}

func workflowSlotDefsByID(raw any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, item := range listValue(raw) {
		slotMap := mapValue(item)
		if slotMap == nil {
			continue
		}
		id := strings.TrimSpace(scalarAny(slotMap["id"]))
		if id == "" {
			continue
		}
		copyMap := map[string]any{}
		for key, value := range slotMap {
			copyMap[key] = value
		}
		if strings.TrimSpace(scalarAny(copyMap["label"])) == "" {
			copyMap["label"] = humanizeWorkflowID(id)
		}
		if strings.TrimSpace(scalarAny(copyMap["type"])) == "" {
			copyMap["type"] = "text"
		}
		out[id] = copyMap
	}
	return out
}

func workflowTabSlotDefs(slotIDs []string, slotDefs map[string]map[string]any) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(slotIDs))
	for _, id := range slotIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		slot := map[string]any{"id": id, "label": humanizeWorkflowID(id), "type": "text"}
		if def := slotDefs[id]; def != nil {
			slot = map[string]any{}
			for key, value := range def {
				slot[key] = value
			}
			slot["id"] = id
			if strings.TrimSpace(scalarAny(slot["label"])) == "" {
				slot["label"] = humanizeWorkflowID(id)
			}
			if strings.TrimSpace(scalarAny(slot["type"])) == "" {
				slot["type"] = "text"
			}
		}
		out = append(out, slot)
	}
	return out
}

func findExistingTabForStep(tabs []any, step workflowStepTabCandidate, used map[int]bool, stepIDs map[string]bool) (map[string]any, int) {
	for i, raw := range tabs {
		if used[i] {
			continue
		}
		tab := mapValue(raw)
		if tab == nil {
			continue
		}
		if stepTabID(tab) == step.ID {
			return tab, i
		}
	}
	if len(step.Outputs) == 0 {
		return nil, -1
	}
	want := tabMaterialsKey(step.Outputs)
	for i, raw := range tabs {
		if used[i] {
			continue
		}
		tab := mapValue(raw)
		if tab == nil {
			continue
		}
		// An explicitly bound tab belongs to that step even when it displays
		// another step's output (for example a review tab showing its inputs).
		if strings.TrimSpace(scalarAny(tab["step_id"])) != "" || stepIDs[strings.TrimSpace(scalarAny(tab["id"]))] {
			continue
		}
		if tabMaterialsKey(materialIDsFromList(tab["slots"])) == want {
			return tab, i
		}
	}
	return nil, -1
}

func materialIDsFromList(raw any) []string {
	items := listValue(raw)
	if len(items) == 0 {
		if text := strings.TrimSpace(scalarAny(raw)); text != "" {
			return []string{text}
		}
		return nil
	}
	var out []string
	for _, item := range items {
		switch v := item.(type) {
		case string:
			if text := strings.TrimSpace(v); text != "" {
				out = append(out, text)
			}
		default:
			itemMap := mapValue(v)
			id := strings.TrimSpace(scalarAny(firstNonNilAny(itemMap["material"], itemMap["slot"], itemMap["id"])))
			if id != "" {
				out = append(out, id)
			}
		}
	}
	return uniqueStrings(out)
}

func mapValue(raw any) map[string]any {
	if raw == nil {
		return nil
	}
	if out, ok := raw.(map[string]any); ok {
		return out
	}
	data, err := yaml.Marshal(raw)
	if err != nil {
		return nil
	}
	var out map[string]any
	if yaml.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

func listValue(raw any) []any {
	if raw == nil {
		return nil
	}
	if out, ok := raw.([]any); ok {
		return out
	}
	data, err := yaml.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []any
	if yaml.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

func scalarAny(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func firstNonNilAny(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func humanizeWorkflowID(id string) string {
	parts := strings.FieldsFunc(id, func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	label := strings.Join(parts, " ")
	if label == "" {
		return id
	}
	return label
}

func validateGeneratedScenarioContent(scenarioMD, stateYAML string) error {
	content := strings.TrimSpace(scenarioMD)
	if content == "" {
		return fmt.Errorf("scenario.md is empty")
	}
	placeholderPatterns := []string{
		"暂无描述",
		"待补充",
		"todo",
		"tbd",
		"no description",
		"placeholder",
	}
	lowerContent := strings.ToLower(content)
	for _, pattern := range placeholderPatterns {
		if strings.Contains(lowerContent, strings.ToLower(pattern)) {
			return fmt.Errorf("scenario.md contains placeholder text: %s", pattern)
		}
	}
	var stateDoc struct {
		Steps any `yaml:"steps"`
	}
	if err := yaml.Unmarshal([]byte(stateYAML), &stateDoc); err != nil {
		return fmt.Errorf("state_yaml invalid while checking scenario.md: %w", err)
	}
	var stepIDs []string
	switch steps := stateDoc.Steps.(type) {
	case map[string]any:
		for id := range steps {
			stepIDs = append(stepIDs, id)
		}
	case []any:
		for _, raw := range steps {
			step, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid scenario step")
			}
			id, _ := step["id"].(string)
			stepIDs = append(stepIDs, id)
		}
	default:
		return fmt.Errorf("state_yaml has no valid steps")
	}
	sort.Strings(stepIDs)
	headings := regexp.MustCompile(`(?m)^(#{1,6})[\t ]+([^\r\n]+)`).FindAllStringSubmatchIndex(content, -1)
	for _, stepID := range stepIDs {
		if strings.TrimSpace(stepID) == "" {
			continue
		}
		// References in a summary, TOC or preceding step are not the step's
		// documentation. Match its heading, then inspect that section's body.
		idPattern := regexp.MustCompile(`(^|[^a-zA-Z0-9_-])` + regexp.QuoteMeta(stepID) + `([^a-zA-Z0-9_-]|$)`)
		section := ""
		found := false
		for i, heading := range headings {
			if !idPattern.MatchString(content[heading[4]:heading[5]]) {
				continue
			}
			found = true
			end := len(content)
			level := heading[3] - heading[2]
			for _, next := range headings[i+1:] {
				if next[3]-next[2] <= level {
					end = next[0]
					break
				}
			}
			section = strings.TrimSpace(content[heading[1]:end])
			break
		}
		if !found {
			return fmt.Errorf("scenario.md does not document step %s", stepID)
		}
		if section == "" {
			return fmt.Errorf("scenario.md has no description after step %s", stepID)
		}
		section = strings.TrimSpace(strings.Trim(section, "()[]#- \t\r\n"))
		if len([]rune(section)) < 24 {
			return fmt.Errorf("scenario.md description for step %s is too short", stepID)
		}
	}
	return nil
}

func repairGeneratedSkeleton(ctx context.Context, workflowYAML, designBrief string, llmConfig map[string]any) (string, error) {
	resp, err := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
		WorkflowYAML: workflowYAML,
		StateYAML:    "initial: __start__\nsteps: {}\ntransitions:\n  __start__:\n    - to: __end__\n",
		RepairHint:   "Fix workflow.yaml so it has a valid id, name, slots, steps, and ui layout. Return complete workflow_yaml.",
		Warnings:     []string{designBrief},
		Target:       "statemachine",
		LLMConfig:    llmConfig,
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.WorkflowYAML) == "" {
		return "", fmt.Errorf("repair returned empty workflow_yaml")
	}
	return resp.WorkflowYAML, nil
}

func repairGeneratedScenario(ctx context.Context, workflowYAML, stateYAML, scenarioMD string, cause error, llmConfig map[string]any) (string, error) {
	resp, err := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
		WorkflowYAML: workflowYAML,
		StateYAML:    stateYAML,
		ScenarioMD:   scenarioMD,
		RepairHint:   "Fix or complete scenario.md so every state-machine step is documented with meaningful instructions.",
		Warnings:     []string{cause.Error()},
		Target:       "scenario",
		LLMConfig:    llmConfig,
	})
	if err != nil {
		return "", err
	}
	repaired := resp.ScenarioMD
	if repaired == "" {
		repaired = resp.StateYAML
	}
	if strings.TrimSpace(repaired) == "" {
		return "", fmt.Errorf("repair returned empty scenario.md")
	}
	return repaired, nil
}

func normalizeGenerateStartPhase(phase string) string {
	switch strings.TrimSpace(strings.ToLower(phase)) {
	case "", "brief", "design", "design_brief":
		return generatePhaseDesignBrief
	case "workflow", "workflow_yaml", "skeleton":
		return generatePhaseSkeleton
	case "state", "state_yaml", "state_machine":
		return generatePhaseStateMachine
	case "scenario", "scenario_md", "scripts", "scenario_scripts":
		return generatePhaseScenarioScripts
	default:
		return ""
	}
}

func generatePhaseRank(phase string) int {
	switch phase {
	case generatePhaseDesignBrief:
		return 0
	case generatePhaseSkeleton:
		return 1
	case generatePhaseStateMachine:
		return 2
	case generatePhaseScenarioScripts:
		return 3
	default:
		return -1
	}
}

func shouldRunGeneratePhase(startPhase, phase string) bool {
	return generatePhaseRank(phase) >= generatePhaseRank(startPhase)
}

func generateStatusForStartPhase(phase string) string {
	switch phase {
	case generatePhaseSkeleton:
		return generateStatusBriefDone
	case generatePhaseStateMachine:
		return generateStatusSkeletonDone
	case generatePhaseScenarioScripts:
		return generateStatusStateDone
	default:
		return generateStatusGenerating
	}
}

func validateGenerateResumePoint(draft orm.WorkflowDraft, startPhase string) error {
	if startPhase == "" {
		return fmt.Errorf("invalid start_phase")
	}
	switch startPhase {
	case generatePhaseDesignBrief:
		return nil
	case generatePhaseSkeleton:
		if strings.TrimSpace(draft.DesignBriefContent) == "" {
			return fmt.Errorf("design brief is not available")
		}
		return nil
	case generatePhaseStateMachine:
		return validateGeneratedWorkflowSkeleton(draft.WorkflowYAMLContent)
	case generatePhaseScenarioScripts:
		if err := validateGeneratedWorkflowSkeleton(draft.WorkflowYAMLContent); err != nil {
			return err
		}
		diagnostics := diagnoseWorkflowWithProfile(
			draft.WorkflowYAMLContent,
			draft.StateYAMLContent,
			"",
			"{}",
			graphengine.ProfileGenerationPhase,
		)
		if hasDiagnosticErrorsForTarget(diagnostics, "statemachine") {
			return fmt.Errorf("state machine is not valid")
		}
		return nil
	default:
		return fmt.Errorf("invalid start_phase")
	}
}

func currentGenerateWarning(db *gorm.DB, draftID string) string {
	var draft orm.WorkflowDraft
	if db.Select("generate_warning").Where("id = ? AND deleted_at IS NULL", draftID).First(&draft).Error != nil {
		return ""
	}
	return draft.GenerateWarning
}

func markGenerateFailed(db *gorm.DB, draftID string, errMsg string) error {
	phase, code, recoverable := classifyGenerationFailure(errMsg)
	return db.Model(&orm.WorkflowDraft{}).Where("id = ? AND deleted_at IS NULL", draftID).Updates(map[string]any{
		"generate_status": generateStatusFailed,
		"generate_error":  generationFailureJSON(phase, code, errMsg, recoverable),
		"updated_at":      time.Now().UTC(),
	}).Error
}

func markGenerateFailedForAttempt(db *gorm.DB, draftID string, job asyncjob.Job, errMsg string) error {
	if generateJobCanceled(db, job) {
		return nil
	}
	phase, code, recoverable := classifyGenerationFailure(errMsg)
	if recoverable && generationJobHasAttemptsRemaining(db, job) {
		status := generateStatusForFailureRetry(db, draftID, phase)
		return db.Model(&orm.WorkflowDraft{}).Where("id = ? AND deleted_at IS NULL", draftID).Updates(map[string]any{
			"generate_status":  status,
			"generate_warning": fmt.Sprintf("可恢复异常，系统正在自动重试：%s", stripGenerationFailureForWarning(errMsg)),
			"updated_at":       time.Now().UTC(),
		}).Error
	}
	return db.Model(&orm.WorkflowDraft{}).Where("id = ? AND deleted_at IS NULL", draftID).Updates(map[string]any{
		"generate_status": generateStatusFailed,
		"generate_error":  generationFailureJSON(phase, code, errMsg, recoverable),
		"updated_at":      time.Now().UTC(),
	}).Error
}

func generateJobCanceled(db *gorm.DB, job asyncjob.Job) bool {
	var row orm.AsyncJob
	if strings.TrimSpace(job.ID) == "" || db.Select("status").Where("id = ?", job.ID).First(&row).Error != nil {
		return false
	}
	return row.Status == string(asyncjob.StatusCanceled)
}

func generationJobHasAttemptsRemaining(db *gorm.DB, job asyncjob.Job) bool {
	var row orm.AsyncJob
	if strings.TrimSpace(job.ID) == "" || db.Where("id = ?", job.ID).First(&row).Error != nil {
		return false
	}
	return row.AttemptCount < row.MaxAttempts
}

func generateStatusForFailureRetry(db *gorm.DB, draftID, phase string) string {
	var draft orm.WorkflowDraft
	if db.Select("design_brief_content", "plugin_yaml_content", "state_yaml_content").Where("id = ? AND deleted_at IS NULL", draftID).First(&draft).Error != nil {
		return generateStatusGenerating
	}
	switch phase {
	case "scenario_scripts", "validation":
		if err := validateGenerateResumePoint(draft, generatePhaseScenarioScripts); err == nil {
			return generateStatusStateDone
		}
		fallthrough
	case "state_machine":
		if err := validateGenerateResumePoint(draft, generatePhaseStateMachine); err == nil {
			return generateStatusSkeletonDone
		}
		fallthrough
	case "skeleton":
		if err := validateGenerateResumePoint(draft, generatePhaseSkeleton); err == nil {
			return generateStatusBriefDone
		}
	}
	return generateStatusGenerating
}

func stripGenerationFailureForWarning(message string) string {
	message = stripGenerationFailurePrefix(message)
	if len([]rune(message)) <= 160 {
		return message
	}
	runes := []rune(message)
	return string(runes[:160]) + "..."
}

func stripGenerationFailurePrefix(message string) string {
	replacements := []string{
		"phase-1 analysis:",
		"phase1 analysis:",
		"phase0 design_brief:",
		"phase1 skeleton invalid:",
		"phase1 skeleton:",
		"phase2 state_machine validation failed:",
		"phase2 state_machine:",
		"phase2 workflow invalid:",
		"phase3 scenario_scripts failed:",
		"phase3 scenario_scripts invalid:",
		"generation validation failed:",
		"resume point invalid:",
	}
	trimmed := strings.TrimSpace(message)
	lower := strings.ToLower(trimmed)
	for _, prefix := range replacements {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):])
		}
	}
	return trimmed
}

func classifyGenerationFailure(message string) (string, string, bool) {
	lower := strings.ToLower(message)
	switch {
	case strings.HasPrefix(message, "MODEL_NOT_CONFIGURED:"):
		return "model_configuration", "MODEL_NOT_CONFIGURED", false
	case strings.HasPrefix(message, "MODEL_CONFIG_LOAD_FAILED:"):
		return "model_configuration", "MODEL_CONFIG_LOAD_FAILED", true
	case strings.HasPrefix(message, "MODEL_CONFIG_CHECK_FAILED:"):
		return "model_configuration", "MODEL_CONFIG_CHECK_FAILED", true
	case strings.Contains(lower, "resume point"):
		return "resume", "GENERATION_RESUME_INVALID", false
	case strings.Contains(lower, "analysis"):
		return "analysis", "GENERATION_ANALYSIS_FAILED", true
	case strings.Contains(lower, "design_brief"):
		return "design_brief", "GENERATION_BRIEF_FAILED", true
	case strings.Contains(lower, "skeleton"):
		return "skeleton", "GENERATION_SKELETON_FAILED", true
	case strings.Contains(lower, "state_machine") || strings.Contains(lower, "state machine"):
		return "state_machine", "GENERATION_STATE_MACHINE_FAILED", true
	case strings.Contains(lower, "scenario_scripts") || strings.Contains(lower, "scenario.md"):
		return "scenario_scripts", "GENERATION_SCENARIO_FAILED", true
	case strings.Contains(lower, "validation"):
		return "validation", "GENERATION_VALIDATION_FAILED", true
	default:
		return "unknown", "GENERATION_FAILED", true
	}
}

func generationFailureJSON(phase, code, message string, recoverable bool) string {
	suggestions := []string{
		"可从失败阶段继续生成，系统会复用前面已完成的内容。",
		"如果已生成 Workflow 草稿，可先打开详情页查看并使用 AI 修复。",
	}
	if !recoverable {
		suggestions = []string{"请先修复 Skill 内容、权限或转换起点后再重新发起转换。"}
	}
	if phase == "model_configuration" {
		suggestions = []string{"请检查同一 LazyMind 实例、同一用户的“模型与服务”配置及算法服务状态。"}
	}
	body, err := json.Marshal(map[string]any{
		"phase":       phase,
		"code":        code,
		"recoverable": recoverable,
		"message":     message,
		"suggestions": suggestions,
	})
	if err != nil {
		return message
	}
	return string(body)
}

func handleWorkflowDraftRepairJob(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (asyncjob.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, algo.WorkflowRepairTimeout)
	defer cancel()
	var payload workflowDraftRepairPayload
	if err := json.Unmarshal(job.PayloadJSON, &payload); err != nil {
		return asyncjob.Result{ErrorCode: generateErrInvalidPayload}, fmt.Errorf("decode repair payload: %w", err)
	}

	log.Printf("[repair_job] START draft_id=%s user_id=%s target=%q prev_status=%q warnings=%v hint_len=%d",
		payload.DraftID, payload.UserID, payload.Target, payload.PrevStatus,
		payload.Warnings, len(payload.RepairHint))

	db := store.DB()
	if db == nil {
		return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("db unavailable")
	}
	if !isCurrentWorkflowRepair(payload) && payload.RepairRunID != "" {
		_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "repairing", "updated_at": time.Now().UTC()}).Error
	}

	var draft orm.WorkflowDraft
	if isCurrentWorkflowRepair(payload) {
		err := db.Transaction(func(tx *gorm.DB) error {
			current, owns, err := lockWorkflowRepairOwner(tx, payload)
			if err != nil {
				return err
			}
			if !owns || current.Version != payload.DraftVersion {
				return errRepairStaleDraft
			}
			draft = current
			return tx.Model(&orm.WorkflowRepairRun{}).Where("id = ?", payload.RepairRunID).Updates(map[string]any{"status": "repairing", "updated_at": time.Now().UTC()}).Error
		})
		if err != nil {
			finishErr := finishNodeIntegrationFailure(db, payload, "stale", "E_REPAIR_STALE_DRAFT", "草稿或修复任务已更新，本次修复未应用。请基于最新草稿重新修复。")
			return asyncjob.Result{ErrorCode: "repair_stale_draft"}, errors.Join(err, finishErr)
		}
	} else if err := db.Where("id = ? AND deleted_at IS NULL", payload.DraftID).First(&draft).Error; err != nil {
		log.Printf("[repair_job] draft not found draft_id=%s err=%v", payload.DraftID, err)
		return asyncjob.Result{ErrorCode: generateErrDraftNotFound}, fmt.Errorf("draft not found: %w", err)
	}
	if draft.Version != payload.DraftVersion {
		if payload.RepairRunID != "" {
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "stale", "updated_at": time.Now().UTC()}).Error
		}
		return asyncjob.Result{ErrorCode: "repair_stale_draft"}, fmt.Errorf("repair stale draft")
	}
	log.Printf("[repair_job] draft loaded draft_id=%s workflow_yaml_len=%d state_yaml_len=%d version=%d",
		payload.DraftID, len(draft.WorkflowYAMLContent), len(draft.StateYAMLContent), draft.Version)

	restoreStatus := func(repairErr string, diagnostics ...repairDiagnostic) {
		updates := map[string]any{
			"generate_status": payload.PrevStatus,
			"updated_at":      time.Now().UTC(),
		}
		if repairErr != "" {
			updates["generate_warning"] = "[修复失败] " + repairErr
		}
		log.Printf("[repair_job] RESTORE draft_id=%s status=%q warning=%q",
			payload.DraftID, payload.PrevStatus, updates["generate_warning"])
		result := db.Model(&orm.WorkflowDraft{}).Where("id = ? AND version = ? AND generate_status = ? AND deleted_at IS NULL", payload.DraftID, payload.DraftVersion, generateStatusRepairing).Updates(updates)
		if result.Error == nil && result.RowsAffected == 1 && payload.RepairRunID != "" {
			// diagnostics_after_json is written by the validation path with the
			// structured report. Do not replace it with a generic error string.
			runUpdates := map[string]any{"status": "failed", "updated_at": time.Now().UTC()}
			if len(diagnostics) > 0 {
				runUpdates["diagnostics_after_json"] = diagnosticsJSON(diagnostics)
			}
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(runUpdates).Error
		}
	}
	restoreCallFailure := func(err error) {
		diagnostic := workflowRepairCallDiagnostic(err)
		restoreStatus(diagnostic.Message, diagnostic)
	}

	// Resolve credentials only when the job runs. A stored bearer handle
	// could be stale after a restart or an account switch.
	model, modelErr := resolveWorkflowModel(ctx, db, payload.UserID)
	if modelErr != nil {
		result := asyncjob.Result{ErrorCode: modelErr.Code, Permanent: modelErr.Code == "MODEL_NOT_CONFIGURED"}
		if payload.RepairRunID != "" {
			finishErr := finishNodeIntegrationFailure(db, payload, "failed", modelErr.Code, modelErr.Message)
			return result, errors.Join(modelErr, finishErr)
		}
		restoreStatus(modelErr.Message)
		return result, modelErr
	}
	llmConfig := model.Config
	if isCurrentWorkflowRepair(payload) {
		return handleNodeIntegrationRepair(ctx, db, draft, payload, llmConfig)
	}
	if payload.Target == "scripts" || payload.Target == "full" {
		snapshot := workflowRepairSnapshot{
			WorkflowYAML: draft.WorkflowYAMLContent,
			StateYAML:    draft.StateYAMLContent,
			ScenarioMD:   draft.ScenarioContent,
			Scripts:      scriptsFromDraft(draft.ScriptsContent),
		}
		var allWarnings []string
		if payload.Target == "full" {
			stateResp, callErr := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{WorkflowYAML: snapshot.WorkflowYAML, StateYAML: snapshot.StateYAML, ScenarioMD: snapshot.ScenarioMD, Scripts: snapshot.Scripts, RepairHint: payload.RepairHint, Warnings: payload.Warnings, Diagnostics: payload.Diagnostics, Target: "statemachine", LLMConfig: llmConfig})
			if callErr != nil {
				restoreCallFailure(callErr)
				return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, callErr
			}
			snapshot = mergeWorkflowRepairResponse(snapshot, stateResp)
			allWarnings = append(allWarnings, stateResp.RemainingWarnings...)
			scenarioResp, callErr := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{WorkflowYAML: snapshot.WorkflowYAML, StateYAML: snapshot.StateYAML, ScenarioMD: snapshot.ScenarioMD, Scripts: snapshot.Scripts, RepairHint: payload.RepairHint, Target: "scenario", LLMConfig: llmConfig})
			if callErr != nil {
				restoreCallFailure(callErr)
				return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, callErr
			}
			if scenarioResp.ScenarioMD == "" && scenarioResp.StateYAML != "" {
				scenarioResp.ScenarioMD = scenarioResp.StateYAML
				scenarioResp.StateYAML = ""
			}
			snapshot = mergeWorkflowRepairResponse(snapshot, scenarioResp)
		}
		scriptResp, callErr := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{WorkflowYAML: snapshot.WorkflowYAML, StateYAML: snapshot.StateYAML, ScenarioMD: snapshot.ScenarioMD, Scripts: snapshot.Scripts, RepairHint: payload.RepairHint, Target: "scripts", LLMConfig: llmConfig})
		if callErr != nil {
			restoreCallFailure(callErr)
			return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, callErr
		}
		snapshot = mergeWorkflowRepairResponse(snapshot, scriptResp)
		allWarnings = append(allWarnings, scriptResp.RemainingWarnings...)
		scriptsBytes, _ := json.Marshal(snapshot.Scripts)
		scriptsJSON := string(scriptsBytes)
		afterDiagnostics := diagnoseWorkflowWithProfile(snapshot.WorkflowYAML, snapshot.StateYAML, snapshot.ScenarioMD, scriptsJSON, graphengine.ProfilePublish)
		if payload.RepairRunID != "" {
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Update("diagnostics_after_json", diagnosticsJSON(afterDiagnostics)).Error
		}
		if hasDiagnosticErrorsForTarget(afterDiagnostics, "full") {
			restoreStatus("repair validation failed")
			return asyncjob.Result{ErrorCode: "repair_validation_failed"}, fmt.Errorf("repair validation failed")
		}
		if err := updateWorkflowGenerationScriptAudit(db.WithContext(ctx), draft.ID, draft.SourceAnalysisID, "", snapshot.Scripts); err != nil {
			restoreStatus("save repaired script audit: " + err.Error())
			return asyncjob.Result{ErrorCode: generateErrSaveFailed}, fmt.Errorf("save repaired script audit: %w", err)
		}
		updates := map[string]any{"state_yaml_content": snapshot.StateYAML, "scenario_content": snapshot.ScenarioMD, "scripts_content": scriptsJSON, "generate_status": payload.PrevStatus, "generate_warning": mergeWarnings(currentGenerateWarning(db, draft.ID), strings.Join(allWarnings, "; ")), "version": draft.Version + 1, "updated_at": time.Now().UTC()}
		setWorkflowYAMLUpdate(updates, snapshot.WorkflowYAML)
		result := db.Model(&orm.WorkflowDraft{}).Where("id = ? AND version = ? AND deleted_at IS NULL", draft.ID, payload.DraftVersion).Updates(updates)
		if result.Error != nil || result.RowsAffected != 1 {
			if payload.RepairRunID != "" {
				_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Update("status", "stale").Error
			}
			return asyncjob.Result{ErrorCode: "repair_stale_draft"}, fmt.Errorf("repair stale draft")
		}
		if payload.RepairRunID != "" {
			files := []string{"workflow.yaml", "scenario/state.yml", "scenario/scenario.md", "scripts"}
			changes, _ := json.Marshal(map[string]any{"files": files})
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "succeeded", "changes_json": string(changes), "updated_at": time.Now().UTC()}).Error
		}
		return asyncjob.Result{}, nil
	}

	if payload.Target == "scenario" {
		scenarioHint := payload.RepairHint
		if scenarioHint == "" {
			scenarioHint = "Fix or complete the scenario.md documentation."
		}
		log.Printf("[repair_job/scenario] calling algo.RepairStateMachine with target=scenario hint_len=%d", len(scenarioHint))
		resp, err := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
			WorkflowYAML: draft.WorkflowYAMLContent,
			StateYAML:    draft.StateYAMLContent,
			ScenarioMD:   draft.ScenarioContent,
			Scripts:      scriptsFromDraft(draft.ScriptsContent),
			RepairHint:   scenarioHint,
			Target:       "scenario",
			Warnings:     payload.Warnings,
			LLMConfig:    llmConfig,
		})
		if err != nil {
			log.Printf("[repair_job/scenario] algo error: %v", err)
			restoreCallFailure(err)
			return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, fmt.Errorf("repair scenario: %w", err)
		}
		log.Printf("[repair_job/scenario] algo returned scenario_md_len=%d (in state_yaml field)", len(resp.StateYAML))
		scenarioMD := resp.ScenarioMD
		if scenarioMD == "" {
			scenarioMD = resp.StateYAML
		}
		if strings.TrimSpace(scenarioMD) == "" {
			scenarioMD = draft.ScenarioContent
		}
		if err := validateGeneratedScenarioContent(scenarioMD, draft.StateYAMLContent); err != nil {
			restoreStatus("repair validation failed: " + err.Error())
			return asyncjob.Result{ErrorCode: "repair_validation_failed"}, fmt.Errorf("repair validation failed: %w", err)
		}
		afterDiagnostics := diagnoseWorkflow(draft.WorkflowYAMLContent, draft.StateYAMLContent, scenarioMD, draft.ScriptsContent)
		if payload.RepairRunID != "" {
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Update("diagnostics_after_json", diagnosticsJSON(afterDiagnostics)).Error
		}
		if hasDiagnosticErrorsForTarget(afterDiagnostics, "scenario") {
			restoreStatus("repair validation failed")
			return asyncjob.Result{ErrorCode: "repair_validation_failed"}, fmt.Errorf("repair validation failed")
		}
		updates := map[string]any{
			"scenario_content": scenarioMD,
			"generate_status":  payload.PrevStatus,
			"generate_warning": "", // clear any previous warning on success
			"version":          draft.Version + 1,
			"updated_at":       time.Now().UTC(),
		}
		result := db.Model(&orm.WorkflowDraft{}).Where("id = ? AND version = ? AND deleted_at IS NULL", draft.ID, payload.DraftVersion).Updates(updates)
		if result.Error != nil || result.RowsAffected != 1 {
			if payload.RepairRunID != "" {
				_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "stale", "updated_at": time.Now().UTC()}).Error
			}
			log.Printf("[repair_job/scenario] DB save failed: %v", err)
			return asyncjob.Result{ErrorCode: "repair_stale_draft"}, fmt.Errorf("save repair: stale draft")
		}
		if payload.RepairRunID != "" {
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "succeeded", "changes_json": `{"files":["scenario/scenario.md"]}`, "updated_at": time.Now().UTC()}).Error
		}
		log.Printf("[repair_job/scenario] SUCCESS draft_id=%s new_version=%d", payload.DraftID, draft.Version+1)
		return asyncjob.Result{}, nil
	}

	// statemachine / ui target
	log.Printf("[repair_job/statemachine] calling algo.RepairStateMachine target=%q hint_len=%d warnings=%v",
		payload.Target, len(payload.RepairHint), payload.Warnings)
	resp, err := algo.RepairStateMachine(ctx, algo.RepairStateMachineRequest{
		WorkflowYAML: draft.WorkflowYAMLContent,
		StateYAML:    draft.StateYAMLContent,
		ScenarioMD:   draft.ScenarioContent,
		Scripts:      scriptsFromDraft(draft.ScriptsContent),
		RepairHint:   payload.RepairHint,
		Target:       payload.Target,
		Warnings:     payload.Warnings,
		Diagnostics:  payload.Diagnostics,
		LLMConfig:    llmConfig,
	})
	if err != nil {
		log.Printf("[repair_job/statemachine] algo error: %v", err)
		restoreCallFailure(err)
		return asyncjob.Result{ErrorCode: generateErrAlgoFailed}, fmt.Errorf("repair statemachine: %w", err)
	}
	log.Printf("[repair_job/statemachine] algo returned state_yaml_len=%d workflow_yaml_updated=%v remaining_warnings=%v",
		len(resp.StateYAML), resp.WorkflowYAML != "", resp.RemainingWarnings)

	newWarning := strings.Join(resp.RemainingWarnings, "; ")
	finalWorkflowYAML := draft.WorkflowYAMLContent
	if resp.WorkflowYAML != "" {
		finalWorkflowYAML = resp.WorkflowYAML
	}
	finalStateYAML := draft.StateYAMLContent
	if strings.TrimSpace(resp.StateYAML) != "" {
		finalStateYAML = resp.StateYAML
	}
	profile := graphengine.ProfileEditor
	if payload.Target == "statemachine" || payload.Target == "full" {
		profile = graphengine.ProfilePublish
	}
	afterDiagnostics := diagnoseWorkflowWithProfile(finalWorkflowYAML, finalStateYAML, draft.ScenarioContent, draft.ScriptsContent, profile)
	if payload.RepairRunID != "" {
		_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Update("diagnostics_after_json", diagnosticsJSON(afterDiagnostics)).Error
	}
	if hasDiagnosticErrorsForTarget(afterDiagnostics, payload.Target) {
		restoreStatus("repair validation failed")
		return asyncjob.Result{ErrorCode: "repair_validation_failed"}, fmt.Errorf("repair validation failed")
	}
	updates := map[string]any{
		"state_yaml_content": finalStateYAML,
		"generate_warning":   newWarning,
		"generate_status":    payload.PrevStatus,
		"version":            draft.Version + 1,
		"updated_at":         time.Now().UTC(),
	}
	if resp.WorkflowYAML != "" {
		setWorkflowYAMLUpdate(updates, resp.WorkflowYAML)
	}
	result := db.Model(&orm.WorkflowDraft{}).Where("id = ? AND version = ? AND deleted_at IS NULL", draft.ID, payload.DraftVersion).Updates(updates)
	if result.Error != nil || result.RowsAffected != 1 {
		if payload.RepairRunID != "" {
			_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "stale", "updated_at": time.Now().UTC()}).Error
		}
		log.Printf("[repair_job/statemachine] DB save failed: %v", err)
		return asyncjob.Result{ErrorCode: "repair_stale_draft"}, fmt.Errorf("save repair: stale draft")
	}
	if payload.RepairRunID != "" {
		files := `["scenario/state.yml"]`
		if resp.WorkflowYAML != "" {
			files = `["workflow.yaml","scenario/state.yml"]`
		}
		_ = db.Model(&orm.WorkflowRepairRun{}).Where("id=? AND status IN ?", payload.RepairRunID, []string{"queued", "repairing"}).Updates(map[string]any{"status": "succeeded", "changes_json": `{"files":` + files + `}`, "updated_at": time.Now().UTC()}).Error
	}
	log.Printf("[repair_job/statemachine] SUCCESS draft_id=%s new_version=%d status=%q warning=%q",
		payload.DraftID, draft.Version+1, payload.PrevStatus, newWarning)
	return asyncjob.Result{}, nil
}
