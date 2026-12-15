"""Restricted tools for editing a Workflow deck through an ordinary SubAgent."""
import json
from typing import Any, Dict, List, Optional
from typing_extensions import NotRequired, TypedDict

from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.engine.tools.artifact_output import artifact_output

from .context import require_context
from . import tools


class TextEdit(TypedDict):
    expected_text: str
    text: str
    id: NotRequired[str]
    page: NotRequired[int]


class SpeakerNote(TypedDict):
    page: int
    text: str


class LayoutEdit(TypedDict):
    page: int
    shape_id: int
    expected_box: List[float]
    box: List[float]


class StyleEdit(TypedDict, total=False):
    pages: List[int]
    slot_ids: List[str]
    text_scope: str
    target_font: str
    font_size_pt: float
    bold: bool
    italic: bool
    underline: bool
    text_color: str
    allow_download: bool


def enforce_failure_budget(event, failures):
    """End the task after two failures of one tool, not just block its execution."""
    for item in event.get('tool_results') or []:
        name = item.get('name')
        if name not in {'inspect_current_pptx', 'read_pptx_edit_material', 'publish_pptx_edit'}:
            continue
        result = item.get('result', item.get('content'))
        if isinstance(result, str):
            try:
                result = json.loads(result)
            except ValueError:
                result = {'ok': False}
        failed = not isinstance(result, dict) or result.get('ok') is False or result.get('status') == 'error'
        failures[name] = failures.get(name, 0) + 1 if failed else 0
        if failures[name] >= 2:
            raise ToolExecutionError(
                f'{name} failed twice; editing stopped without further retries. Original PPTX is retained.')


def _session() -> str:
    ctx = require_context()
    session = str(ctx.params.get('_pptx_edit_session_id') or '')
    if ctx.agent_type != 'pptx_edit' or not session:
        raise ToolExecutionError('A bound PPTX editing task is required')
    return session


@fc_register(host_file='NONE')
def inspect_current_pptx(page: int = 1) -> Dict[str, Any]:
    """Read ONE page's text, shape geometry, chart colors and notes. Pages are 1-based.

    Copy exact slot IDs, never guess. For all-page speeches read each page using
    next_page until null. Layout shape_ids differ from text slot IDs; copy the
    inspected box as expected_box for a local geometry edit. Boxes use inches.
    """
    result = tools.edit_presentation('native_pptx', 'inspect_content', pages=page,
                                     workflow_session_id=_session())
    return {'source_sha256': result['sha256'], 'slide_count': result['slide_count'],
            'pages': [{'page': p['page'],
                       'next_page': p['page'] + 1 if p['page'] < result['slide_count'] else None,
                       'slots': [{'id': s['id'], 'text': s['text'],
                                  **{k: s[k] for k in ('shape_name', 'shape_id') if s.get(k) is not None}}
                                 for s in p['slots']],
                       'speaker_notes': p['speaker_notes'],
                       'charts': p.get('charts', []), 'layout': p.get('layout')} for p in result['pages']]}


@fc_register(host_file='NONE')
def read_pptx_edit_material(slot: str = 'material_summary') -> Dict[str, Any]:
    """Read saved material_summary, requirement_analysis or presentation_timing; no research."""
    if slot not in {'material_summary', 'requirement_analysis', 'presentation_timing'}:
        raise ToolExecutionError('Only saved evidence, requirements and presentation timing may be read')
    rows = tools._public_workflow_artifacts(_session(), slot)
    rows = [row for row in rows if row.get('selected') and row.get('validity') == 'effective'
            and not row.get('deleted')]
    values = []
    for row in rows:
        artifact_id = row.get('artifact_id') or row.get('id')
        if not artifact_id:
            raise ToolExecutionError('Saved material has no artifact reference; do not guess IDs')
        values.append(tools._workflow_client().read_artifact(artifact_id).result)
    return artifact_output({'artifacts': values})


@fc_register(host_file='NONE')
def publish_pptx_edit(source_sha256: str,
                      text_edits: Optional[List[TextEdit]] = None,
                      speaker_notes: Optional[List[SpeakerNote]] = None,
                      require_all_notes: bool = False,
                      target_font: Optional[str] = None,
                      pages: Optional[List[int]] = None,
                      slot_ids: Optional[List[str]] = None,
                      text_scope: str = 'all',
                      allow_font_download: bool = True,
                      font_filename: Optional[str] = None,
                      style_edits: Optional[List[StyleEdit]] = None,
                      chart_edits: Optional[List[Dict[str, Any]]] = None,
                      layout_edits: Optional[List[LayoutEdit]] = None,
                      structure_edits: Optional[List[Dict[str, Any]]] = None,
                      slide_edits: Optional[List[Dict[str, Any]]] = None) -> Dict[str, Any]:
    """Publish sparse text edits and/or notes once, then finish the task.

    Use the inspected source_sha256. text_edits: [{id,expected_text,text}],
    or [{page,expected_text,text}] when the original text uniquely matches one
    editable text slot on that page. Never guess IDs; ambiguous text is rejected.
    speaker_notes: [{page,text}] with 1-based pages. Set require_all_notes=true
    for every-page speeches. Preserve all unspecified text, formatting and notes.
    For font edits set target_font: omit pages/slot_ids for all slides, pages=[1]
    for page one, or exact inspected slot_ids for selected text. text_scope can
    be all/titles/body (titles matches native title placeholders; use slot_ids
    for custom text-box titles). Keep font size, weight and content unchanged.
    Missing allowlisted open fonts download by default as part of replacement.
    Set allow_font_download=false when the user disables downloads.
    font_filename imports a user-uploaded TTF/OTF before changing fonts. Font
    resources are embedded in the resulting PPTX; failure must not regenerate.
    style_edits applies differently scoped text formatting in ONE revision, e.g.
    [{pages:[1],text_scope:'titles',font_size_pt:28,bold:true},
     {slot_ids:['4:3'],italic:true,underline:false,text_color:'#CC0000'}].
    Each operation may also set target_font and allow_download. Omit a property
    to preserve it; false explicitly cancels bold/italic/underline. PPTX sizes
    are points (pt), never pixels. Inspect exact slots for custom titles/parts.
    Do not regenerate text or resize boxes to satisfy a formatting-only request.
    chart_edits: [{page, chart_index, palette}] recolors only an inspected chart.
    palette is blue/teal/orange/purple or a list of distinct #RRGGBB colors.
    It preserves chart values, workbook, labels, positions and other pages.
    layout_edits: [{page,shape_id,expected_box,box}] moves/resizes only inspected
    shapes; boxes are [x,y,width,height] in inches. Copy expected_box from layout.
    Use this for local layout changes instead of rebuilding the deck. Top-level
    groups move/resize as a unit. Content and all unmentioned shapes are retained.
    structure_edits is an ordered batch, published atomically. Every op has page.
    Existing targets use inspected shape_id or shape_ids (batch). Supported ops:
    add_text(box,text,font_size_pt?), add_list(box,values,ordered?,font_size_pt?),
    add_table(box,rows,font_size_pt?) create editable native objects. box uses inches,
    rows is a rectangular list of lists of strings. values is a list of strings.
    delete_shape; duplicate_shape(box); bring_to_front; send_to_back;
    resize(dw,dh) changes width/height by inches, move(dx,dy) offsets coordinates;
    align(shape_ids,edge=left|right|top|bottom|center|middle),
    distribute(shape_ids,axis=horizontal|vertical) needs at least three shapes.
    set_list(values,ordered?), list_insert_item(index,text), list_set_item(index,text),
    list_delete_item(index); table_set_cell(row,column,text),
    table_insert_row(index,values), table_delete_row(index),
    table_insert_column(index,values), table_delete_column(index).
    All row/column/item indices are 1-based in the sequentially edited state;
    insertion index length+1 appends. Delete several indices from largest first.
    Tables retain their box; insertion redistributes space and preserves cell styles.
    Merged tables reject structural operations; deleting the last row/column/item
    requires explicit delete_shape. No chart/image regeneration. Inspect all target
    pages before publishing one batch. Example: [{op:'resize',page:1,shape_id:4,dw:1},
    {op:'table_insert_row',page:2,shape_id:6,index:3,values:['A','B']}].
    """
    session = _session()
    ctx = require_context()
    if ctx.local_artifacts(['pptx_edit_receipt']):
        raise ToolExecutionError('This task already published its edit; do not publish twice')
    result = tools.edit_presentation(
        'native_pptx', 'edit_content', source_sha256=source_sha256,
        text_edits=text_edits, speaker_notes=speaker_notes,
        require_all_notes=require_all_notes, workflow_session_id=session,
        target_font=target_font, pages=pages, slot_ids=slot_ids,
        text_scope=text_scope, allow_font_download=allow_font_download,
        font_filename=font_filename,
        style_edits=style_edits,
        chart_edits=chart_edits,
        layout_edits=layout_edits,
        structure_edits=structure_edits,
        slide_edits=slide_edits,
    )
    if result.get('status') != 'ok' or not result.get('workflow_artifact'):
        raise ToolExecutionError('PPTX publication did not return a successful artifact revision')
    # This receipt satisfies the SubAgent completion contract. The file itself
    # remains authoritative in the Workflow slot; never create a parallel deck.
    result = artifact_output(result)
    value = {'data': result['workflow_artifact']}
    seq = ctx.next_artifact_seq('pptx_edit_receipt')
    ctx.record_local_artifact('pptx_edit_receipt', 'json', value, seq)
    ctx.emit({'type': 'artifact', 'slot': 'pptx_edit_receipt',
              'content_type': 'json', 'value': value, 'seq': seq})
    return result


def edit_tools():
    return [inspect_current_pptx, read_pptx_edit_material, publish_pptx_edit]


def runtime_extension():
    """Keep this editor's execution policy alongside its restricted tools."""
    from .extensions import RuntimeExtension

    return RuntimeExtension(
        tools=edit_tools,
        output_instruction=(
            'publish_pptx_edit publishes the Workflow file revision and automatically '
            'records the required pptx_edit_receipt. Inspect first, then publish once. '
            'Do not call save_artifacts or produce a replacement file in chat. '
            'Without a successful publication receipt the task cannot complete.'
        ),
        publisher_owned_outputs=True,
        inherit_skills=False,
        include_reasoning=False,
        tool_failure_limits={tool.__name__: 2 for tool in edit_tools()},
        tool_call_limits={'read_pptx_edit_material': 4, 'publish_pptx_edit': 3},
        on_tool_results=enforce_failure_budget,
    )
