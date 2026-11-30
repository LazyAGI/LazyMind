package workflow

import (
	"bytes"
	"errors"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	xhtml "golang.org/x/net/html"
)

type paperImageLocation struct {
	start, end int
	reference  bool
}

// The default CommonMark image node keeps the destination and title but drops
// their offsets. Capture the offsets while delegating link parsing to Goldmark.
type paperImageParser struct {
	parser.InlineParser
	locations map[*ast.Image]paperImageLocation
}

func (p *paperImageParser) Parse(parent ast.Node, reader text.Reader, context parser.Context) ast.Node {
	line, start := reader.Position()
	node := p.InlineParser.Parse(parent, reader, context)
	image, ok := node.(*ast.Image)
	if !ok {
		return node
	}
	endLine, end := reader.Position()
	suffix := start.Start + 1
	if end.Start > suffix && reader.Source()[suffix] == '(' {
		reader.SetPosition(line, start)
		reader.Advance(2)
		reader.SkipSpaces()
		_, position := reader.Position()
		destination := position.Start
		if reader.Peek() == '<' {
			destination++
		}
		reader.SetPosition(endLine, end)
		p.locations[image] = paperImageLocation{start: destination, end: destination + len(image.Destination)}
	} else {
		p.locations[image] = paperImageLocation{start: suffix, end: end.Start, reference: true}
	}
	return node
}

type paperMarkdownEdit struct {
	start, end int
	value      string
	pathStart  int
}

var (
	// Match complete attributes so an alt or title which mentions src= does
	// not become an image destination.
	paperHTMLAttribute = regexp.MustCompile(`[\t\n\f\r ]+([^\t\n\f\r /=>]+)(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"([^"]*)"|'([^']*)'|([^\t\n\f\r >]+)))?`)
	paperReferencesTag = regexp.MustCompile(`^<a[ \t]+id="paper-references-(start|end)"[ \t]*(?:></a>|/>|>)$`)
	paperTitleEscape   = regexp.MustCompile(`\\[[:punct:]]|["\r\n]`)
)

// The standalone bibliography is taken from the packaged manuscript so both
// copies keep the existing citations, order and numbering.
func paperPackageMarkdown(source string, paths map[string]string) (document string, references string, err error) {
	raw := []byte(source)
	images := &paperImageParser{parser.NewLinkParser(), make(map[*ast.Image]paperImageLocation)}
	inline := parser.DefaultInlineParsers()
	for i := range inline {
		if inline[i].Value == images.InlineParser {
			inline[i].Value = images
		}
	}
	root := parser.NewParser(
		parser.WithBlockParsers(parser.DefaultBlockParsers()...),
		parser.WithInlineParsers(inline...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	).Parse(text.NewReader(raw))

	var edits []paperMarkdownEdit
	bibliography := paperBibliography{start: -1, end: len(source)}
	err = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if node.Parent() == root {
			bibliography.observeHeading(node, raw)
		}
		switch image := node.(type) {
		case *ast.Image:
			location, located := images.locations[image]
			if !located || location.start < 0 || location.end < location.start || location.end > len(raw) {
				return ast.WalkStop, errors.New("could not locate the paper image destination")
			}
			path, pathErr := paperFigureURL(paths, markdownImageReference(image, raw).Source)
			if pathErr != nil {
				return ast.WalkStop, pathErr
			}
			edit := paperMarkdownEdit{start: location.start, end: location.end, value: path}
			if location.reference {
				edit.value = paperInlineImageSuffix(path, string(image.Title))
				edit.pathStart = 1
			} else if !bytes.Equal(raw[location.start:location.end], image.Destination) {
				return ast.WalkStop, errors.New("could not locate the paper image destination")
			}
			edits = append(edits, edit)
		case *ast.RawHTML, *ast.HTMLBlock:
			segments := markdownHTMLSegments(node)
			htmlSource := markdownHTMLSource(segments, raw)
			bibliography.observeMarker(raw, segments, htmlSource)
			var htmlErr error
			walkHTMLImageReferences(htmlSource, func(ref imageReference, offset int, tag []byte) {
				if htmlErr != nil {
					return
				}
				var edit paperMarkdownEdit
				edit, htmlErr = paperHTMLImageEdit(raw, segments, offset, tag, ref, paths)
				if htmlErr == nil {
					edits = append(edits, edit)
				}
			})
			if htmlErr != nil {
				return ast.WalkStop, htmlErr
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", "", err
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	document, err = applyPaperMarkdownEdits(source, edits, 0, len(source), "")
	if err != nil {
		return "", "", err
	}
	start, end, err := bibliography.region(source)
	if err != nil || start < 0 {
		return document, "", err
	}
	references, err = applyPaperMarkdownEdits(source, edits, start, end, "../")
	if references = strings.TrimSpace(references); references != "" {
		references += "\n"
	}
	return document, references, err
}

func paperFigureURL(paths map[string]string, source string) (string, error) {
	path := paths[strings.TrimSpace(source)]
	if path == "" {
		return "", errors.New("paper image is missing from the archive")
	}
	return strings.ReplaceAll((&url.URL{Path: path}).EscapedPath(), "&", "%26"), nil
}

func paperInlineImageSuffix(path, title string) string {
	if title == "" {
		return "(" + path + ")"
	}
	title = paperTitleEscape.ReplaceAllStringFunc(title, func(value string) string {
		switch value {
		case "\"":
			return "&quot;"
		case "\r":
			return "&#13;"
		case "\n":
			return "&#10;"
		default:
			return value
		}
	})
	return "(" + path + " \"" + title + "\")"
}

func paperHTMLImageEdit(source []byte, segments []text.Segment, offset int, tag []byte, ref imageReference, paths map[string]string) (paperMarkdownEdit, error) {
	path, err := paperFigureURL(paths, ref.Source)
	if err != nil {
		return paperMarkdownEdit{}, err
	}
	for _, attribute := range paperHTMLAttribute.FindAllSubmatchIndex(tag, -1) {
		if !strings.EqualFold(string(tag[attribute[2]:attribute[3]]), "src") {
			continue
		}
		// Attribute decoding preserves entity-like query keys such as "&copy=".
		tokenizer := xhtml.NewTokenizer(strings.NewReader("<img" + string(tag[attribute[0]:attribute[1]]) + ">"))
		tokenizer.Next()
		_, decoded, _ := tokenizer.TagAttr()
		if strings.TrimSpace(string(decoded)) != strings.TrimSpace(ref.Source) {
			continue
		}
		for i := 4; i < len(attribute); i += 2 {
			start, end := attribute[i], attribute[i+1]
			if start < 0 || end <= start {
				continue
			}
			left := paperHTMLSourceOffset(source, segments, offset+start)
			right := paperHTMLSourceOffset(source, segments, offset+end-1)
			if left >= 0 && right >= left {
				return paperMarkdownEdit{start: left, end: right + 1, value: html.EscapeString(path)}, nil
			}
		}
	}
	return paperMarkdownEdit{}, errors.New("could not locate the paper HTML image destination")
}

func paperHTMLSourceOffset(source []byte, segments []text.Segment, offset int) int {
	for _, segment := range segments {
		length := len(segment.Value(source))
		if offset < length {
			if offset >= segment.Padding && offset < segment.Len() {
				return segment.Start + offset - segment.Padding
			}
			return -1
		}
		offset -= length
	}
	return -1
}

func applyPaperMarkdownEdits(source string, edits []paperMarkdownEdit, start, end int, pathPrefix string) (string, error) {
	var result strings.Builder
	previous := start
	for _, edit := range edits {
		if edit.start < start || edit.end > end {
			continue
		}
		if edit.start < previous || edit.start > edit.end {
			return "", errors.New("overlapping paper image destinations")
		}
		result.WriteString(source[previous:edit.start])
		result.WriteString(edit.value[:edit.pathStart])
		result.WriteString(pathPrefix)
		result.WriteString(edit.value[edit.pathStart:])
		previous = edit.end
	}
	result.WriteString(source[previous:end])
	return result.String(), nil
}

type paperBibliography struct {
	start, end, titleEnd, level int
	markerStart, markerEnd      []int
}

func (r *paperBibliography) observeHeading(node ast.Node, source []byte) {
	var title string
	var level int
	switch heading := node.(type) {
	case *ast.Heading:
		title, level = string(heading.Text(source)), heading.Level
	case *ast.Paragraph:
		if heading.Lines().Len() != 1 {
			return
		}
		line := heading.Lines().At(0)
		literal := strings.TrimSpace(string(line.Value(source)))
		if !strings.HasPrefix(literal, "**") || !strings.HasSuffix(literal, "**") || len(literal) < 4 {
			return
		}
		title, level = literal[2:len(literal)-2], 6
	default:
		return
	}
	if node.Lines().Len() == 0 {
		return
	}
	line := node.Lines().At(0)
	start := bytes.LastIndexByte(source[:line.Start], '\n') + 1
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(title), ":"), "：")) {
	case "references", "bibliography", "参考文献":
		r.start, r.end, r.level = start, len(source), level
		r.titleEnd = paperMarkdownLineEnd(source, line.Start)
		if _, ok := node.(*ast.Heading); ok && len(bytes.TrimSpace(source[start:line.Start])) == 0 {
			// A Setext heading has a second line of dashes or equals signs.
			r.titleEnd = paperMarkdownLineEnd(source, r.titleEnd)
		}
	default:
		if r.start >= 0 && level <= r.level && start < r.end {
			r.end = start
		}
	}
}

func (r *paperBibliography) observeMarker(source []byte, segments []text.Segment, raw []byte) {
	if len(segments) == 0 {
		return
	}
	marker := paperReferencesTag.FindSubmatch(bytes.TrimSpace(raw))
	if marker == nil {
		return
	}
	start := segments[0].Start
	lineStart := bytes.LastIndexByte(source[:start], '\n') + 1
	lineEnd := paperMarkdownLineEnd(source, start)
	if !paperReferencesTag.Match(bytes.TrimSpace(source[lineStart:lineEnd])) {
		return
	}
	if string(marker[1]) == "start" {
		r.markerStart = append(r.markerStart, lineEnd)
	} else {
		r.markerEnd = append(r.markerEnd, lineStart)
	}
}

func paperMarkdownLineEnd(source []byte, start int) int {
	if stop := bytes.IndexByte(source[start:], '\n'); stop >= 0 {
		return start + stop + 1
	}
	return len(source)
}

func (r *paperBibliography) region(source string) (int, int, error) {
	if len(r.markerStart)+len(r.markerEnd) > 0 {
		if len(r.markerStart) != 1 || len(r.markerEnd) != 1 || r.markerStart[0] > r.markerEnd[0] {
			return -1, -1, errors.New("invalid paper bibliography boundaries")
		}
		return r.markerStart[0], r.markerEnd[0], nil
	}
	if r.start >= 0 && r.titleEnd < r.end && strings.TrimSpace(source[r.titleEnd:r.end]) != "" {
		return r.start, r.end, nil
	}
	return -1, -1, nil
}
