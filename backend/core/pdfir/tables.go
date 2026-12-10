package pdfir

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

const ProjectionVersion = 4
const maxTableHTML = 2 << 20

type TableCell struct {
	Text    string `json:"text"`
	RowSpan int    `json:"row_span"`
	ColSpan int    `json:"col_span"`
	Header  bool   `json:"header,omitempty"`
}
type TableRow struct {
	Cells []TableCell `json:"cells"`
}
type TableRelation struct {
	BlockID  string `json:"block_id"`
	Relation string `json:"relation"`
}
type Table struct {
	HeaderReview  []int           `json:"header_review,omitempty"`
	Rows          []TableRow      `json:"rows"`
	Captions      []string        `json:"captions"`
	Footnotes     []string        `json:"footnotes"`
	Number        string          `json:"number,omitempty"`
	RelatedBlocks []TableRelation `json:"related_blocks"`
	Warnings      []string        `json:"warnings,omitempty"`
}
type contentItem struct {
	ChartCaptions  []string  `json:"chart_caption"`
	ChartFootnotes []string  `json:"chart_footnote"`
	ImageCaptions  []string  `json:"image_caption"`
	ImageFootnotes []string  `json:"image_footnote"`
	Type           string    `json:"type"`
	Page           *int      `json:"page_idx"`
	BBox           []float64 `json:"bbox"`
	Text           string    `json:"text"`
	Latex          string    `json:"latex"`
	Body           string    `json:"table_body"`
	Captions       []string  `json:"table_caption"`
	Footnotes      []string  `json:"table_footnote"`
}

func tableWarning(t *Table, s string) {
	for _, w := range t.Warnings {
		if w == s {
			return
		}
	}
	t.Warnings = append(t.Warnings, s)
}
func nodeText(n *html.Node, depth int) string {
	if depth > 128 {
		return ""
	}
	if n.Type == html.ElementNode {
		switch n.Data {
		case "script", "style", "iframe", "object", "svg", "template":
			return ""
		case "br":
			return " "
		}
	}
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(nodeText(c, depth+1))
	}
	return b.String()
}
func plainTableText(s string) string {
	if len(s) > maxTableHTML {
		s = s[:maxTableHTML]
	}
	n, e := html.Parse(strings.NewReader(s))
	if e != nil {
		return ""
	}
	return strings.Join(strings.Fields(nodeText(n, 0)), " ")
}
func parseTable(body string) *Table {
	t := &Table{Rows: []TableRow{}, Captions: []string{}, Footnotes: []string{}, RelatedBlocks: []TableRelation{}}
	if len(body) > maxTableHTML {
		tableWarning(t, "Table exceeds structured projection limit")
		return t
	}
	root, e := html.Parse(strings.NewReader(body))
	if e != nil {
		tableWarning(t, "Table HTML could not be parsed")
		return t
	}
	var table *html.Node
	var find func(*html.Node, int)
	find = func(n *html.Node, depth int) {
		if depth > 128 || table != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "table" {
			table = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c, depth+1)
		}
	}
	find(root, 0)
	if table == nil {
		tableWarning(t, "Table has no structured rows")
		return t
	}
	total := 0
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > 128 {
			return
		}
		if n != table && n.Type == html.ElementNode && n.Data == "table" {
			tableWarning(t, "Nested table omitted")
			return
		}
		if n.Type == html.ElementNode && n.Data == "tr" {
			if len(t.Rows) >= 1000 {
				tableWarning(t, "Table exceeds structured projection limit")
				return
			}
			row := TableRow{Cells: []TableCell{}}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type != html.ElementNode || (c.Data != "td" && c.Data != "th") {
					continue
				}
				if len(row.Cells) >= 100 || total >= 200000 {
					tableWarning(t, "Table exceeds structured projection limit")
					break
				}
				text := strings.Join(strings.Fields(nodeText(c, 0)), " ")
				if len(text) > 200000-total {
					text = string([]rune(text)[:min(len([]rune(text)), (200000-total)/4)])
					tableWarning(t, "Table exceeds structured projection limit")
				}
				total += len(text)
				cell := TableCell{Text: text, RowSpan: 1, ColSpan: 1, Header: c.Data == "th"}
				for _, a := range c.Attr {
					if a.Key != "rowspan" && a.Key != "colspan" {
						continue
					}
					v, err := strconv.Atoi(a.Val)
					if err != nil || v < 1 || v > 100 {
						tableWarning(t, "Invalid or oversized table span bounded")
						v = max(1, min(v, 100))
					}
					if a.Key == "rowspan" {
						cell.RowSpan = v
					} else {
						cell.ColSpan = v
					}
				}
				row.Cells = append(row.Cells, cell)
			}
			t.Rows = append(t.Rows, row)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, depth+1)
		}
	}
	walk(table, 0)
	// Bound the effective grid, not just each individual span, so adversarial
	// spans cannot expand a small HTML input into an enormous browser table.
	occupied := [100]int{}
	for i := range t.Rows {
		cells := make([]TableCell, 0, len(t.Rows[i].Cells))
		col := 0
		for _, c := range t.Rows[i].Cells {
			for col < len(occupied) && occupied[col] > 0 {
				col++
			}
			if col == len(occupied) {
				tableWarning(t, "Table exceeds structured projection limit")
				break
			}
			if c.RowSpan > len(t.Rows)-i {
				c.RowSpan = len(t.Rows) - i
				tableWarning(t, "Invalid or oversized table span bounded")
			}
			available := 0
			for col+available < len(occupied) && occupied[col+available] == 0 {
				available++
			}
			if c.ColSpan > available {
				c.ColSpan = available
				tableWarning(t, "Invalid or oversized table span bounded")
			}
			for k := col; k < col+c.ColSpan; k++ {
				occupied[k] = c.RowSpan
			}
			col += c.ColSpan
			cells = append(cells, c)
		}
		t.Rows[i].Cells = cells
		for k := range occupied {
			if occupied[k] > 0 {
				occupied[k]--
			}
		}
	}

	return t
}

var tableLabel = regexp.MustCompile(`(?i)(?:\btable\s+|\btab\.\s*|表\s*)([A-Z]?\d+(?:\.\d+)*[a-z]?|[IVXLCDM]+)\b`)
var romanTableLabel = regexp.MustCompile(`^M{0,4}(CM|CD|D?C{0,3})(XC|XL|L?X{0,3})(IX|IV|V?I{0,3})$`)

func captionNumber(s string) string {
	loc := tableLabel.FindStringSubmatchIndex(s)
	if loc == nil || strings.TrimSpace(s[:loc[0]]) != "" {
		return ""
	}
	number := strings.ToUpper(s[loc[2]:loc[3]])
	if !strings.ContainsAny(number, "0123456789") && !romanTableLabel.MatchString(number) {
		return ""
	}
	return number
}

type layoutBlock struct {
	Type   string        `json:"type"`
	BBox   []float64     `json:"bbox"`
	Blocks []layoutBlock `json:"blocks"`
	Lines  []struct {
		Spans []struct {
			Content string `json:"content"`
		} `json:"spans"`
	} `json:"lines"`
}
type tableCaption struct {
	page  int
	box   []float64
	text  string
	owner []float64
}

type layoutCaptionGroups struct {
	tables []tableCaption
	images []tableCaption
}

func layoutCaptions(raw []byte) layoutCaptionGroups {
	var layout struct {
		Pages []struct {
			Index  *int          `json:"page_idx"`
			Size   []float64     `json:"page_size"`
			Blocks []layoutBlock `json:"para_blocks"`
		} `json:"pdf_info"`
	}
	var out layoutCaptionGroups
	if len(raw) == 0 || json.Unmarshal(raw, &layout) != nil {
		return out
	}
	for _, p := range layout.Pages {
		if p.Index == nil || *p.Index < 0 || *p.Index > 100000 || len(p.Size) != 2 || p.Size[0] <= 0 || p.Size[1] <= 0 {
			continue
		}
		var walk func(layoutBlock, []float64, int)
		walk = func(b layoutBlock, owner []float64, depth int) {
			if depth > 32 {
				return
			}
			var group *[]tableCaption
			switch b.Type {
			case "table":
				owner, _ = precisionBox(b.BBox, p.Size)
			case "table_caption":
				group = &out.tables
			case "image_caption":
				group = &out.images
			}
			if group != nil && len(*group) <= 10000 && len(b.BBox) == 4 {
				box := make([]float64, 4)
				valid := true
				for i, v := range b.BBox {
					box[i] = v / p.Size[i%2]
					valid = valid && !math.IsNaN(box[i]) && !math.IsInf(box[i], 0) && box[i] >= 0 && box[i] <= 1
				}
				if valid && box[0] < box[2] && box[1] < box[3] {
					var lines []string
					for _, l := range b.Lines {
						var spans []string
						for _, s := range l.Spans {
							spans = append(spans, s.Content)
						}
						lines = append(lines, strings.Join(spans, " "))
					}
					text := plainTableText(strings.Join(lines, " "))
					if text != "" {
						*group = append(*group, tableCaption{page: *p.Index, box: box, text: text, owner: owner})
					}
				}
			}
			for _, c := range b.Blocks {
				walk(c, owner, depth+1)
			}
		}
		for _, b := range p.Blocks {
			walk(b, nil, 0)
		}
	}
	return out
}

// Candidate captions must share most of their horizontal extent with a nearby
// table body. Direction is learned only from unambiguous geometric anchors.
func captionCandidates(d *Document, c tableCaption, side int) []int {
	return captionCandidatesOfType(d, c, side, "table")
}
func captionCandidatesOfType(d *Document, c tableCaption, side int, kind string) []int {
	var out []int
	for i, b := range d.Blocks {
		if b.Type != kind || b.Page != c.page || len(b.BBox) != 4 {
			continue
		}
		box := b.BBox
		overlap := math.Min(box[2], c.box[2]) - math.Max(box[0], c.box[0])
		if overlap < .7*math.Max(box[2]-box[0], c.box[2]-c.box[0]) {
			continue
		}
		gap := c.box[1] - box[3]
		if side < 0 {
			gap = box[1] - c.box[3]
		}
		if gap >= 0 && gap <= .04 {
			out = append(out, i)
		}
	}
	return out
}

// Repeated subheaders below a wide, single-row label can indicate that the
// extractor joined independent headings. Keep the original grid until PDF
// text positions corroborate a split.
func tableHeadersToReview(rows []TableRow) []int {
	if len(rows) < 2 {
		return nil
	}
	occupied := make(map[int]bool)
	for col, cell := 0, 0; cell < len(rows[0].Cells); cell++ {
		h := rows[0].Cells[cell]
		if h.RowSpan > 1 {
			for j := range h.ColSpan {
				occupied[col+j] = true
			}
		}
		col += h.ColSpan
	}
	subheads := make(map[int]string)
	col := 0
	for _, cell := range rows[1].Cells {
		for occupied[col] {
			col++
		}
		if cell.ColSpan == 1 {
			subheads[col] = strings.TrimSpace(cell.Text)
		}
		col += cell.ColSpan
	}
	var review []int
	col = 0
	for i, cell := range rows[0].Cells {
		label := subheads[col]
		if cell.RowSpan == 1 && cell.ColSpan >= 2 && len(strings.Fields(cell.Text)) >= cell.ColSpan && label != "" {
			repeated := true
			for j := 1; j < cell.ColSpan; j++ {
				repeated = repeated && subheads[col+j] == label
			}
			if repeated {
				review = append(review, i)
			}
		}
		col += cell.ColSpan
	}
	return review
}

// Match the retained layout's table owner and the table content item's own
// caption before accepting a caption wider than the geometric heuristic.
func ownedTableCaption(d *Document, block Block, item contentItem, captions []tableCaption) []tableCaption {
	if len(item.Captions) != 1 || len(block.BBox) != 4 {
		return nil
	}
	text := plainTableText(item.Captions[0])
	if captionNumber(text) == "" {
		return nil
	}
	sameBox := func(a, b float64) bool { return math.Abs(a-b) <= .002 }
	var matches []tableCaption
	for _, c := range captions {
		if c.page != block.Page || c.text != text || !slices.EqualFunc(c.owner, block.BBox, sameBox) {
			continue
		}
		gap := max(block.BBox[1]-c.box[3], c.box[1]-block.BBox[3])
		overlap := min(block.BBox[2], c.box[2]) - max(block.BBox[0], c.box[0])
		if gap < -.002 || gap > .04 || overlap < .7*min(block.BBox[2]-block.BBox[0], c.box[2]-c.box[0]) {
			continue
		}
		matches = append(matches, c)
	}
	if len(matches) != 1 {
		return nil
	}
	for _, other := range d.Blocks {
		if other.ID != block.ID && other.Type == "table" && other.Page == block.Page &&
			slices.EqualFunc(other.BBox, block.BBox, sameBox) {
			return nil
		}
	}
	return matches
}

func projectedCaptionID(hash, kind string, page int, box []float64, text string) string {
	return Digest(fmt.Sprintf("%s:%s:%s-caption:%d:%v:%s", hash, Revision, kind, page, box, text))[:24]
}

func IsProjectedCaption(hash string, b Block) bool {
	return (b.Type == "image_caption" || b.Type == "table_caption") &&
		b.ID == projectedCaptionID(hash, strings.TrimSuffix(b.Type, "_caption"), b.Page, b.BBox, b.Text)
}

func projectTables(d *Document, items []contentItem, captions []tableCaption) {
	d.ProjectionVersion = ProjectionVersion
	for i, v := range items {
		if v.Type != "table" {
			continue
		}
		t := parseTable(v.Body)
		t.HeaderReview = tableHeadersToReview(t.Rows)
		d.Blocks[i].Table = t
		for _, s := range v.Footnotes {
			t.Footnotes = append(t.Footnotes, plainTableText(s))
		}
	}
	captionID := func(c tableCaption) string {
		return projectedCaptionID(d.SourceSHA256, "table", c.page, c.box, c.text)
	}
	assignments := map[int][]tableCaption{}
	claims := map[string]int{}
	for i, b := range d.Blocks {
		if b.Table == nil {
			continue
		}
		owned := ownedTableCaption(d, b, items[i], captions)
		if len(owned) == 0 {
			continue
		}
		id := captionID(owned[0])
		if other, claimed := claims[id]; claimed {
			delete(assignments, other)
			claims[id] = -1
			continue
		}
		claims[id] = i
		assignments[i] = owned
	}

	direction := 0
	conflict := false
	for _, c := range captions {
		if _, claimed := claims[captionID(c)]; claimed {
			continue
		}
		below, above := captionCandidates(d, c, 1), captionCandidates(d, c, -1)
		side := 0
		if len(below) == 1 && len(above) == 0 {
			side = 1
		}
		if len(above) == 1 && len(below) == 0 {
			side = -1
		}
		if side != 0 {
			if direction != 0 && direction != side {
				conflict = true
			}
			direction = side
		}
	}
	if !conflict && direction != 0 {
		geometry := map[int][]tableCaption{}
		for _, c := range captions {
			if _, claimed := claims[captionID(c)]; claimed {
				continue
			}
			matches := captionCandidates(d, c, direction)
			if len(matches) == 1 && len(assignments[matches[0]]) == 0 {
				geometry[matches[0]] = append(geometry[matches[0]], c)
			}
		}
		for i, candidates := range geometry {
			assignments[i] = candidates
		}
	}
	tablesPerPage := map[int]int{}
	for _, b := range d.Blocks {
		if b.Table != nil {
			tablesPerPage[b.Page]++
		}
	}
	originalCount := len(d.Blocks)
	for i := 0; i < originalCount; i++ {
		b := &d.Blocks[i]
		if b.Table == nil {
			continue
		}
		t := b.Table
		cs := assignments[i]
		if len(cs) == 1 && captionNumber(cs[0].text) != "" {
			c := cs[0]
			t.Captions = []string{c.text}
			t.Number = captionNumber(c.text)
			id := captionID(c)
			t.RelatedBlocks = append(t.RelatedBlocks, TableRelation{id, "caption"})
			d.Blocks = append(d.Blocks, Block{ID: id, Type: "table_caption", Page: c.page, BBox: c.box, Text: c.text})
		} else if len(captions) == 0 && tablesPerPage[b.Page] == 1 && len(items[i].Captions) == 1 {
			t.Captions = []string{plainTableText(items[i].Captions[0])}
			t.Number = captionNumber(t.Captions[0])
		} else {
			tableWarning(t, "Caption association is ambiguous or unavailable")
		}
	}
	numbers := map[string]int{}
	for _, b := range d.Blocks {
		if b.Table != nil && b.Table.Number != "" {
			numbers[b.Table.Number]++
		}
	}
	// Index unique table labels once so resolving mentions scans each paragraph once.
	byNumber := map[string]*Table{}
	byCaption := map[string]*Table{}
	for _, b := range d.Blocks[:originalCount] {
		t := b.Table
		if t == nil || t.Number == "" {
			continue
		}
		if numbers[t.Number] != 1 {
			tableWarning(t, "Table number is not unique; paragraph links omitted")
			continue
		}
		byNumber[t.Number] = t
		if len(t.Captions) == 1 {
			byCaption[t.Captions[0]] = t
		}
	}
	if len(byNumber) == 0 {
		return
	}
	for _, b := range d.Blocks[:originalCount] {
		if b.Table != nil || b.Type == "formula" || b.Type == "table_caption" {
			continue
		}
		linked := map[*Table]bool{}
		if t := byCaption[plainTableText(b.Text)]; t != nil {
			t.RelatedBlocks = append(t.RelatedBlocks, TableRelation{b.ID, "caption"})
			linked[t] = true
		}
		for _, m := range tableLabel.FindAllStringSubmatch(b.Text, -1) {
			if t := byNumber[strings.ToUpper(m[1])]; t != nil && !linked[t] {
				t.RelatedBlocks = append(t.RelatedBlocks, TableRelation{b.ID, "mention"})
				linked[t] = true
			}
		}
	}
}
