"""Source-preserving HTML operations shared by PPT preview and workflow editing."""
from __future__ import annotations

import json
import re
from html import escape as _html_escape
from html import unescape as _html_unescape
from html.parser import HTMLParser
from typing import Any

from .presentation_edit import available_font_families
from .text_format import text_format as _validate_text_format


_VOID_TAGS = frozenset({
    'area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input',
    'link', 'meta', 'param', 'source', 'track', 'wbr',
})


_PROTECTED_TAGS = frozenset({'html', 'head', 'body', 'style', 'script'})


_PROTECTED_IDS = frozenset({'bg', 'ct'})


_PROTECTED_CLASSES = frozenset({'wrapper'})


_ITEM_TAGS = ('li', 'tr', 'td', 'div', 'section', 'article', 'p', 'span')


_SAFE_STYLE_PROPERTY_RE = re.compile(r'^(?:--)?[a-z][a-z0-9-]{0,63}$')


_UNSAFE_STYLE_VALUE_RE = re.compile(
    r'(?:url\s*\(|expression\s*\(|javascript\s*:|behavior\s*:|-moz-binding)', re.I,
)


def _coerce_str(value: Any, default: str = '') -> str:
    if value is None:
        return default
    text = str(value).strip()
    return default if text.lower() in _NULLISH else text


_NULLISH = frozenset({'', 'null', 'none', 'undefined', 'nil'})


def _strip_tags(fragment: str) -> str:
    text = re.sub(r'<[^>]+>', ' ', fragment or '')
    text = re.sub(r'&nbsp;|&#160;', ' ', text, flags=re.I)
    text = re.sub(r'&amp;', '&', text, flags=re.I)
    text = re.sub(r'&lt;', '<', text, flags=re.I)
    text = re.sub(r'&gt;', '>', text, flags=re.I)
    return re.sub(r'\s+', ' ', text).strip()


_INHERITED_TEXT_STYLES = {'font-family', 'font-size', 'font-weight', 'font-style', 'text-decoration', 'color'}


class _HtmlTree(HTMLParser):
    """Minimal element tree carrying exact source spans (stdlib only).

    Enough to delete or retext one element of an already generated slide without
    re-running the page-html LLM. Not a general HTML5 parser: it tolerates stray
    end tags and unclosed elements, which is all the generated decks contain.
    """

    def __init__(self, html: str) -> None:
        super().__init__(convert_charrefs=True)
        self.html = html
        self._line_starts = [0] + [i + 1 for i, ch in enumerate(html) if ch == '\n']
        self.nodes: list[dict[str, Any]] = []
        self.texts: list[dict[str, Any]] = []
        self._open: list[int] = []
        self.feed(html)
        self.close()
        for node in self.nodes:
            if node['end'] is None:
                node['end'] = len(html)

    def _offset(self) -> int:
        line, col = self.getpos()
        return self._line_starts[line - 1] + col

    def handle_starttag(self, tag: str, attrs: list) -> None:
        start = self._offset()
        raw = self.get_starttag_text() or f'<{tag}>'
        attr_map = {k: (v or '') for k, v in attrs}
        node = {
            'tag': tag,
            'attrs': attr_map,
            'id': attr_map.get('id', ''),
            'el': attr_map.get('data-el', '').strip(),
            'group': attr_map.get('data-group', '').strip(),
            'classes': attr_map.get('class', '').split(),
            'start': start,
            'open_end': start + len(raw),
            'end': None,
            'parent': self._open[-1] if self._open else None,
            'children': [],
        }
        index = len(self.nodes)
        self.nodes.append(node)
        if node['parent'] is not None:
            self.nodes[node['parent']]['children'].append(index)
        if tag in _VOID_TAGS or raw.rstrip().endswith('/>'):
            node['end'] = node['open_end']
        else:
            self._open.append(index)

    def handle_startendtag(self, tag: str, attrs: list) -> None:
        self.handle_starttag(tag, attrs)

    def handle_endtag(self, tag: str) -> None:
        for depth in range(len(self._open) - 1, -1, -1):
            if self.nodes[self._open[depth]]['tag'] != tag:
                continue
            close = self.html.find('>', self._offset())
            end = close + 1 if close != -1 else self._offset()
            for index in self._open[depth:]:
                if self.nodes[index]['end'] is None:
                    self.nodes[index]['end'] = end
            del self._open[depth:]
            return

    def handle_data(self, data: str) -> None:
        if data:
            self.texts.append({
                'start': self._offset(),
                'text': data,
                'parent': self._open[-1] if self._open else None,
            })

    def ancestors(self, index: int) -> list[int]:
        chain = []
        parent = self.nodes[index]['parent']
        while parent is not None:
            chain.append(parent)
            parent = self.nodes[parent]['parent']
        return chain

    def is_protected(self, index: int) -> bool:
        node = self.nodes[index]
        return (
            node['tag'] in _PROTECTED_TAGS
            or node['id'] in _PROTECTED_IDS
            or bool(set(node['classes']) & _PROTECTED_CLASSES)
        )

    def inside_raw_text(self, offset: int) -> bool:
        """True when offset falls inside a <style> / <script> body."""
        return any(
            node['tag'] in ('style', 'script') and node['open_end'] <= offset < node['end']
            for node in self.nodes
        )

    def node_text(self, index: int) -> str:
        node = self.nodes[index]
        return _strip_tags(self.html[node['open_end']:node['end']])

    def find_repeated_item(self, index: int) -> int:
        """Walk up to the element that is one item of a repeated group.

        A KPI card lives as `.stat-card` among sibling `.stat-card`s; deleting
        that element (not its inner text node) is what removes the item.
        """
        for candidate in [index] + self.ancestors(index):
            if self.is_protected(candidate):
                break
            if len(self.siblings_like(candidate)) > 1:
                return candidate
        for candidate in [index] + self.ancestors(index):
            if self.is_protected(candidate):
                break
            if self.nodes[candidate]['tag'] in _ITEM_TAGS:
                return candidate
        return index

    def siblings_like(self, index: int) -> list[int]:
        """Siblings sharing this element's tag and class list, including itself."""
        node = self.nodes[index]
        parent = node['parent']
        if parent is None:
            return [index]
        signature = (node['tag'], tuple(node['classes']))
        return [
            sibling for sibling in self.nodes[parent]['children']
            if (self.nodes[sibling]['tag'], tuple(self.nodes[sibling]['classes'])) == signature
        ]


def _sync_doc_title(html: str, old: str, new: str, applied: list[str]) -> str:
    """Keep <head><title> in step with a retexted on-slide title.

    The UI page label and title_hint come from <title> (see _title_from_html),
    so leaving it behind makes a renamed slide keep its old name in the deck
    sidebar. Only rewrite it when it still holds exactly the replaced text —
    a <title> that says something else is deliberate.
    """
    if not old or old == new:
        return html
    match = re.search(r'(<title[^>]*>)(.*?)(</title>)', html, re.I | re.S)
    if not match or match.group(2).strip() != old:
        return html
    applied.append(f'synced <title> -> {new!r}')
    return html[:match.start()] + match.group(1) + new + match.group(3) + html[match.end():]


def _set_inline_styles(html: str, node: dict[str, Any], styles: Any) -> str:
    """Merge a constrained style map into one selected element's start tag."""
    if not isinstance(styles, dict) or not styles:
        raise ValueError('set_style requires a non-empty styles object')
    clean: dict[str, str] = {}
    for raw_name, raw_value in styles.items():
        name = _coerce_str(raw_name).lower()
        # CSS "none" is a meaningful reset, not a missing/null tool argument.
        value = raw_value.strip() if isinstance(raw_value, str) else _coerce_str(raw_value)
        if not _SAFE_STYLE_PROPERTY_RE.fullmatch(name):
            raise ValueError(f'unsafe CSS property {name!r}')
        if not value or len(value) > 500 or any(ch in value for ch in '<>;'):
            raise ValueError(f'unsafe CSS value for {name!r}')
        if _UNSAFE_STYLE_VALUE_RE.search(value):
            raise ValueError(f'unsafe CSS value for {name!r}')
        if name == 'font':
            raise ValueError(
                'Use font-family and separate font-size/font-weight; font shorthand bypasses availability checks'
            )
        if name == 'font-size':
            size_match = re.fullmatch(r'(\d+(?:\.\d+)?)(px|pt)(?:\s*!important)?', value, re.I)
            if size_match:
                points = float(size_match.group(1)) * (0.75 if size_match.group(2).lower() == 'px' else 1)
                _validate_text_format(font_size_pt=points)
        if name == 'font-family':
            requested = re.sub(r'\s*!important\s*$', '', value, flags=re.I).strip().strip('\"\'')
            available = {f.casefold(): f for f in available_font_families()}
            if requested.casefold() not in available:
                from lazymind.chat.engine.tools.file_resources.font_library import ensure_font
                requested = ensure_font(requested, True)
                available[requested.casefold()] = requested
            value = json.dumps(available[requested.casefold()], ensure_ascii=False) + ' !important'
        if name in _INHERITED_TEXT_STYLES and not value.endswith('!important'):
            value += ' !important'
        clean[name] = value

    inherited_text_styles = {key: value for key, value in clean.items() if key in _INHERITED_TEXT_STYLES}
    if inherited_text_styles:
        # Override inherited and explicit descendant fonts within this selection
        # only, including a prior deck-level !important override.
        fragment = html[node['start']:node['end']]
        tree = _HtmlTree(fragment)
        for child in reversed(tree.nodes):
            if child['tag'] not in {'style', 'script'}:
                child_styles = clean if child['parent'] is None else inherited_text_styles
                fragment = _merge_inline_styles(fragment, child, child_styles)
        return html[:node['start']] + fragment + html[node['end']:]

    return _merge_inline_styles(html, node, clean)


def _merge_inline_styles(html: str, node: dict[str, Any], clean: dict[str, str]) -> str:
    start_tag = html[node['start']:node['open_end']]
    style_match = re.search(r'\sstyle\s*=\s*(["\'])(.*?)\1', start_tag, re.I | re.S)
    declarations: dict[str, str] = {}
    if style_match:
        for part in _html_unescape(style_match.group(2)).split(';'):
            if ':' not in part:
                continue
            key, value = part.split(':', 1)
            key = key.strip().lower()
            if _SAFE_STYLE_PROPERTY_RE.fullmatch(key):
                declarations[key] = value.strip()
    declarations.update(clean)
    encoded = _html_escape(
        '; '.join(f'{name}: {value}' for name, value in declarations.items()), quote=True,
    )
    if style_match:
        revised_tag = (
            start_tag[:style_match.start()] + f' style="{encoded}"'
            + start_tag[style_match.end():]
        )
    else:
        closing = '/>' if start_tag.rstrip().endswith('/>') else '>'
        at = start_tag.rfind(closing)
        if at < 0:
            raise ValueError('selected element has an invalid start tag')
        revised_tag = start_tag[:at] + f' style="{encoded}"' + start_tag[at:]
    return html[:node['start']] + revised_tag + html[node['open_end']:]


def _is_ppt_raster_proxy(node: dict[str, Any]) -> bool:
    """True for an addressable object laid over an exact full-slide render."""
    return _coerce_str((node.get('attrs') or {}).get('data-lazymind-ppt-proxy')).lower() == 'true'


def _visible_text_segments(tree: _HtmlTree, index: int) -> list[dict[str, Any]]:
    """Visible text nodes inside one item, in document order."""
    node = tree.nodes[index]
    return [
        text for text in tree.texts
        if node['open_end'] <= text['start'] < node['end']
        and text['text'].strip()
        and not tree.inside_raw_text(text['start'])
    ]


def _write_text_nodes(html: str, text_nodes: list[dict], values: list[str], *,
                      preserve_spacing: bool = True) -> str:
    for text_node, value in reversed(list(zip(text_nodes, values))):
        old = text_node['text']
        if value == (old.strip() if preserve_spacing else old):
            continue
        start = text_node['start']
        end = html.find('<', start)
        if end < 0:
            end = len(html)
        replacement = _html_escape(value, quote=False)
        if preserve_spacing:
            raw = html[start:end]
            leading = raw[:len(raw) - len(raw.lstrip())]
            trailing = raw[len(raw.rstrip()):]
            replacement = leading + replacement + trailing
        html = html[:start] + replacement + html[end:]
    return html


def _visible_text_by_element(tree: _HtmlTree) -> dict[int, list[dict[str, Any]]]:
    hidden = set()
    for index, node in enumerate(tree.nodes):
        attrs = node['attrs']
        if (node['parent'] in hidden or node['tag'] in {'head', 'script', 'style', 'template', 'noscript'}
                or 'hidden' in attrs or attrs.get('aria-hidden') == 'true'
                or 'speaker-notes' in (node['id'], node['el'], *node['classes'])):
            hidden.add(index)
    visible: dict[int, list[dict[str, Any]]] = {}
    for text in tree.texts:
        parent = text['parent']
        if parent is None or parent in hidden:
            continue
        for index in (parent, *tree.ancestors(parent)):
            if not tree.is_protected(index):
                visible.setdefault(index, []).append(text)
    return visible


def _display_text(spans: list[dict[str, Any]]) -> str:
    return ' '.join(''.join(span['text'] for span in spans).split())


def visible_ppt_text(tree: _HtmlTree) -> list[str]:
    return list(dict.fromkeys(
        text for spans in _visible_text_by_element(tree).values() if (text := _display_text(spans))
    ))


def edit_visible_ppt_text(html: str, exact_text: str, *, replacement: str = '',
                          color: str | None = None) -> str:
    tree = _HtmlTree(html)
    visible = _visible_text_by_element(tree)
    exact_text = ' '.join(exact_text.split())
    matches = [index for index, spans in visible.items() if exact_text and _display_text(spans) == exact_text]
    ancestors = {parent for index in matches for parent in tree.ancestors(index)}
    matches = [index for index in matches if index not in ancestors]
    if len(matches) != 1:
        raise ValueError('The text must identify exactly one visible element on this page')
    target = matches[0]
    node = tree.nodes[target]
    proxy_style = {'opacity': '1'} if _is_ppt_raster_proxy(node) else {}
    if color is not None:
        return _set_inline_styles(html, node, {'color': color, **proxy_style})
    if replacement == exact_text:
        return html
    spans = visible[target]
    # Keep inline markup and use the spacing from the replacement itself.
    values = []
    offset = 0
    for span in spans[:-1]:
        end = offset + len(span['text'])
        values.append(replacement[offset:end])
        offset = end
    edited = _write_text_nodes(html, spans, [*values, replacement[offset:]], preserve_spacing=False)
    edited = _sync_doc_title(edited, exact_text, _html_escape(replacement, quote=False), [])
    if proxy_style:
        edited = _set_inline_styles(edited, _HtmlTree(edited).nodes[target], proxy_style)
    return edited


def ppt_html_images(tree: _HtmlTree) -> list[dict[str, Any]]:
    body = next((index for index, node in enumerate(tree.nodes) if node['tag'] == 'body'), None)
    return [node for index, node in enumerate(tree.nodes)
            if node['tag'] == 'img' and (body is None or body in tree.ancestors(index))]


def replace_ppt_html_image(html: str, node: dict[str, Any], source: str) -> str:
    if node['tag'] != 'img' or not re.fullmatch(r'data:image/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+', source):
        raise ValueError('Invalid image replacement')
    attrs = {**node['attrs'], 'src': source}
    # Responsive candidates otherwise take precedence over the new source.
    attrs.pop('srcset', None)
    opening = '<img ' + ' '.join(f'{key}="{_html_escape(value, quote=True)}"' for key, value in attrs.items()) + '>'
    return html[:node['start']] + opening + html[node['open_end']:]
