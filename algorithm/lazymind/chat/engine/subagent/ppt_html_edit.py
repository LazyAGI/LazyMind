"""Edit one selected HTML preview without re-entering the rendering workflow."""
import base64
import hashlib
from html import escape, unescape
import re
from pathlib import Path
from typing import Any, Dict

from bs4 import BeautifulSoup, Tag
from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError

from .context import require_context
from .tools import _materialize_local_path, _read_ppt_image, _workflow_client

_RECEIPT = 'ppt_html_color_receipt'
_OPENING_TAG = re.compile(r"""<[\w:-]+(?:[^"'<>]|"[^"]*"|'[^']*')*>""")
_HIDDEN = {'head', 'script', 'style', 'template', 'noscript'}


def _text(node: Tag) -> str:
    return ' '.join(node.get_text().split())


def _text_nodes(soup):
    for node in (soup.body or soup).find_all(True):
        if not any(tag.name in _HIDDEN or tag.has_attr('hidden')
                   or tag.get('aria-hidden') == 'true'
                   or tag.get('id') == 'speaker-notes' or tag.get('data-el') == 'speaker-notes'
                   or 'speaker-notes' in tag.get('class', [])
                   for tag in (node, *node.parents)) and _text(node):
            yield node


def _find_text(soup, target: str) -> Tag:
    target = ' '.join(target.split())
    matches = [node for node in _text_nodes(soup) if _text(node) == target]
    ancestors = {id(parent) for node in matches for parent in node.parents}
    matches = [node for node in matches if id(node) not in ancestors]
    if len(matches) != 1:
        raise ToolExecutionError('The text must identify exactly one visible element on this page')
    return matches[0]


def _opening_tag(markup: str, node: Tag):
    lines = markup.split('\n', node.sourceline - 1)
    start = len(markup) - len(lines[-1]) + node.sourcepos
    opening = _OPENING_TAG.match(markup, start)
    if opening is None:
        raise ToolExecutionError('Unable to locate the original opening tag')
    return opening


def _replace_tag(markup: str, soup, node: Tag, attrs: dict) -> str:
    opening = _opening_tag(markup, node)
    tag = soup.new_tag(node.name, attrs=attrs).decode().removesuffix(f'</{node.name}>')
    return markup[:opening.start()] + tag + markup[opening.end():]


def _recolor(markup: str, target: str, color: str) -> str:
    if not re.fullmatch(r'#[0-9a-fA-F]{6}', color):
        raise ToolExecutionError('Provide a six-digit hex color')
    soup = BeautifulSoup(markup, 'html.parser')
    node = _find_text(soup, target)
    attrs = dict(node.attrs)
    existing = attrs.get('style', '').strip().rstrip(';')
    declaration = f'color: {color.upper()} !important;'
    if existing.split(';')[-1].strip() == declaration.rstrip(';'):
        return markup
    attrs['style'] = f'{existing}; {declaration}' if existing else declaration
    return _replace_tag(markup, soup, node, attrs)


def _replace_text(markup: str, target: str, replacement: str) -> str:
    soup = BeautifulSoup(markup, 'html.parser')
    node = _find_text(soup, target)
    opening = _opening_tag(markup, node)
    match = re.match(r'([^<]*)</', markup[opening.end():])
    if match is None or ' '.join(unescape(match[1]).split()) != _text(node):
        raise ToolExecutionError('Select an exact text element without embedded objects')
    return markup[:opening.end()] + escape(replacement) + markup[opening.end() + len(match[1]):]


def _replace_image(markup: str, filename: str, image_index: int | None) -> str:
    soup = BeautifulSoup(markup, 'html.parser')
    images = (soup.body or soup).find_all('img')
    if image_index is None and len(images) == 1:
        image_index = 1
    if image_index is None or not 1 <= image_index <= len(images):
        raise ToolExecutionError('Select an existing foreground picture by its inspected index')
    node = images[image_index - 1]
    mime, content = _read_ppt_image(filename)
    attrs = dict(node.attrs)
    attrs.pop('srcset', None)
    attrs['src'] = f'data:{mime};base64,{base64.b64encode(content).decode()}'
    return _replace_tag(markup, soup, node, attrs)


def _new_page(markup: str, title: str, body: str, text_color: str = '') -> str:
    soup = BeautifulSoup(markup, 'html.parser')
    if not soup.body or not title.strip():
        raise ToolExecutionError('A reference slide and a title are required')
    heading = soup.body.select_one('[data-el="title"], h1, h2')
    paragraph = soup.body.select_one('[data-el="narrative"], [data-el="body"], p')
    if (not heading or not paragraph or heading is paragraph
            or heading in paragraph.parents or paragraph in heading.parents):
        raise ToolExecutionError('The reference slide needs separate title and body elements')
    # Copy the reference layout and its stylesheet, retaining only title and body content.
    keep = {id(node) for target in (heading, paragraph) for node in (target, *target.parents)}
    for node in list(soup.body.find_all(True)):
        if node.parent is not None and id(node) not in keep:
            node.extract()
    heading.string, paragraph.string = title, body
    # Slide-specific inline colors should not become the default for a new page.
    if text_color and not re.fullmatch(r'#[0-9a-fA-F]{6}', text_color):
        raise ToolExecutionError('New slide text color must be a six-digit hex value')
    for node in (heading, paragraph):
        style = re.sub(r'(^|;)\s*color\s*:[^;]*', '', node.get('style', ''), flags=re.IGNORECASE).strip('; ')
        if text_color:
            style = f'{style}; color: {text_color} !important' if style else f'color: {text_color} !important'
        if style:
            node['style'] = style
        else:
            node.attrs.pop('style', None)
    if soup.title:
        soup.title.string = title
    for script in soup.find_all('script'):
        script.decompose()
    return str(soup)


def _read_page(page: int):
    ctx = require_context()
    session = str(ctx.params.get('session_id') or '')
    if ctx.agent_type != 'ppt_html_color_edit' or not session:
        raise ToolExecutionError('A bound HTML preview editing task is required')
    client = _workflow_client()
    rows = client.list_artifacts(session).result.get('artifacts') or []
    candidates = [row for row in rows if row.get('slot') == 'preview_html'
                  and row.get('selected', True) and not row.get('deleted')
                  and row.get('validity') == 'effective' and row.get('sort_order') == page]
    if page < 1 or len(candidates) != 1:
        raise ToolExecutionError('The requested preview page is missing or ambiguous')
    selected = candidates[0]
    row = {**client.read_artifact(selected['artifact_id']).result, 'order_version': selected['order_version']}
    value = row.get('value')
    if isinstance(value, str):
        markup = value
    elif not isinstance(value, dict):
        raise ToolExecutionError('The selected preview has no readable HTML')
    elif isinstance(value.get('text'), str):
        markup = value['text']
    elif value.get('content_base64'):
        markup = base64.b64decode(value['content_base64'], validate=True).decode('utf-8')
    elif value.get('path'):
        markup = Path(_materialize_local_path(value['path'])).read_bytes().decode('utf-8')
    else:
        raise ToolExecutionError('The selected preview has no readable HTML')
    return client, session, row, markup


def _source_token(row: dict) -> str:
    # Core assigns revisions and draft versions; signed asset URLs can change on each read.
    identity = (row['artifact_id'], row['revision'], row.get('draft_version', 0), row['order_version'])
    return hashlib.sha256(repr(identity).encode()).hexdigest()[:24]


@fc_register(host_file='NONE')
def inspect_current_ppt_html(page: int) -> Dict[str, Any]:
    """Read candidate visible texts for one existing HTML preview page (one-based)."""
    _, _, row, markup = _read_page(page)
    soup = BeautifulSoup(markup, 'html.parser')
    texts = dict.fromkeys(_text(node) for node in _text_nodes(soup))
    images = (soup.body or soup).find_all('img')
    return {
        'page': page,
        'source_token': _source_token(row),
        'visible_text': [text for text in texts if len(text) <= 500][:100],
        'pictures': [{'index': index, 'alt': str(node.get('alt', ''))[:100]}
                     for index, node in enumerate(images, 1)],
    }


def _publish(page: int, source_token: str, edit, *, insertion: tuple[int | None, str] | None = None):
    ctx = require_context()
    if ctx.local_artifacts([_RECEIPT]):
        raise ToolExecutionError('This task already published an edit')
    client, session, row, markup = _read_page(page)
    if (insertion is None or source_token) and _source_token(row) != source_token:
        raise ToolExecutionError('The page changed after inspection; inspect again before publishing')
    edited = edit(markup)
    revision = row['revision']
    if insertion:
        position, notes = insertion
        result = client.insert_ppt_page(session, position, edited, notes, row['order_version']).result
        page, revision = result['position'], result['revision']
    elif edited != markup:
        revision = client.patch_ppt_page(
            session, row['list_index'], revision, edited, draft_version=row.get('draft_version', 0),
        ).result['revision']
    receipt = {'data': {'page': page, 'revision': revision}}
    seq = ctx.next_artifact_seq(_RECEIPT)
    ctx.record_local_artifact(_RECEIPT, 'json', receipt, seq)
    ctx.emit({'type': 'artifact', 'slot': _RECEIPT, 'content_type': 'json', 'value': receipt, 'seq': seq})
    return receipt['data']


@fc_register(host_file='NONE')
def publish_ppt_html_color(page: int, exact_text: str, color: str, source_token: str) -> Dict[str, Any]:
    """Apply a six-digit hex text color to the exact inspected text."""
    return _publish(page, source_token, lambda markup: _recolor(markup, exact_text, color))


@fc_register(host_file='NONE')
def publish_ppt_html_text(page: int, exact_text: str, replacement: str, source_token: str) -> Dict[str, Any]:
    """Replace one exact visible text element, preserving its layout, attributes and other content."""
    return _publish(page, source_token, lambda markup: _replace_text(markup, exact_text, replacement))


@fc_register(host_file='NONE')
def publish_ppt_html_image(page: int, filename: str, source_token: str,
                           image_index: int | None = None) -> Dict[str, Any]:
    """Replace one foreground picture with a named upload, preserving the picture box and page."""
    return _publish(page, source_token, lambda markup: _replace_image(markup, filename, image_index))


@fc_register(host_file='NONE')
def insert_ppt_html_page(reference_page: int, title: str, body: str, notes: str,
                         position: int | None = None, text_color: str = '', source_token: str = '') -> Dict[str, Any]:
    """Append one slide and its notes using a style reference. Set position only to insert before a page."""
    return _publish(reference_page, source_token, lambda markup: _new_page(markup, title, body, text_color),
                    insertion=(position, notes))


def runtime_extension():
    from .extensions import RuntimeExtension

    return RuntimeExtension(
        tools=lambda: [inspect_current_ppt_html, publish_ppt_html_color, publish_ppt_html_text,
                       publish_ppt_html_image, insert_ppt_html_page],
        output_instruction='Inspect the requested page, then publish once. Publication emits the required receipt.',
        publisher_owned_outputs=True,
        inherit_skills=False,
        include_reasoning=False,
        tool_call_limits={'inspect_current_ppt_html': 3, 'publish_ppt_html_color': 3},
    )
