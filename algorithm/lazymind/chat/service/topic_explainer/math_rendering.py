"""Compile explicit TeX delimiters to offline, browser-native MathML."""
from html import escape, unescape
from html.parser import HTMLParser
import re
from xml.etree import ElementTree

from latex2mathml.converter import convert
from lazyllm.tools.agent import ToolExecutionError


_FORMULA = re.compile(r'\\\[(.*?)\\\]|\\\((.*?)\\\)|\$\$(.*?)\$\$', re.S)
_SKIP = {'script', 'style', 'pre', 'code', 'math', 'textarea', 'title', 'option', 'desc'}
# Generated SVG commonly uses x_{l+1}, H_res and A^k without delimiters.
# Restrict implicit recognition to a one-letter base, preserving code-like identifiers.
_SVG_SYMBOL = re.compile(r'(?<![\w_])([A-Za-z])([_^])(\{[^{}_^\\\n]+\}|[A-Za-z0-9]+)(?![A-Za-z0-9_])', re.ASCII)
_FIGURE_FORMULA = re.compile(_FORMULA.pattern + r'|(?<![\\$])\$(?![\s$])([^$\n]*?[^\s$])\$(?![\d$])', re.S)
_LABEL_TOKEN = re.compile(_FIGURE_FORMULA.pattern + '|' + _SVG_SYMBOL.pattern + '|.', re.S | re.ASCII)
_CONTEXT = _SKIP | {'figure', 'svg', 'text', 'tspan', 'textpath', 'foreignobject'}
_SIZED_FENCE = re.compile(r'(\\(?:big|Big|bigg|Bigg)[lmr]?\s*)\\(lceil|rceil|lfloor|rfloor|langle|rangle)\b')
_FENCES = {'lceil': '⌈', 'rceil': '⌉', 'lfloor': '⌊', 'rfloor': '⌋', 'langle': '⟨', 'rangle': '⟩'}
_ARG_EXTREMUM = re.compile(r'(?<!\\)\\arg(?:\s*\\)?(min|max)(?![a-zA-Z])')
_MAX_DIAGNOSTICS = 5


def label_tokens(text):
    """Keep mathematical groups together when wrapping graph labels into SVG text nodes."""
    return (match.group() for match in _LABEL_TOKEN.finditer(text or ''))


def _typeset(source, display):
    source = unescape(source).strip()
    if not source:
        raise ValueError('Empty formula')
    # aligned is an unnumbered alignment; the library names that environment align*.
    source = re.sub(r'(\\(?:begin|end)\s*\{)aligned(\})', r'\1align*\2', source)
    # The converter sizes literal fences correctly but leaves these named ones
    # untranslated after \big/\Big. Preserve the requested size and fence meaning.
    source = _SIZED_FENCE.sub(lambda item: item.group(1) + _FENCES[item.group(2)], source)
    source = _ARG_EXTREMUM.sub(lambda item: r'\operatorname{arg' + item.group(1) + '}', source)
    result = convert(source, display=display)
    # The converter leaves unsupported commands as visible text. Surface them to
    # the author rather than publishing a page that appears successfully typeset.
    root = ElementTree.fromstring(result)
    unknown = next((match for text in root.itertext()
                    if (match := re.search(r'\\[a-zA-Z]+', text))), None)
    if unknown:
        raise ValueError(f'Unsupported TeX command {unknown.group()}')
    return result, root


def _svg_math(node):
    """SVG text can contain tspans, but cannot lay out MathML children."""
    tag = node.tag.rsplit('}', 1)[-1]
    if tag in ('math', 'mrow'):
        return ''.join(_svg_math(child) for child in node)
    if tag in ('mo', 'mi', 'mn', 'mtext'):
        return escape(node.text or '')
    if tag in ('msup', 'msub'):
        shift = 'super' if tag == 'msup' else 'sub'
        return (_svg_math(node[0]) + f'<tspan baseline-shift="{shift}" font-size="75%">'
                + _svg_math(node[1]) + '</tspan>')
    raise ValueError('For a two-dimensional SVG formula, place the TeX in an HTML div '
                     'inside a positioned foreignObject with width and height')


class _TextRanges(HTMLParser):
    def __init__(self, html):
        super().__init__(convert_charrefs=False)
        self.html = html
        self.lines = [0]
        self.lines.extend(match.end() for match in re.finditer('\n', html))
        self.start = None
        self.context = []
        self.replacements = []
        self.diagnostics = []
        self.feed(html)
        self.flush(len(html))

    def absolute_offset(self):
        line, column = self.getpos()
        return self.lines[line - 1] + column

    def diagnostic(self, message):
        if len(self.diagnostics) < _MAX_DIAGNOSTICS and message not in self.diagnostics:
            self.diagnostics.append(message)

    def typeset(self, match, svg=False):
        if len(self.diagnostics) == _MAX_DIAGNOSTICS:
            return match.group(0)
        try:
            source = next(value for value in match.groups() if value is not None)
            display = 'block' if match[1] is not None or match[3] is not None else 'inline'
            markup, root = _typeset(source, display)
            return _svg_math(root) if svg else markup
        except Exception as exc:
            source = unescape(match.group(0)).strip()
            detail = str(exc).strip()
            reason = f'{type(exc).__name__}: {detail[:160]}' if detail else type(exc).__name__
            self.diagnostic(f'{reason} in {source[:240]}')
            return match.group(0)

    def flush(self, end):
        if self.start is not None:
            raw = self.html[self.start:end]
            svg = bool(self.context and self.context[-1] in ('text', 'tspan', 'textpath'))
            pattern = _FIGURE_FORMULA if svg or 'figure' in self.context else _FORMULA
            pieces, offset = [], 0
            for match in pattern.finditer(raw):
                literal = raw[offset:match.start()]
                pieces.append(self.svg_literal(literal) if svg else literal)
                pieces.append(self.typeset(match, svg))
                offset = match.end()
            tail = raw[offset:]
            pieces.append(self.svg_literal(tail) if svg else tail)
            rendered = ''.join(pieces)
            remaining = pattern.sub('', raw)
            unclosed = re.search(r'\\[\[(]|\$\$', remaining)
            if unclosed:
                snippet = unescape(remaining[unclosed.start():unclosed.start() + 160])
                self.diagnostic(f'Unclosed TeX delimiter near {snippet}. Keep the formula in one text node.')
            if rendered != raw:
                self.replacements.append((self.start, end, rendered))
            self.start = None

    def svg_literal(self, fragment):
        if re.search(r'\\[A-Za-z]+', fragment):
            self.diagnostic(f'Undelimited TeX in SVG label {unescape(fragment)[:160]}. '
                            r'Use \(…\) for a formula.')

        def symbol(match):
            base, sign, value = match.groups()
            shift = 'sub' if sign == '_' else 'super'
            return f'{base}<tspan baseline-shift="{shift}" font-size="75%">{value.strip("{}")}</tspan>'
        rendered = _SVG_SYMBOL.sub(symbol, fragment)
        if re.search(r'[_^]\{', rendered):
            self.diagnostic(f'Complex script in SVG label {unescape(fragment)[:160]}. '
                            r'Wrap the expression in \(…\) to typeset its structure.')
        return rendered

    def handle_starttag(self, tag, attrs):
        self.flush(self.absolute_offset())
        if tag in _CONTEXT:
            self.context.append(tag)

    def handle_startendtag(self, tag, attrs):
        self.flush(self.absolute_offset())

    def handle_endtag(self, tag):
        self.flush(self.absolute_offset())
        if self.context and tag == self.context[-1]:
            self.context.pop()

    def handle_comment(self, data):
        self.flush(self.absolute_offset())

    def handle_data(self, data):
        if (not any(tag in _SKIP for tag in self.context)
                and (not self.context or self.context[-1] != 'svg') and self.start is None):
            self.start = self.absolute_offset()

    def handle_entityref(self, name):
        self.handle_data(name)

    def handle_charref(self, name):
        self.handle_data(name)


def render_math(html, section_key):
    try:
        parsed = _TextRanges(html)
    except Exception as exc:
        message = f'Formula in section {section_key}: {exc}. Correct its TeX and publish again.'
        raise ToolExecutionError(message) from exc
    if parsed.diagnostics:
        details = '\n'.join(f'- {diagnostic}' for diagnostic in parsed.diagnostics)
        raise ToolExecutionError(f'TeX issues in {section_key} (up to {_MAX_DIAGNOSTICS} shown):\n'
                                 f'{details}\nCorrect these formulas before previewing or publishing.')
    for start, end, replacement in reversed(parsed.replacements):
        html = html[:start] + replacement + html[end:]
    return html
