"""Edit one selected HTML preview without re-entering the rendering workflow."""
import base64
import hashlib
import re
from pathlib import Path
from typing import Any, Dict

from bs4 import BeautifulSoup
from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError

from .context import require_context
from .tools import _materialize_local_path, _workflow_client

_RECEIPT = 'ppt_html_color_receipt'
_OPENING_TAG = re.compile(r"""<[\w:-]+(?:[^"'<>]|"[^"]*"|'[^']*')*>""")
_HIDDEN = {'head', 'script', 'style', 'template', 'noscript'}


def _text(node):
    return ' '.join(node.get_text().split())


def _text_nodes(soup):
    for node in (soup.body or soup).find_all(True):
        if not any(tag.name in _HIDDEN or tag.has_attr('hidden')
                   or tag.get('aria-hidden') == 'true'
                   or tag.get('id') == 'speaker-notes'
                   or 'speaker-notes' in tag.get('class', [])
                   for tag in (node, *node.parents)) and _text(node):
            yield node


def _recolor(markup: str, target: str, color: str) -> str:
    target = ' '.join(target.split())
    if not target or not re.fullmatch(r'#[0-9a-fA-F]{6}', color):
        raise ToolExecutionError('Provide exact visible text and a six-digit hex color')
    soup = BeautifulSoup(markup, 'html.parser')
    matches = [node for node in _text_nodes(soup) if _text(node) == target]
    ancestors = {id(parent) for node in matches for parent in node.parents}
    matches = [node for node in matches if id(node) not in ancestors]
    if len(matches) != 1:
        raise ToolExecutionError('The text must identify exactly one visible element on this page')
    node = matches[0]
    lines = markup.splitlines(keepends=True)
    start = sum(map(len, lines[:node.sourceline - 1])) + node.sourcepos
    opening = _OPENING_TAG.match(markup, start)
    if opening is None:
        raise ToolExecutionError('Unable to locate the original opening tag')
    attrs = dict(node.attrs)
    existing = attrs.get('style', '').strip().rstrip(';')
    declaration = f'color: {color.upper()} !important;'
    if existing.split(';')[-1].strip() + ';' == declaration:
        return markup
    attrs['style'] = f'{existing}; {declaration}' if existing else declaration
    tag = soup.new_tag(node.name, attrs=attrs).decode().removesuffix(f'</{node.name}>')
    return markup[:start] + tag + markup[opening.end():]


def _read_page(page: int):
    ctx = require_context()
    session = str(ctx.params.get('_ppt_html_edit_session_id') or '')
    if ctx.agent_type != 'ppt_html_color_edit' or not session:
        raise ToolExecutionError('A bound HTML preview editing task is required')
    client = _workflow_client()
    rows = client.list_artifacts(session).result.get('artifacts') or []
    candidates = [row for row in rows if row.get('slot') == 'preview_html'
                  and row.get('selected', True) and not row.get('deleted')
                  and row.get('validity') == 'effective' and row.get('sort_order') == page]
    if page < 1 or len(candidates) != 1:
        raise ToolExecutionError('The requested preview page is missing or ambiguous')
    row = client.read_artifact(candidates[0]['artifact_id']).result
    if row.get('revision') != candidates[0].get('revision'):
        raise ToolExecutionError('The page changed; inspect the current version again')
    value = row['value']
    if isinstance(value, str):
        markup = value
    elif isinstance(value.get('text'), str):
        markup = value['text']
    elif value.get('content_base64'):
        markup = base64.b64decode(value['content_base64'], validate=True).decode('utf-8')
    else:
        markup = Path(_materialize_local_path(value.get('path', ''))).read_bytes().decode('utf-8')
    return client, session, row, candidates[0], markup


def _source_token(row, selected, markup):
    # Bind the read to this exact page, publication and draft, even for identical HTML.
    identity = (selected['list_index'], row['revision'], row.get('draft_version'), markup)
    return hashlib.sha256(repr(identity).encode()).hexdigest()


@fc_register(host_file='NONE')
def inspect_current_ppt_html(page: int) -> Dict[str, Any]:
    """Read candidate visible texts for one existing HTML preview page (one-based)."""
    _, _, row, selected, markup = _read_page(page)
    texts = dict.fromkeys(_text(node) for node in _text_nodes(BeautifulSoup(markup, 'html.parser')))
    return {'page': page, 'source_token': _source_token(row, selected, markup),
            'visible_text': [value for value in texts if len(value) <= 250][:100]}


@fc_register(host_file='NONE')
def publish_ppt_html_color(page: int, exact_text: str, color: str, source_token: str) -> Dict[str, Any]:
    """Apply a six-digit hex text color to one uniquely identified element and checkpoint that page."""
    ctx = require_context()
    if ctx.local_artifacts([_RECEIPT]):
        raise ToolExecutionError('This task already applied its color edit')
    client, session, row, selected, markup = _read_page(page)
    if _source_token(row, selected, markup) != source_token:
        raise ToolExecutionError('The page changed after inspection; inspect again before publishing')
    edited = _recolor(markup, exact_text, color)
    revision = row['revision']
    if edited != markup:
        result = client.patch_ppt_page(session, selected['list_index'], revision, edited,
                                       draft_version=row.get('draft_version', 0)).result
        revision = result['revision']
    receipt = {'data': {'page': page, 'revision': revision, 'text': exact_text, 'color': color.upper()}}
    seq = ctx.next_artifact_seq(_RECEIPT)
    ctx.record_local_artifact(_RECEIPT, 'json', receipt, seq)
    ctx.emit({'type': 'artifact', 'slot': _RECEIPT, 'content_type': 'json', 'value': receipt, 'seq': seq})
    return receipt['data']


def runtime_extension():
    from .extensions import RuntimeExtension

    return RuntimeExtension(
        tools=lambda: [inspect_current_ppt_html, publish_ppt_html_color],
        output_instruction='Inspect the requested page, then publish once. Publication emits the required receipt.',
        publisher_owned_outputs=True,
        inherit_skills=False,
        include_reasoning=False,
        tool_call_limits={'inspect_current_ppt_html': 3, 'publish_ppt_html_color': 3},
    )
