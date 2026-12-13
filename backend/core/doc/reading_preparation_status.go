package doc

import (
	"context"
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
	"lazymind/core/readingpolicy"
)

type readingStudyResult struct {
	BlockID     string `json:"block_id"`
	Summary     string `json:"summary"`
	Explanation any    `json:"explanation,omitempty"`
}

type readingCapabilityStatus struct {
	Results      []readingStudyResult `json:"results,omitempty"`
	ID           string               `json:"id"`
	Status       string               `json:"status"`
	Completed    int                  `json:"completed"`
	Total        int                  `json:"total"`
	Running      int                  `json:"running,omitempty"`
	Failed       int                  `json:"failed,omitempty"`
	ErrorMessage string               `json:"error_message,omitempty"`
	unavailable  int
}

// Keys are the same source-, document-, user- and language-scoped paths as the
// saved artifacts. In-flight work is process-local; durable batch jobs are read
// separately. Failed standalone attempts expire instead of growing without bound.
type readingWorkState struct {
	running int
	failed  bool
	updated time.Time
}

var readingWork = struct {
	sync.Mutex
	items map[string]readingWorkState
}{items: map[string]readingWorkState{}}

func startReadingWork(path string) func(error) {
	readingWork.Lock()
	for key, state := range readingWork.items {
		if state.running == 0 && time.Since(state.updated) > 10*time.Minute {
			delete(readingWork.items, key)
		}
	}
	state := readingWork.items[path]
	state.running++
	state.failed = false
	state.updated = time.Now()
	readingWork.items[path] = state
	readingWork.Unlock()
	return func(err error) {
		readingWork.Lock()
		defer readingWork.Unlock()
		state := readingWork.items[path]
		state.running--
		state.failed = err != nil
		state.updated = time.Now()
		if state.running == 0 && !state.failed {
			delete(readingWork.items, path)
		} else {
			readingWork.items[path] = state
		}
	}
}
func readingWorkFor(path string) readingWorkState {
	readingWork.Lock()
	defer readingWork.Unlock()
	state := readingWork.items[path]
	if state.running == 0 && time.Since(state.updated) > 10*time.Minute {
		delete(readingWork.items, path)
		return readingWorkState{}
	}
	return state
}
func paperVisualCacheKey(d pdfir.Document, block pdfir.Block, language string, evidence []formulaEvidence) string {
	// Later projection upgrades keep visual cache keys for unchanged evidence.
	input := []any{paperReadingPromptVersion, "visual", block.ID, d.SourceSHA256, d.Parser, pdfir.Revision, min(d.ProjectionVersion, 3), "", language, evidence, []pdfir.Block(nil)}
	if block.Table != nil && len(block.Table.HeaderReview) > 0 {
		input = append(input, block.Table.HeaderReview)
	}
	keyData, _ := json.Marshal(input)
	return pdfir.Digest(string(keyData))
}
func readingArtifactDir(source, dataset, document, user, kind string) string {
	return filepath.Join(filepath.Dir(source), ".lazymind-artifacts", kind, pdfIRResource(dataset, document), pdfir.Digest(user))
}
func readReadingArtifact(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	return string(raw), err
}
func readReadingCapabilities(state pdfIRResponse, source, dataset, document, user string, jobs []orm.AsyncJob, detailBlock ...string) ([]readingCapabilityStatus, error) {
	caps := []readingCapabilityStatus{{ID: "formula"}, {ID: "figure"}, {ID: "table"}}
	ready := state.Document != nil && state.Document.Version == 1 && state.Document.CoordinateSpace == "normalized_top_left"
	if ready {
		failedBlocks := map[string]string{}
		for _, job := range jobs {
			for id, scope := range preparationOutcome(job.ResultJSON).FailedBlocks {
				failedBlocks[id] = scope
			}
		}
		d := *state.Document
		for _, block := range d.Blocks {
			index := -1
			kind := "paper-reading"
			switch studyBlockScope(block) {
			case readingpolicy.Formula:
				index = 0
				kind = "formula-explanations"
			case readingpolicy.Figure:
				index = 1
			case readingpolicy.Table:
				index = 2
			}
			if index < 0 {
				continue
			}
			c := &caps[index]
			c.Total++
			if chartEvidenceError(block) != nil {
				c.unavailable++
				c.Failed++
				c.ErrorMessage = "部分图表缺少可核对的原文依据，请查看 PDF 原页。"
				continue
			}
			var evidence []formulaEvidence
			var err error
			if index == 0 {
				block, evidence, err = formulaExplanationContext(d, block.ID)
				if block.FormulaStudy != nil && block.FormulaStudy.Incomplete {
					c.ErrorMessage = "部分公式的结构化提取可能不完整，请核对 PDF 原页。"
				}
			} else {
				_, evidence, err = paperVisualContext(d, block.ID)
			}
			if err != nil {
				continue
			}
			completed, running, failed := false, false, failedBlocks[block.ID] == c.ID
			for _, language := range []string{"zh", "en"} {
				key := paperVisualCacheKey(d, block, language, evidence)
				if index == 0 {
					key = formulaExplanationCacheKey(d, block.ID, block.Latex, "saved-explanation:"+language, evidence)
				}
				path := filepath.Join(readingArtifactDir(source, dataset, document, user, kind), key+".json")
				max := int64(paperReadingMaxBytes)
				if index == 0 {
					max = int64(formulaExplanationMaxBytes)
				}
				raw, err := readReadingArtifact(path, max)
				if err != nil {
					return nil, err
				}
				if raw != "" && !completed {
					var summary string
					var explanation any
					if index == 0 {
						var value formulaExplanation
						value, err = validateCachedFormulaExplanation(raw, evidence)
						applyFormulaSourceWarnings(&value, block, language)
						summary, explanation = value.Summary, value
					} else {
						var value paperVisualExplanation
						value, err = validatePaperVisual(raw, evidence, language)
						summary, explanation = value.Summary, value
					}
					if err == nil {
						completed = true
						item := readingStudyResult{BlockID: block.ID, Summary: summary}
						if len(detailBlock) > 0 && detailBlock[0] == block.ID {
							item.Explanation = explanation
						}
						c.Results = append(c.Results, item)
					}
				}
				work := readingWorkFor(path)
				running = running || work.running > 0
				failed = failed || work.failed
			}
			if completed {
				c.Completed++
			}
			if running {
				c.Running++
			}
			if failed && !completed {
				c.Failed++
			}
		}
	}
	for i := range caps {
		finalizeReadingCapability(&caps[i], ready, jobs)
		if !ready && caps[i].Status == "not_requested" && (state.Status == "failed" || state.Status == "unavailable" || state.Status == "ready") {
			caps[i].Status = "unavailable"
			caps[i].ErrorMessage = state.ErrorMessage
		}
	}
	return caps, nil
}

// Jobs are newest first. A recent completed batch must not hide another active
// batch, and successful bounded batches must not imply all blocks are cached.
func finalizeReadingCapability(c *readingCapabilityStatus, ready bool, jobs []orm.AsyncJob) {
	c.Status = "not_requested"
	var latest *orm.AsyncJob
	active := ""
	for i := range jobs {
		var p readingPreparationPayload
		if json.Unmarshal(jobs[i].PayloadJSON, &p) != nil {
			continue
		}
		// Older batches record just the scope where execution stopped. New
		// batches may also contain isolated failures from several scopes.
		if jobs[i].Status == "failed" {
			outcome := preparationOutcome(jobs[i].ResultJSON)
			if outcome.FailedScope != "" || len(outcome.FailedBlocks) > 0 {
				affected := outcome.FailedScope == c.ID
				for _, scope := range outcome.FailedBlocks {
					affected = affected || scope == c.ID
				}
				if !affected {
					continue
				}
			}
		}
		for _, scope := range p.Scopes {
			if scope != c.ID {
				continue
			}
			if latest == nil {
				latest = &jobs[i]
			}
			switch jobs[i].Status {
			case "running":
				active = "running"
			case "pending", "retry_wait":
				if active == "" {
					active = "pending"
				}
			}
			break
		}
	}
	switch {
	case c.Running > 0:
		c.Status = "running"
	case ready && c.Total == 0:
		c.Status = "empty"
	case ready && c.Completed == c.Total:
		c.Status = "succeeded"
	case active != "":
		c.Status = active
	case c.Completed > 0:
		c.Status = "partial"
	case c.Failed > 0:
		c.Status = "failed"
		if c.ErrorMessage == "" {
			c.ErrorMessage = "研读生成失败，请重试"
		}
	case latest != nil && (latest.Status == "failed" || latest.Status == "canceled"):
		c.Status = "failed"
	case latest != nil && latest.Status == "succeeded":
		c.Status = "partial"
	}
	if c.Failed > 0 && c.ErrorMessage == "" && c.Status == "partial" {
		c.ErrorMessage = "部分研读生成失败，请重试"
	}
	if latest != nil && latest.ErrorCode == readingpolicy.QuotaErrorCode && c.Status == "pending" {
		c.ErrorMessage = latest.ErrorMessage
	}
	if latest != nil && latest.Status == "failed" && latest.ErrorMessage != "" && c.Status != "succeeded" && c.Status != "empty" && active == "" && (c.unavailable == 0 || c.unavailable < c.Failed) {
		c.ErrorMessage = latest.ErrorMessage
	}
}

// Retain the latest batch for backwards-compatible fields and the latest batch
// per capability, plus every active batch. Historical retries are not all loaded.
func loadReadingPreparationJobs(ctx context.Context, db *gorm.DB, row orm.Document, user, hash string) ([]orm.AsyncJob, error) {
	base := db.WithContext(ctx).Where("job_type=? AND create_user_id=?", ReadingPreparationJob, user).
		Where("payload_json ->> 'dataset_id' = ? AND payload_json ->> 'document_id' = ? AND payload_json ->> 'source_sha256' = ?", row.DatasetID, row.ID, hash)
	var ids []string
	for _, scope := range []string{"", "formula", "figure", "table"} {
		q := base.Session(&gorm.Session{})
		if scope != "" {
			if db.Dialector.Name() == "sqlite" {
				q = q.Where("EXISTS (SELECT 1 FROM json_each(payload_json, '$.scopes') WHERE value = ?)", scope)
			} else {
				q = q.Where("(payload_json -> 'scopes')::jsonb @> ?::jsonb", string(mustJSON([]string{scope})))
			}
		}
		var recent []orm.AsyncJob
		if err := q.Select("id").Order("created_at DESC, id DESC").Limit(1).Find(&recent).Error; err != nil {
			return nil, err
		}
		if len(recent) > 0 {
			ids = append(ids, recent[0].ID)
		}
	}
	var jobs []orm.AsyncJob
	err := base.Session(&gorm.Session{}).Where("status IN ? OR id IN ?", []string{"pending", "running", "retry_wait"}, ids).Order("created_at DESC, id DESC").Find(&jobs).Error
	return jobs, err
}
