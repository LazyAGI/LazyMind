package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/algo"
	"lazymind/core/pdfir"
	"math"
	"strings"
)

const formulaExplanationPromptVersion = algo.FormulaExplanationTaskVersion
const formulaExplanationMaxBytes = 256 << 10
const formulaExplanationBodyBudget = 5000
const formulaExplanationBlockLimit = 1500

type formulaEvidence struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	Page int       `json:"page"`
	BBox []float64 `json:"bbox,omitempty"`
}
type formulaSymbol struct {
	Symbol      string   `json:"symbol"`
	Meaning     string   `json:"meaning"`
	EvidenceIDs []string `json:"evidence_ids"`
	Inferred    bool     `json:"inferred"`
}
type formulaStep struct {
	Text        string   `json:"text"`
	EvidenceIDs []string `json:"evidence_ids"`
	Inferred    bool     `json:"inferred"`
}
type formulaExplanation struct {
	notSaved     bool
	Summary      string            `json:"summary"`
	Reading      string            `json:"reading,omitempty"`
	DisplayLatex string            `json:"display_latex,omitempty"`
	RepairNote   string            `json:"repair_note,omitempty"`
	Symbols      []formulaSymbol   `json:"symbols"`
	Steps        []formulaStep     `json:"steps"`
	Evidence     []formulaEvidence `json:"evidence"`
	Warnings     []string          `json:"warnings"`
	Model        string            `json:"model,omitempty"`
}

// Context is taken only from this immutable PDF IR: the formula, nearest heading,
// two preceding prose blocks, and three following prose blocks. The latter often
// define symbols in a "where ..." sentence immediately after the equation.
func formulaExplanationContext(d pdfir.Document, id string) (pdfir.Block, []formulaEvidence, error) {
	for _, b := range d.Blocks {
		if b.ID == id && b.FormulaStudy != nil && b.FormulaStudy.CombinedInto != "" {
			id = b.FormulaStudy.CombinedInto
			break
		}
	}
	index := -1
	for i, b := range d.Blocks {
		if b.ID == id && b.Type == "formula" && strings.TrimSpace(b.Latex) != "" {
			index = i
			break
		}
	}
	if index < 0 {
		return pdfir.Block{}, nil, errors.New("formula not found")
	}
	heading := -1
	for i := index - 1; i >= 0; i-- {
		if d.Blocks[i].Type == "heading" || d.Blocks[i].Type == "title" {
			heading = i
			break
		}
	}
	prose := func(b pdfir.Block) bool {
		if b.ID == "" || b.Page < 0 || strings.TrimSpace(b.Text) == "" {
			return false
		}
		switch b.Type {
		case "formula", "image", "chart", "table", "heading", "title", "table_caption", "image_caption":
			// Projected captions are appended outside the source reading order;
			// their explicit visual associations do not make them adjacent prose.
			return false
		}
		return true
	}
	before := []int{}
	for i := index - 1; i >= 0 && len(before) < 2; i-- {
		if d.Blocks[i].Type == "heading" || d.Blocks[i].Type == "title" {
			break
		}
		if prose(d.Blocks[i]) {
			before = append(before, i)
		}
	}
	after := []int{}
	for i := index + 1; i < len(d.Blocks) && len(after) < 3; i++ {
		if d.Blocks[i].Type == "heading" || d.Blocks[i].Type == "title" {
			break
		}
		if prose(d.Blocks[i]) {
			after = append(after, i)
		}
	}
	// Give each selected prose block a fair share before spending any unused
	// budget on the nearest definition-bearing text after the formula.
	body := append(append([]int{}, before...), after...)
	allowance := make(map[int]int, len(body))
	remaining := formulaExplanationBodyBudget
	if len(body) > 0 {
		share := formulaExplanationBodyBudget / len(body)
		for _, i := range body {
			allowance[i] = min(len([]rune(d.Blocks[i].Text)), formulaExplanationBlockLimit, share)
			remaining -= allowance[i]
		}
		priority := []int{}
		for n := 0; n < 3; n++ {
			if n < len(after) {
				priority = append(priority, after[n])
			}
			if n < len(before) {
				priority = append(priority, before[n])
			}
		}
		for _, i := range priority {
			extra := min(remaining, formulaExplanationBlockLimit-allowance[i], len([]rune(d.Blocks[i].Text))-allowance[i])
			allowance[i] += extra
			remaining -= extra
		}
	}
	indices := make([]int, 0, 7)
	if heading >= 0 {
		indices = append(indices, heading)
	}
	for i := len(before) - 1; i >= 0; i-- {
		indices = append(indices, before[i])
	}
	indices = append(indices, index)
	indices = append(indices, after...)
	evidence := make([]formulaEvidence, 0, len(indices))
	seen := map[string]bool{}
	for _, i := range indices {
		b := d.Blocks[i]
		if i == index {
			b = b.EffectiveFormula()
		}
		if seen[b.ID] || b.ID == "" || b.Page < 0 {
			continue
		}
		seen[b.ID] = true
		text := b.Text
		if text == "" {
			text = b.Latex
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		limit := len([]rune(text))
		switch {
		case i == heading:
			limit = min(limit, 500)
		case i == index:
			limit = min(limit, 8000)
		case i != index:
			limit = allowance[i]
		}
		if limit <= 0 {
			continue
		}
		runes := []rune(text)
		if len(runes) > limit {
			text = string(runes[:limit])
		}
		e := formulaEvidence{ID: b.ID, Text: text, Page: b.Page}
		valid := len(b.BBox) == 4
		for _, v := range b.BBox {
			valid = valid && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
		}
		if valid && b.BBox[0] < b.BBox[2] && b.BBox[1] < b.BBox[3] {
			e.BBox = append([]float64(nil), b.BBox...)
		}
		evidence = append(evidence, e)
	}
	return d.Blocks[index].EffectiveFormula(), evidence, nil
}

func formulaExplanationCacheKey(d pdfir.Document, id, latex, model string, evidence []formulaEvidence) string {
	// The model receives only IDs and text. A changed page or bounding box is
	// rebound from the current IR when reading the cache, without another call.
	sourceText := make([]struct{ ID, Text string }, 0, len(evidence))
	for _, item := range evidence {
		sourceText = append(sourceText, struct{ ID, Text string }{item.ID, item.Text})
	}
	b, _ := json.Marshal([]any{formulaExplanationPromptVersion, pdfir.Revision, d.SourceSHA256, d.Parser, id, latex, model, sourceText})
	return pdfir.Digest(string(b))
}

func validateFormulaExplanation(raw string, supplied []formulaEvidence) (formulaExplanation, error) {
	var result formulaExplanation
	if len(raw) > formulaExplanationMaxBytes {
		return result, errors.New("explanation too large")
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```json") {
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "```json"))
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "```"))
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return formulaExplanation{}, fmt.Errorf("invalid explanation schema: %w", err)
	}
	// Some otherwise valid model responses use "explain" for the formula's purpose.
	// Normalize that known alias locally instead of charging for another generation.
	if strings.TrimSpace(result.Summary) == "" {
		var alias struct {
			Explain string `json:"explain"`
		}
		if json.Unmarshal([]byte(raw), &alias) == nil {
			result.Summary = strings.TrimSpace(alias.Explain)
		}
	}
	if strings.TrimSpace(result.Summary) == "" || len(result.Summary) > 12000 || len(result.Symbols) > 64 || len(result.Steps) > 32 {
		return formulaExplanation{}, fmt.Errorf("invalid explanation limits: summary_bytes=%d symbols=%d steps=%d", len(strings.TrimSpace(result.Summary)), len(result.Symbols), len(result.Steps))
	}
	result.Reading = strings.TrimSpace(result.Reading)
	if len(result.Reading) > 8000 {
		return formulaExplanation{}, fmt.Errorf("invalid formula reading length: %d", len(result.Reading))
	}
	// A known model-output variant uses "text" for symbol meanings. Keep the
	// canonical value when present and subject aliases to the same limits below.
	var aliases struct {
		Symbols []struct {
			Text string `json:"text"`
		} `json:"symbols"`
	}
	if json.Unmarshal([]byte(raw), &aliases) == nil && len(aliases.Symbols) == len(result.Symbols) {
		for i := range result.Symbols {
			if strings.TrimSpace(result.Symbols[i].Meaning) == "" {
				result.Symbols[i].Meaning = strings.TrimSpace(aliases.Symbols[i].Text)
			}
		}
	}
	result.DisplayLatex = strings.TrimSpace(result.DisplayLatex)
	if len([]rune(result.DisplayLatex)) > 8000 || strings.ContainsAny(result.DisplayLatex, "\x00\r") || strings.Contains(result.DisplayLatex, `\html`) || strings.Contains(result.DisplayLatex, `\href`) || strings.Contains(result.DisplayLatex, `\includegraphics`) || strings.Contains(result.DisplayLatex, `\url`) {
		result.DisplayLatex = ""
	}
	result.RepairNote = strings.TrimSpace(result.RepairNote)
	if result.DisplayLatex == "" || len([]rune(result.RepairNote)) > 500 {
		result.RepairNote = ""
	}
	byID := map[string]formulaEvidence{}
	for _, e := range supplied {
		byID[e.ID] = e
	}
	clean := func(ids []string, text string, inferred bool) ([]string, bool) {
		out := []string{}
		seen := map[string]bool{}
		literal := false
		for _, id := range ids {
			if e, ok := byID[id]; ok && !seen[id] {
				out = append(out, id)
				seen[id] = true
				literal = literal || strings.Contains(e.Text, strings.TrimSpace(text))
			}
		}
		// A valid block id alone does not prove entailment. Paraphrases/derivations
		// remain explicitly inferred; only exact source quotations can be non-inferred.
		return out, inferred || !literal || len(out) == 0
	}
	for i := range result.Symbols {
		s := &result.Symbols[i]
		if strings.TrimSpace(s.Symbol) == "" || strings.TrimSpace(s.Meaning) == "" || len([]rune(s.Symbol)) > 500 || len(s.Meaning) > 8000 {
			return formulaExplanation{}, errors.New("invalid symbol")
		}
		// A quoted meaning does not prove the model associated it with the right symbol.
		s.EvidenceIDs, s.Inferred = clean(s.EvidenceIDs, s.Meaning, true)
	}
	for i := range result.Steps {
		s := &result.Steps[i]
		if strings.TrimSpace(s.Text) == "" || len(s.Text) > 12000 {
			return formulaExplanation{}, errors.New("invalid step")
		}
		s.EvidenceIDs, s.Inferred = clean(s.EvidenceIDs, s.Text, s.Inferred)
	}
	if result.Symbols == nil {
		result.Symbols = []formulaSymbol{}
	}
	if result.Steps == nil {
		result.Steps = []formulaStep{}
	}
	result.Evidence = supplied // Never accept generated quotes, positions, or block IDs.
	result.Warnings = formulaExplanationWarnings("en")
	result.Model = ""
	return result, nil
}

func applyFormulaSourceWarnings(result *formulaExplanation, formula pdfir.Block, language string) {
	result.Warnings = formulaExplanationWarnings(language)
	if formula.FormulaStudy == nil || !formula.FormulaStudy.Incomplete {
		return
	}
	result.DisplayLatex, result.RepairNote = "", ""
	warning := "The extracted formula may be incomplete. Check all lines in the original PDF."
	if language == "zh" {
		warning = "公式提取可能不完整，请在 PDF 原页核对全部行。"
	}
	result.Warnings = append(result.Warnings, warning)
}

func formulaExplanationWarnings(language string) []string {
	if language == "zh" {
		return []string{"摘要和解释由 AI 生成，可能有误，请结合原文核对。改写和推导均标为推断；引用只表示相关上下文，不代表已验证该结论。", "上下文仅包含公式邻近的 PDF 文本块及可用的章节标题；过长的原文摘录可能被截短。"}
	}
	return []string{"AI-generated summary and explanations may be incorrect. Check the original evidence. Interpretations and derivations are marked inferred; citations identify context, not proof.", "Context is limited to nearby PDF blocks and available section headings; long source excerpts may be shortened."}
}
