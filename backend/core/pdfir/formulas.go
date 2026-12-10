package pdfir

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
)

type FormulaStudy struct {
	Latex        string    `json:"latex,omitempty"`
	BBox         []float64 `json:"bbox,omitempty"`
	CombinedInto string    `json:"combined_into,omitempty"`
	Incomplete   bool      `json:"incomplete,omitempty"`
}

func (b Block) EffectiveFormula() Block {
	if b.FormulaStudy != nil && b.FormulaStudy.Latex != "" {
		b.Latex, b.Text = b.FormulaStudy.Latex, b.FormulaStudy.Latex
		if len(b.FormulaStudy.BBox) == 4 {
			b.BBox = b.FormulaStudy.BBox
		}
	}
	return b
}

var (
	formulaTag          = regexp.MustCompile(`\\tag\*?\s*\{`)
	numberedFormulaNote = regexp.MustCompile(`^\\text\s*\{([^{}\\]+)\}\s*[A-Za-z0-9 ]{0,12}\\tag\*?\s*\{\s*\d+(?:\.\d+)*[a-z]?\s*\}$`)
	formulaEnvironment  = regexp.MustCompile(`\\(begin|end)\s*\{(alignedat|aligned|array|align\*?|gathered|split|cases|multline\*?|matrix|[bBpPvV]matrix)\}`)
)

func incompleteFormula(latex string) bool {
	var stack []string
	for _, m := range formulaEnvironment.FindAllStringSubmatch(latex, -1) {
		if m[1] == "begin" {
			stack = append(stack, m[2])
		} else if len(stack) == 0 || stack[len(stack)-1] != m[2] {
			return true
		} else {
			stack = stack[:len(stack)-1]
		}
	}
	return len(stack) > 0
}

func sameFormulaRow(a, b Block) bool {
	if a.Type != "formula" || b.Type != "formula" || a.Page != b.Page || len(a.BBox) != 4 || len(b.BBox) != 4 {
		return false
	}
	overlap := min(a.BBox[3], b.BBox[3]) - max(a.BBox[1], b.BBox[1])
	return overlap >= .8*max(a.BBox[3]-a.BBox[1], b.BBox[3]-b.BBox[1])
}

func projectFormulas(d *Document, rawLayout []byte) {
	incomplete := false
	for i := range d.Blocks {
		b := &d.Blocks[i]
		if b.Type == "formula" && incompleteFormula(b.Latex) {
			b.FormulaStudy = &FormulaStudy{Incomplete: true}
			incomplete = true
		}
	}
	if incomplete {
		restoreRetainedFormulas(d, rawLayout)
	}
	for i := 1; i < len(d.Blocks); i++ {
		body, note := &d.Blocks[i-1], &d.Blocks[i]
		if body.FormulaStudy != nil || note.FormulaStudy != nil || !sameFormulaRow(*body, *note) {
			continue
		}
		gap := note.BBox[0] - body.BBox[2]
		prose := numberedFormulaNote.FindStringSubmatch(note.Latex)
		if gap <= 0 || gap > .30 || prose == nil || len(strings.Fields(prose[1])) < 3 ||
			!strings.Contains(body.Latex, "=") || formulaTag.MatchString(body.Latex) {
			continue
		}
		// A competing formula on either side leaves the original regions intact.
		if i > 1 && sameFormulaRow(d.Blocks[i-2], *note) || i+1 < len(d.Blocks) && sameFormulaRow(*body, d.Blocks[i+1]) {
			continue
		}
		body.FormulaStudy = &FormulaStudy{
			Latex: body.Latex + ` \qquad ` + note.Latex,
			BBox:  []float64{body.BBox[0], min(body.BBox[1], note.BBox[1]), note.BBox[2], max(body.BBox[3], note.BBox[3])},
		}
		note.FormulaStudy = &FormulaStudy{CombinedInto: body.ID}
	}
}

// Use a complete multiline extraction only when its region and first line
// corroborate the truncated content list. Never synthesize missing math.
func restoreRetainedFormulas(d *Document, raw []byte) {
	var layout struct {
		Pages []precisionPage `json:"pdf_info"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &layout) != nil {
		return
	}
	pages := make(map[int]precisionPage)
	for _, page := range layout.Pages {
		if page.Index != nil {
			pages[*page.Index] = page
		}
	}
	for i := range d.Blocks {
		b := &d.Blocks[i]
		if b.FormulaStudy == nil || !b.FormulaStudy.Incomplete || len(b.BBox) != 4 {
			continue
		}
		first, _, _ := strings.Cut(b.Latex, `\\`)
		prefix := strings.Join(strings.Fields(first), "")
		page := pages[b.Page]
		var matches []string
		for _, source := range page.Paras {
			if source.Type != "interline_equation" || source.Angle != 0 || len(source.Lines) != 1 || len(source.Lines[0].Spans) != 1 {
				continue
			}
			span := source.Lines[0].Spans[0]
			value := strings.TrimSpace(span.Content)
			box, err := precisionBox(source.BBox, page.Size)
			line, _, multiline := strings.Cut(value, `\\`)
			if err == nil && slices.EqualFunc(box, b.BBox, func(a, b float64) bool { return math.Abs(a-b) <= .002 }) &&
				span.Type == "interline_equation" && multiline && strings.Join(strings.Fields(line), "") == prefix &&
				formulaEnvironment.MatchString(value) && !incompleteFormula(value) {
				matches = append(matches, value)
			}
		}
		if len(matches) == 1 {
			b.FormulaStudy = &FormulaStudy{Latex: matches[0]}
		}
	}
}
