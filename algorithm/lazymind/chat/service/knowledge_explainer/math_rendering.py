"""Compile explicit TeX delimiters to offline, browser-native MathML."""
from html import unescape
from html.parser import HTMLParser
import re
from xml.etree import ElementTree

from latex2mathml.converter import convert
from lazyllm.tools.agent import ToolExecutionError


_FORMULA = re.compile(r'\\\[(.*?)\\\]|\\\((.*?)\\\)|\$\$(.*?)\$\$', re.S)
_SKIP = {'script', 'style', 'pre', 'code', 'svg', 'math', 'textarea'}
_SIZED_FENCE = re.compile(r'(\\(?:big|Big|bigg|Bigg)[lmr]?\s*)\\(lceil|rceil|lfloor|rfloor|langle|rangle)\b')
_FENCES = {'lceil': '⌈', 'rceil': '⌉', 'lfloor': '⌊', 'rfloor': '⌋', 'langle': '⟨', 'rangle': '⟩'}
_ARG_EXTREMUM = re.compile(r'(?<!\\)\\arg(?:\s*\\)?(min|max)(?![a-zA-Z])')
_MAX_DIAGNOSTICS = 5


def _typeset(match):
    source = unescape(next(value for value in match.groups() if value is not None)).strip()
    display = 'inline' if match.group(2) is not None else 'block'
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
    return result


class _TextRanges(HTMLParser):
    def __init__(self, html):
        super().__init__(convert_charrefs=False)
        self.html = html
        self.lines = [0]
        self.lines.extend(match.end() for match in re.finditer('\n', html))
        self.start = None
        self.ignored = []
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

    def typeset(self, match):
        if len(self.diagnostics) == _MAX_DIAGNOSTICS:
            return match.group(0)
        try:
            return _typeset(match)
        except Exception as exc:
            source = unescape(match.group(0)).strip()
            detail = str(exc).strip()
            reason = f'{type(exc).__name__}: {detail[:160]}' if detail else type(exc).__name__
            self.diagnostic(f'{reason} in {source[:240]}')
            return match.group(0)

    def flush(self, end):
        if self.start is not None:
            raw = self.html[self.start:end]
            rendered = _FORMULA.sub(self.typeset, raw)
            remaining = _FORMULA.sub('', raw)
            unclosed = re.search(r'\\[\[(]', remaining)
            if unclosed:
                snippet = unescape(remaining[unclosed.start():unclosed.start() + 160])
                self.diagnostic(f'Unclosed TeX delimiter near {snippet}. Keep the formula in one text node.')
            if rendered != raw:
                self.replacements.append((self.start, end, rendered))
            self.start = None

    def handle_starttag(self, tag, attrs):
        self.flush(self.absolute_offset())
        if tag in _SKIP:
            self.ignored.append(tag)

    def handle_startendtag(self, tag, attrs):
        self.flush(self.absolute_offset())

    def handle_endtag(self, tag):
        self.flush(self.absolute_offset())
        if self.ignored and tag == self.ignored[-1]:
            self.ignored.pop()

    def handle_comment(self, data):
        self.flush(self.absolute_offset())

    def handle_data(self, data):
        if not self.ignored and self.start is None:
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
