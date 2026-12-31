from __future__ import annotations

import hashlib
import json
import os
import tempfile
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Annotated, Any, Dict, List, Literal, Optional, Union
from urllib.parse import urlparse

from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools import fc_register
from pydantic import Field, TypeAdapter, WithJsonSchema
from lazymind.chat.engine.tools.artifact_output import artifact_output
from lazymind.chat.engine.tools.host_file_resolution import FileResolution, validate_storage_id, copy_artifact_input
from typing_extensions import NotRequired, TypedDict
from lazymind.chat.engine.attachment_reader import (
    is_chat_attachment_file,
    is_chat_image_file,
    is_chat_spreadsheet_file,
    is_chat_text_file,
    parse_attachment_content,
)
from lazymind.chat.engine.tools.file_resources.attachment_edit import (
    AttachmentEditDraft,
)
from lazymind.chat.engine.tools.file_resources.presentation_edit import (
    available_font_families,
    inspect_pptx,
    normalize_color_map,
    rewrite_pptx,
)

from lazymind.chat.service.utils.static_file_url import (
    local_path_from_static_file_url,
    resolve_local_image_path,
)

from .context import get_context, require_context, LARGE_ARTIFACT_THRESHOLD
from lazymind.chat.workflow.input_consistency import input_conflict_failure

# Valid artifact content types.
_CONTENT_TYPES = {'text', 'json', 'image', 'file', 'file_list'}

UPLOAD_MARKER = '/var/lib/lazymind/uploads/'
SUBAGENT_MARKER = '/data/subagent/'


class ArtifactSaveItem(TypedDict):
    """One save_artifacts entry exposed as a structured model-facing schema."""

    key: str
    value: Any
    content_type: NotRequired[Literal['text', 'json', 'image', 'file', 'file_list']]
    source_tool: NotRequired[str]
    sort_order: NotRequired[int]
    caption: NotRequired[str]

    @classmethod
    def __get_pydantic_core_schema__(cls, source, handler):
        # Keep the item inline: some compatible model APIs cannot resolve $defs.
        schema = handler(source)
        schema.pop('ref', None)
        return schema


# Kimi Coding rejects the generated local $ref for array items. Inline the
# model-facing schema while retaining TypedDict validation at execution time.
_ArtifactSaveInput = Annotated[
    ArtifactSaveItem,
    WithJsonSchema({**TypeAdapter(ArtifactSaveItem).json_schema(), 'additionalProperties': False}),
]


def _materialize_local_path(path: str) -> str:
    """Resolve Docker-canonical upload paths onto the real LAZYMIND_UPLOAD_ROOT.

    Docker stores/returns ``/var/lib/lazymind/uploads/...``. Local runtime keeps
    the same relative layout under ``~/.local/share/LazyMind/data/core/uploads``.
    Remap before exists checks, signing, and vision tools so local works without
    a ``/var/lib/lazymind/uploads`` mount.
    """
    raw = str(path or '').strip()
    if not raw:
        return raw
    if raw.lower().startswith(('http://', 'https://')):
        return raw
    if os.path.isabs(raw) and not raw.startswith(('/static-files/', '/var/lib/lazymind/uploads/')):
        return os.path.realpath(raw)
    resolved = resolve_local_image_path(raw) or local_path_from_static_file_url(raw)
    if resolved and (resolved == raw or os.path.exists(resolved) or not os.path.exists(raw)):
        return resolved
    return raw


def _sign_static_file_url(path: str) -> Optional[str]:
    """Ask Go core to sign a local upload path. Returns None on any failure."""
    raw = str(path or '').strip()
    if not raw or raw.lower().startswith(('http://', 'https://')):
        return None
    if raw.startswith('/static-files/'):
        return raw
    try:
        import httpx
        from lazymind.config import config as _cfg
        core_url = str(_cfg['core_api_url']).rstrip('/')
        resp = httpx.post(
            f'{core_url}/static-files:sign',
            json={'paths': [raw]},
            timeout=3.0,
        )
        if resp.status_code != 200:
            return None
        payload = resp.json()
        data = payload.get('data') if isinstance(payload.get('data'), dict) else payload
        urls = (data or {}).get('urls') or {}
        signed = urls.get(raw)
        return str(signed).strip() if signed else None
    except Exception:
        return None


def _is_valid_image_ref(path: str) -> bool:
    """Return True when *path* looks like a real image URL or filesystem reference."""
    p = (path or '').strip()
    if not p:
        return False
    if p.startswith(('http://', 'https://', '/static-files/', '/api/core/static-files/', 'data:image/')):
        return True
    if p.startswith('/data/subagent/') or SUBAGENT_MARKER in p:
        return True
    if p.startswith(UPLOAD_MARKER) or p.startswith('/var/lib/lazymind/uploads/'):
        return True
    if os.path.isabs(p) and os.path.isfile(p):
        return True
    return False


def _build_artifact_value(value: Any, content_type: str):
    """Build the artifact value dict and return (value_dict, actual_content_type).

    actual_content_type is 'file' when the content is offloaded to the workspace
    filesystem (large text/json), so the DB content_type column correctly reflects
    the storage form.  The value dict then carries {"type": "<original_type>", "path": ...}
    so readers can recover the true render type via value["type"].
    """
    ctx = require_context()
    if content_type == 'text':
        from lazymind.document_tools.artifacts import normalize_generated_markdown

        if isinstance(value, dict) and 'text' in value:
            value = value['text']
        text = normalize_generated_markdown(str(value))
        if len(text.encode('utf-8', errors='replace')) > LARGE_ARTIFACT_THRESHOLD:
            abs_path = ctx.write_large_content(text, hint='artifact_text')
            return {'type': 'text', 'path': abs_path, 'size': os.path.getsize(abs_path)}, 'file'
        return {'text': text}, 'text'
    if content_type == 'json':
        if isinstance(value, str):
            try:
                value = json.loads(value)
            except ValueError:
                pass
        serialized = json.dumps(value, ensure_ascii=False, default=str)
        if len(serialized.encode('utf-8', errors='replace')) > LARGE_ARTIFACT_THRESHOLD:
            abs_path = ctx.write_large_content(serialized, hint='artifact_json')
            return {'type': 'json', 'path': abs_path, 'size': os.path.getsize(abs_path)}, 'file'
        return {'data': value}, 'json'
    if content_type == 'image':
        image_metadata: Dict[str, Any] = {}
        if isinstance(value, dict):
            image_metadata = value
            src = str(
                value.get('path') or value.get('image_url') or value.get('url') or ''
            ).strip()
        else:
            src = str(value).strip()

        def image_value(path: str) -> Dict[str, Any]:
            built = {'path': path}
            embedded_caption = image_metadata.get('caption')
            if embedded_caption is not None:
                built['caption'] = str(embedded_caption)
            return built

        if src.startswith('/static-files/'):
            return image_value(src), 'image'
        if not src.lower().startswith(('http://', 'https://')):
            src = _materialize_local_path(src)
        if not _is_valid_image_ref(src):
            raise ToolExecutionError(
                f'Invalid image reference {src!r}: expected http(s) URL, /static-files/ path, '
                'or an existing absolute file path — placeholder text is not allowed.'
            )
        # '/static-files/...' (possibly with query) is a signed URL path, not a local
        # filesystem path. Keep it as URL text instead of copying from disk.
        if src.startswith('/static-files/'):
            return image_value(src), 'image'
        if os.path.isabs(src):
            # Copy into workspace; keep absolute path so Go core can sign a URL for it.
            dst_rel = copy_artifact_input(src, ctx.workspace_path)
            dst_abs = os.path.join(ctx.workspace_path, dst_rel)
            return image_value(dst_abs), 'image'
        return image_value(src), 'image'
    if content_type == 'file':
        # Models commonly reuse the normalized artifact shape returned by read tools.
        # Accept that shape as well as the documented plain path so a batch save does
        # not write earlier text outputs and then fail on ``{"path": ...}``.
        if isinstance(value, dict):
            source = str(value.get('path') or '').strip()
        else:
            source = str(value).strip()
        if not source:
            raise ToolExecutionError('File artifact path must not be empty.')
        if os.path.isabs(source):
            source = os.path.realpath(source)
            if not os.path.isfile(source):
                raise ToolExecutionError(f'File artifact does not exist: {source}')
            rel = copy_artifact_input(source, ctx.workspace_path)
            full = os.path.realpath(os.path.join(ctx.workspace_path, rel))
        else:
            full = os.path.realpath(os.path.join(ctx.workspace_path, source))
            workspace = os.path.realpath(ctx.workspace_path)
            if os.path.commonpath([workspace, full]) != workspace:
                raise ToolExecutionError(
                    'Relative file artifact path must stay inside the task workspace.'
                )
            if not os.path.isfile(full):
                raise ToolExecutionError(f'File artifact does not exist in task workspace: {source}')
        size = os.path.getsize(full)
        return {'filename': os.path.basename(full), 'path': full, 'size': size}, 'file'
    if content_type == 'file_list':
        items = value if isinstance(value, list) else [value]
        paths: List[str] = []
        for item in items:
            p = str(item).strip()
            if not p:
                continue
            if os.path.isabs(p):
                source = os.path.realpath(p)
                if not os.path.isfile(source):
                    raise ToolExecutionError(f'File-list artifact does not exist: {source}')
                rel = copy_artifact_input(source, ctx.workspace_path)
                paths.append(os.path.realpath(os.path.join(ctx.workspace_path, rel)))
                continue
            resolved = os.path.realpath(os.path.join(ctx.workspace_path, p))
            workspace = os.path.realpath(ctx.workspace_path)
            if os.path.commonpath([workspace, resolved]) != workspace:
                raise ToolExecutionError(
                    'Relative file-list artifact path must stay inside the task workspace.'
                )
            if not os.path.isfile(resolved):
                raise ToolExecutionError(f'File-list artifact does not exist in task workspace: {p}')
            paths.append(resolved)
        if not paths:
            raise ToolExecutionError(
                'File-list artifact must contain at least one existing file.'
            )
        return {'paths': paths}, 'file_list'
    return {'text': str(value)}, 'text'


def _validate_declared_artifact_type(
    ctx: Any,
    key: str,
    content_type: str,
) -> Optional[str]:
    declared = (ctx.params or {}).get('output_slot_types') or {}
    declared_type = (
        str(declared.get(key) or '').strip().lower()
        if isinstance(declared, dict) else ''
    )
    actual_type = str(content_type or '').strip().lower()
    if not declared_type:
        return None
    allowed_types = {'file', 'file_list'} if declared_type == 'file' else {declared_type}
    if actual_type not in allowed_types:
        allowed = ' or '.join(f'content_type="{value}"' for value in sorted(allowed_types))
        suffix = (
            ' Save the exact path returned by the producing tool instead of copying '
            'its contents.' if declared_type == 'file' else ''
        )
        return (
            f'Artifact {key!r} is declared as a {declared_type} slot and must be saved '
            f'with {allowed}.{suffix}'
        )
    return None


def _readable_artifact_file(ctx: Any, raw_path: Any) -> bool:
    """Validate a local or managed artifact reference without opening arbitrary host paths."""
    raw = str(raw_path or '').strip()
    if not raw:
        return False
    managed = raw.startswith(('/static-files/', '/api/core/static-files/', UPLOAD_MARKER))
    path = _materialize_local_path(raw)
    if path.lower().startswith(('http://', 'https://')):
        return False
    if not os.path.isabs(path):
        if not ctx.workspace_path:
            return False
        path = os.path.join(ctx.workspace_path, path)
    path = os.path.realpath(path)
    if not managed:
        workspace = os.path.realpath(ctx.workspace_path) if ctx.workspace_path else ''
        try:
            if not workspace or os.path.commonpath([workspace, path]) != workspace:
                return False
        except ValueError:
            return False
    try:
        if not os.path.isfile(path):
            return False
        with open(path, 'rb') as handle:
            handle.read(1)
        return True
    except OSError:
        return False


def _remote_artifact_reference(artifact: Dict[str, Any], raw_path: Any) -> bool:
    raw = str(raw_path or '').strip()
    parsed = urlparse(raw)
    if parsed.scheme not in {'http', 'https'} or not parsed.netloc:
        return False
    # Image artifacts are intentionally allowed to remain remote. File blobs need
    # an immutable Artifact V2 identity before a URL is accepted as delivery evidence.
    return (
        str(artifact.get('content_type') or '').lower() == 'image'
        or bool(artifact.get('v2_revision_id') or artifact.get('v2_artifact_id'))
    )


def artifact_is_deliverable(ctx: Any, artifact: Dict[str, Any]) -> bool:
    """Return whether an artifact still satisfies its type and backing-resource contract."""
    if not isinstance(artifact, dict):
        return False
    key = str(artifact.get('slot') or '')
    content_type = str(artifact.get('content_type') or '').strip().lower()
    value = artifact.get('value')
    if isinstance(value, str):
        try:
            parsed = json.loads(value)
            value = parsed if isinstance(parsed, dict) else {}
        except ValueError:
            value = {}
    if not isinstance(value, dict):
        return False

    original_type = str(value.get('type') or '').strip().lower()
    contract_type = original_type if content_type == 'file' and original_type in {'text', 'json'} else content_type
    if not key or _validate_declared_artifact_type(ctx, key, contract_type):
        return False
    if content_type == 'text':
        return isinstance(value.get('text'), str)
    if content_type == 'json':
        return 'data' in value
    if content_type == 'file_list':
        paths = value.get('paths')
        return bool(paths) and isinstance(paths, list) and all(
            _readable_artifact_file(ctx, path)
            or _remote_artifact_reference(artifact, path)
            for path in paths
        )
    if content_type in {'file', 'image'}:
        path = value.get('path') or value.get('image_url') or value.get('url')
        return (
            _readable_artifact_file(ctx, path)
            or _remote_artifact_reference(artifact, value.get('url') or path)
        )
    return False


@dataclass
class _PreparedArtifact:
    key: str
    original_type: str
    content_type: str
    value: Dict[str, Any]
    warning: Optional[str] = None


def _save_artifact(key: str, value: Any, content_type: str = 'text',
                   source_tool: Optional[str] = None,
                   sort_order: Optional[int] = None,
                   caption: Optional[str] = None,
                   *, internal_publish: bool = False,
                   publisher_list_index: Optional[int] = None) -> Dict[str, Any]:
    """Save one output artifact produced by this SubAgent.

    File-type values must be local absolute paths; the framework copies them into the
    workspace and stores a normalized absolute path. The same key may be saved multiple times
    (each call appends a row with an incremented seq), which is how variable-count outputs
    such as per-image generation are streamed to the frontend.

    ## sort_order: append vs. overwrite

    For list-cardinality slots (e.g. a list of reference images):

    - **Omit sort_order** (or pass None): append a brand-new item at the end of the list.
      Use this for normal full runs or when adding new content.

    - **Pass sort_order=N** (1-based display position): overwrite the item currently
      shown at position N in the UI. The existing item is replaced; nothing else changes.
      Use this whenever the user's instruction targets a specific item, for example:
        - "重新收集第二张图" → sort_order=2
        - "替换第三张参考图" → sort_order=3
        - "第一张和第三张都重新生成" → save two entries with sort_order=1 and sort_order=3
      Do NOT pass list_index directly — always use sort_order (1-based visual position).

    For single-cardinality slots the sort_order parameter is ignored (single slots
    always overwrite the one existing value).

    ## IMPORTANT: obey the user's stated intent
    If the objective or runtime_instruction says "overwrite item N", "replace the Nth",
    or similar, you MUST pass sort_order=N. Omitting sort_order in that case appends
    a new item and leaves the original untouched, which is wrong.

    Args:
        key (str): Artifact key. Must be one of the declared output_slots.
        value (Any): The artifact value. For text: a string. For json: a dict/list.
            For image: a path/URL string or an object containing path/image_url/url and
            optional caption. For file: a local absolute path. For file_list: a list of
            absolute paths.
        content_type (str): One of text, json, image, file, file_list. Default text.
        source_tool (str): Optional name of the tool that produced this artifact,
            e.g. 'web_search', 'wikipedia', 'image_generation'. Used for display only.
        sort_order (int): Optional. 1-based display position within a list slot.
            **1 = first item, 2 = second item, etc.**
            Omit (or pass None) to append; pass N to overwrite position N.
            If N is out of range, the artifact is appended and a warning is returned.
            See the sort_order section above for full guidance.
        caption (str): Optional human-readable description for image/file artifacts.
            Stored in sub_agent_artifacts.caption and used in artifact_summary.

    Returns:
        A confirmation that the artifact was saved.
    """
    return _publish_artifact(_prepare_artifact(
        key, value, content_type, source_tool, sort_order, caption,
        internal_publish=internal_publish, publisher_list_index=publisher_list_index,
    ))


def _prepare_artifact(key: str, value: Any, content_type: str = 'text',
                      source_tool: Optional[str] = None,
                      sort_order: Optional[int] = None,
                      caption: Optional[str] = None,
                      *, internal_publish: bool = False,
                      publisher_list_index: Optional[int] = None,
                      slot_orders: Optional[Dict[str, List[int]]] = None) -> _PreparedArtifact:
    """Validate and materialize an artifact without allocating a revision or emitting it."""
    from lazymind.chat.engine.agent_runtime.telemetry import writer_stage_timing

    with writer_stage_timing('artifact_prepare', slot=key):
        ctx = require_context()
        conflict = input_conflict_failure(ctx)
        if conflict:
            raise ToolExecutionError(conflict)
        try:
            validate_storage_id(key)
            ctx.draft_path(key)
        except ValueError as exc:
            raise ToolExecutionError('ARTIFACT_ARGUMENT_INVALID: ' + str(exc)) from exc
        if not internal_publish:
            _validate_generic_artifact_write(ctx, key)
        if (ctx.agent_type == 'workflow_step' or ctx.output_slots) and key not in ctx.output_slots:
            raise ToolExecutionError(
                f'ARTIFACT_ARGUMENT_INVALID: Artifact key {key!r} is not declared for this step. '
                f'Allowed keys: {", ".join(ctx.output_slots)}',
            )
        if content_type not in _CONTENT_TYPES:
            raise ToolExecutionError(
                f'ARTIFACT_ARGUMENT_INVALID: Unsupported content_type {content_type!r}; '
                f'choose from {sorted(_CONTENT_TYPES)}.'
            )
        ct = content_type
        contract_error = _validate_declared_artifact_type(ctx, key, ct)
        if contract_error:
            raise ToolExecutionError('ARTIFACT_ARGUMENT_INVALID: ' + contract_error)
        built, actual_ct = _build_artifact_value(value, ct)
        if source_tool:
            built['_source_tool'] = str(source_tool)
        # A package publisher may already have resolved the durable list index from
        # one consistent order snapshot. This avoids races when it emits several
        # ordered artifacts in one tool call before Core has processed the earlier
        # events. Model-facing callers must continue to use sort_order.
        if publisher_list_index is not None:
            if not internal_publish:
                raise ToolExecutionError(
                    'publisher_list_index is reserved for package publisher tools.',
                )
            if int(publisher_list_index) < 0:
                raise ToolExecutionError('publisher_list_index must be >= 0.')
            built['list_index'] = int(publisher_list_index)

        # Translate sort_order → list_index via Go core API.
        out_of_range_warning: Optional[str] = None
        if sort_order is not None and publisher_list_index is None:
            list_index, resolve_err = _resolve_list_index_from_sort_order(key, sort_order, slot_orders)
            if list_index is not None:
                built['list_index'] = list_index
            elif resolve_err:
                out_of_range_warning = resolve_err
        if caption is not None:
            built['caption'] = str(caption)
        return _PreparedArtifact(key, ct, actual_ct, built, out_of_range_warning)


def _publish_artifact(artifact: _PreparedArtifact, *, replay_seq: Optional[int] = None) -> Dict[str, Any]:
    from lazymind.chat.engine.agent_runtime.telemetry import writer_stage_timing

    with writer_stage_timing('artifact_publish', slot=artifact.key):
        ctx = require_context()
        key, ct, actual_ct, built = artifact.key, artifact.original_type, artifact.content_type, artifact.value
        # Private checkpoint publishers replay the original event identity. Core deduplicates
        # (attempt, slot, seq); a fresh seq would create another revision after a lost ack.
        seq = ctx.next_artifact_seq(key) if replay_seq is None else replay_seq
        if seq < 1:
            raise ValueError('Artifact replay sequence must be positive.')
        if replay_seq is not None:
            ctx._artifact_counts[key] = max(ctx._artifact_counts.get(key, 0), seq)
        ctx.emit({
            'type': 'artifact',
            'slot': key,
            'content_type': actual_ct,
            'seq': seq,
            'value': built,
        })
        if not any(item['seq'] == seq for item in ctx.local_artifacts(keys=[key])):
            ctx.record_local_artifact(key, actual_ct, built, seq)
        # Write draft so patch_artifact can operate on the latest committed content.
        # list_index is embedded in built when sort_order resolved successfully.
        _write_artifact_draft(ctx, key, ct, actual_ct, built, built.get('list_index'))
        msg = f"Artifact '{key}' saved."
        if artifact.warning:
            msg += f' WARNING: {artifact.warning}'
        ack: Dict[str, Any] = {'status': 'ok', 'key': key, 'message': msg}
        draft_path = ctx.draft_path(key)
        if os.path.isfile(draft_path):
            ack['path'] = draft_path
        elif isinstance(built, dict) and built.get('path'):
            ack['path'] = built['path']
        _record_artifact_coord(key, path=str(ack.get('path') or ''), revision=str(seq))
        return ack


def resolve_artifact_files(arguments: dict) -> object:
    """Resolve the complete batch before saving its first artifact."""
    from copy import deepcopy

    resolved = deepcopy(arguments)
    _validate_artifact_batch(resolved.get('artifacts'))
    from lazymind.chat.engine.tools.workspace_context import get_tool_resolution_context

    request = get_tool_resolution_context()
    workspace = request.managed_roots[0] if request and request.managed_roots else require_context().workspace_path
    if not workspace:
        raise ToolExecutionError('Artifact file resolution requires the captured task workspace.')
    files = FileResolution(default_root=workspace)
    for item in resolved.get('artifacts', []):
        validate_storage_id(item.get('key'))
        kind = item.get('content_type') or 'text'
        if kind not in _CONTENT_TYPES:
            raise ToolExecutionError(f'Unsupported artifact content type: {kind!r}.')
        if kind in {'text', 'json'}:
            continue
        values = item.get('value')
        values = values if kind == 'file_list' and isinstance(values, list) else [values]
        normalized = []
        for value in values:
            field = next((key for key in ('path', 'image_url', 'url')
                          if isinstance(value, dict) and value.get(key)), None)
            source = value.get(field) if field else value
            path = files.media(source) if kind == 'image' else files.local(source)
            if os.path.isabs(path):
                # Copies use fresh private subdirectories; declare their parent
                # without selecting or overwriting any existing basename target.
                files.local(workspace, 'write')
            normalized.append({**value, field: path} if field and kind != 'file_list' else path)
        item['value'] = normalized if kind == 'file_list' else normalized[0]
    return files.finish(resolved)


@fc_register(host_file='NONE')
def report_workflow_input_conflict(input_key: str, evidence: str, correction: str) -> Dict[str, Any]:
    """Reject a wrong upstream input instead of fixing only a downstream copy.

    input_key must be an upstream declared input of this step, not a read-only
    snapshot of this step's own prior output being revised. Cite original-source evidence
    and the required correction, including any assumption that must be clarified.
    This records a failed check, does not modify artifacts, and cannot be withdrawn
    within this attempt. Stop after reporting; the main agent owns producer repair.
    """
    ctx = require_context()
    if ctx.agent_type != 'workflow_step' or input_key not in ctx.input_slots:
        raise ToolExecutionError('Input conflict must name a declared input of this Workflow step.')
    prior_output = (ctx.params.get('remote_prior_outputs') or {}).get(input_key)
    if prior_output in ctx.output_slots:
        raise ToolExecutionError(
            f'{input_key!r} is this step\'s own earlier output, not an upstream input. '
            f'Revise its known defects into the declared output {prior_output!r} using the current '
            'bound inputs and runtime instructions. Keep the source snapshot read-only; '
            'do not delegate this step\'s repair to an upstream producer.',
        )
    if not evidence.strip() or not correction.strip() or len(evidence) + len(correction) > 6000:
        raise ToolExecutionError('Provide nonempty source evidence and correction, at most 6000 characters together.')
    binding = (ctx.params.get('remote_input_bindings') or {}).get(input_key)
    if not binding:
        raise ToolExecutionError('The input has no frozen binding; read the actual bound input before reporting.')
    report = {'input_key': input_key, 'binding': binding,
              'evidence': evidence.strip(), 'correction': correction.strip()}
    reports = ctx.params.setdefault('_reported_input_conflicts', [])
    if report not in reports:
        reports.append(report)
    return {'status': 'input_conflict', 'conflict': report,
            'next_action': 'Stop. The producing step must be corrected before this step can pass.'}


@fc_register(host_file=resolve_artifact_files)
def save_artifacts(artifacts: Annotated[List[_ArtifactSaveInput], Field(min_length=1, max_length=50)]) -> Dict[str, Any]:
    """Save one or more output artifacts in one tool call.

    Always pass a list, including when saving a single artifact. Every item MUST
    contain ``key`` and ``value``. The payload field is named ``value`` — never
    ``content`` or ``data``. Optional fields are content_type, source_tool,
    sort_order, and caption. Omitted content_type uses the declared Workflow slot
    type, or text for an ordinary task. Batch all ready outputs (up to 50 entries per call),
    including multiple items with the same key for a list slot. Keeping all writes
    in one model turn prevents a step with many outputs from exhausting the ReAct
    tool-turn budget.

    Correct example::

        {"artifacts": [{"key": "report", "value": "Final output", "content_type": "text"},
                       {"key": "summary", "value": {"ok": true}, "content_type": "json"}]}

    Markdown headings contain section names; the document editor supplies section numbers.
    """
    from lazymind.chat.engine.tools.workspace_context import get_tool_resolution_context

    request = get_tool_resolution_context()
    if request is not None:
        if not request.managed_roots or os.path.realpath(require_context().workspace_path) != request.managed_roots[0]:
            raise ToolExecutionError('The artifact task workspace changed after file authorization.')
    _validate_artifact_batch(artifacts)
    declared_types = require_context().params.get('output_slot_types') or {}
    if not isinstance(declared_types, dict):
        declared_types = {}
    slot_orders: Dict[str, List[int]] = {}
    # Complete validation/materialization before publishing any revision. A bad
    # later entry must not leave earlier entries saved and duplicated on retry.
    # Workspace copies may remain on failure; publication is not a DB transaction.
    prepared = [
        _prepare_artifact(
            key=str(item['key']),
            value=item['value'],
            content_type=str(item.get('content_type') or declared_types.get(str(item['key'])) or 'text'),
            source_tool=item.get('source_tool'),
            sort_order=item.get('sort_order'),
            caption=item.get('caption'),
            slot_orders=slot_orders,
        )
        for item in artifacts
    ]
    results = [_publish_artifact(artifact) for artifact in prepared]
    return {
        'status': 'ok',
        'saved_count': len(results),
        'results': results,
    }


def _validate_artifact_batch(artifacts: Any) -> None:
    if not isinstance(artifacts, list) or not artifacts:
        raise ToolExecutionError('ARTIFACT_ARGUMENT_INVALID: artifacts must be a non-empty list.')
    if len(artifacts) > 50:
        raise ToolExecutionError('ARTIFACT_ARGUMENT_INVALID: At most 50 artifacts may be saved at once.')

    for index, item in enumerate(artifacts):
        if not isinstance(item, dict):
            raise ToolExecutionError(f'ARTIFACT_ARGUMENT_INVALID: artifacts[{index}] must be an object.')
        if 'key' not in item or 'value' not in item:
            if 'key' in item and 'content' in item and 'value' not in item:
                raise ToolExecutionError(
                    f'ARTIFACT_ARGUMENT_INVALID: artifacts[{index}] uses content, '
                    'but the payload field must be named value. '
                    'Use: {"artifacts":[{"key":"<output key>","value":"<actual content>"}]}',
                )
            raise ToolExecutionError(
                f'ARTIFACT_ARGUMENT_INVALID: artifacts[{index}] requires key and value. '
                'Use: {"artifacts":[{"key":"<output key>","value":"<actual content>"}]}',
            )


def _write_artifact_draft(
    ctx: Any, key: str, original_type: str, actual_ct: str,
    built: Dict[str, Any], list_index: Optional[int],
) -> None:
    """Persist the just-saved artifact content as a draft file for future patch_artifact calls.

    Only text and json artifacts are drafted (images/files are not patchable).
    For large artifacts the content lives in a workspace file; we read it back
    and write it to the draft directory so patches operate on plain text.
    """
    if original_type not in ('text', 'json'):
        return
    try:
        if actual_ct == 'file':
            # Large artifact: content stored in workspace/large/*.txt
            rel_path = built.get('path', '')
            if not rel_path:
                return
            abs_path = os.path.join(ctx.workspace_path, rel_path)
            if not os.path.exists(abs_path):
                return
            with open(abs_path, 'r', encoding='utf-8') as fh:
                content = fh.read()
        elif original_type == 'text':
            content = built.get('text', '')
        else:  # json, DB-inline
            content = json.dumps(built.get('data', ''), ensure_ascii=False)
        ctx.write_draft(key, original_type, content, list_index, pending_commit=False)
    except Exception:
        pass  # draft write failure is non-fatal


def _resolve_list_index_from_sort_order(
    slot: str, sort_order: int, slot_orders: Optional[Dict[str, List[int]]] = None,
) -> tuple[Optional[int], Optional[str]]:
    """Translate sort_order → list_index for a list-slot artifact.

    Returns (list_index, None) on success, or (None, error_message) when sort_order
    is out of range. Returns (None, None) for confirmed empty/non-list slots.
    Lookup failures raise before publication rather than turning an overwrite into an append.
    """
    try:
        import lazyllm
        cfg = {}
        try:
            cfg = lazyllm.globals.get('agentic_config') or {}
        except Exception:
            pass
        session_id: str = cfg.get('workflow_session_id', '')
        if not session_id:
            return None, None
        if slot_orders is not None and slot in slot_orders:
            order = slot_orders[slot]
        else:
            order_response = _workflow_client().get_slot_order(session_id, slot).result
            if not isinstance(order_response, dict) or 'order_list' not in order_response:
                raise ValueError('Missing order_list in Workflow response')
            raw_order = order_response['order_list']
            if raw_order is not None and not isinstance(raw_order, list):
                raise ValueError('Invalid order_list in Workflow response')
            order = [int(value) for value in (raw_order or [])]
            if slot_orders is not None:
                slot_orders[slot] = order
        if not order:
            # No durable list order means this is either a single-cardinality
            # slot or the first append into an empty list.
            return None, None
        n = len(order)
        if sort_order < 1:
            return None, (
                f'sort_order must be >= 1 (sort_order is 1-based, where 1 is the first item). '
                f'Received sort_order={sort_order}. Artifact appended as a new item instead.'
            )
        if sort_order > n:
            return None, (
                f'sort_order={sort_order} is out of range — the list currently has {n} item(s) '
                f'(valid range: 1–{n}). Artifact appended as a new item instead. '
                f'If you intended to overwrite, use a sort_order between 1 and {n}.'
            )
        return order[sort_order - 1], None
    except Exception as exc:
        raise ToolExecutionError(
            f'Cannot resolve sort_order for {slot!r}: Workflow list order is unavailable. '
            'Retry after the lookup succeeds; no append fallback was used.',
        ) from exc


def get_artifact(key: str, sort_order: Optional[int] = None, task_ref: Optional[str] = None,
                 start_line: Optional[int] = None, end_line: Optional[int] = None) -> Dict[str, Any]:
    """Locate a saved artifact, or read its content directly with a line range.

    For content in one call use get_artifact(key="material_summary", start_line=1,
    end_line=200). Passing only key returns a locator, not an empty body. Use the
    exact slot key from the artifact inventory, never a filename or {{placeholder}}.
    For an existence check the locator or saved record is sufficient; do not read
    the body. Only request line ranges when the task actually needs the content.
    A failed lookup/read is not proof that the upstream artifact is empty; report
    the key and actual error to the caller.

    Args:
        key (str): Exact artifact slot, e.g. material_summary or deck_outline.
        sort_order (int): Optional. 1-based display position within a list slot.
            For workflow sessions: resolves via workflow_slot_order → fetches that specific
            selected revision (human or AI).
            For ordinary SubAgents: treated as seq, returns the artifact at that position.
            When omitted, returns all artifacts for this key (or the latest for single slots).
        task_ref (str): Optional task reference (title / "the Nth" / type name). When omitted,
            reads the latest artifact with this key from the current task.
        start_line (int): Optional. 1-based line number to start reading from (inclusive).
            When specified together with end_line, returns only the selected line range.
            The response also includes total_lines for the full content.
        end_line (int): Optional. 1-based line number to stop reading at (inclusive).
            When omitted but start_line is given, reads to the end of the file.

    Returns:
        Without start_line/end_line: a locator (key/revision/path/hash/total_lines).
        Read the body with get_artifact(key, start_line=1, end_line=200).
        Internal draft paths are not document attachments for read_file_resource.
        With start_line/end_line: a line-range view with total_lines.
    """
    ctx = require_context()

    # Workflow session: resolve sort_order via DB lookup.
    try:
        import lazyllm
        cfg: Dict[str, Any] = {}
        try:
            cfg = lazyllm.globals.get('agentic_config') or {}
        except Exception:
            pass
        workflow_session_id: str = cfg.get('workflow_session_id', '')
    except Exception:
        workflow_session_id = ''

    if workflow_session_id:
        local = ctx.local_artifacts(keys=[key])
        bound = _bound_input_artifacts(ctx, key, sort_order) if not local else None
        if local:
            artifacts = local
            if sort_order is not None:
                artifacts = artifacts[sort_order - 1:sort_order] if sort_order > 0 else []
            result = {
                'status': 'ok', 'key': key, 'artifacts': artifacts,
            }
        elif bound is not None:
            if not bound:
                return {
                    'status': 'empty',
                    'message': f"No artifact found for key '{key}' at sort_order={sort_order}.",
                }
            result = {
                'status': 'ok', 'key': key, 'artifacts': bound,
            }
            return result
        else:
            result = _get_public_workflow_artifacts(key, workflow_session_id, sort_order)
    elif sort_order is not None:
        # Ordinary SubAgent: read from sub_agent_artifacts.
        rows = ctx.local_artifacts(keys=[key]) or ctx.db.load_artifacts(ctx.task_id, keys=[key])
        matched = [r for r in rows if r.get('seq') == sort_order]
        if matched:
            result = {'status': 'ok', 'key': key, 'artifacts': matched}
        else:
            return {
                'status': 'empty',
                'message': f"No artifact found for key '{key}' at sort_order={sort_order}.",
            }
    else:
        rows = ctx.local_artifacts(keys=[key]) or ctx.db.load_artifacts(ctx.task_id, keys=[key])
        if not rows:
            return {'status': 'empty', 'message': f"No artifact found for key '{key}'."}
        result = {'status': 'ok', 'key': key, 'artifacts': rows}

    # Apply draft overlay and line-range slicing.
    if start_line is not None or end_line is not None:
        sliced = _apply_line_range(ctx, key, result, start_line, end_line)
        _record_artifact_coord(
            key,
            path=str(sliced.get('path') or ''),
            revision=str(sliced.get('revision') or ''),
            range_text=f'{sliced.get("start_line")}-{sliced.get("end_line")}',
            total_lines=sliced.get('total_lines'),
        )
        return sliced
    return _materialize_artifact_locator(ctx, key, result)


def _record_artifact_coord(
    key: str,
    *,
    path: str = '',
    revision: str = '',
    range_text: str = '',
    total_lines: Any = None,
) -> None:
    try:
        import lazyllm
        cfg = lazyllm.globals.get('agentic_config')
    except Exception:
        return
    if not isinstance(cfg, dict):
        return
    coords = [item for item in (cfg.get('artifact_coords') or []) if isinstance(item, dict)]
    entry: Dict[str, Any] = {'key': key, 'path': path, 'revision': revision, 'range': range_text}
    if total_lines is not None:
        entry['total_lines'] = total_lines
    coords = [item for item in coords if str(item.get('key') or '') != key]
    coords.append(entry)
    cfg['artifact_coords'] = coords


def _materialize_artifact_locator(ctx: Any, key: str, result: Dict[str, Any]) -> Dict[str, Any]:
    """Keep artifact bodies on disk; return key/path/hash/range metadata only."""
    overlaid = _apply_draft_overlay(ctx, key, result)
    if str(overlaid.get('status') or '') != 'ok':
        return overlaid
    text, original_type = _resolve_artifact_text(ctx, key)
    path = ''
    digest = ''
    total_lines = 0
    if text is not None:
        if ctx.read_draft(key) is None:
            ctx.write_draft(key, original_type, text, pending_commit=False)
        path = ctx.draft_path(key)
        digest = hashlib.sha256(text.encode('utf-8', errors='replace')).hexdigest()
        total_lines = len(text.splitlines())
    artifacts: List[Dict[str, Any]] = []
    keep_value_keys = {'path', 'filename', 'url', 'type', 'size', 'caption'}
    for item in overlaid.get('artifacts') or []:
        if not isinstance(item, dict):
            continue
        cloned = dict(item)
        raw_value = cloned.get('value')
        value = dict(raw_value) if isinstance(raw_value, dict) else {}
        loc_value = {name: value[name] for name in keep_value_keys if name in value}
        if path and 'path' not in loc_value:
            loc_value['path'] = path
        cloned['value'] = loc_value
        artifacts.append(cloned)
        if not path:
            path = str(loc_value.get('path') or '')
    revision = ''
    if artifacts:
        last = artifacts[-1]
        revision = str(last.get('seq') or last.get('revision') or '')
    locator = {
        'status': 'ok',
        'key': key,
        'path': path,
        'hash': digest,
        'revision': revision,
        'total_lines': total_lines,
        'artifacts': artifacts,
        'message': (
            'Read the artifact body with get_artifact(key, start_line=1, end_line=200). '
            'Continue with further line ranges as needed. Internal draft paths are not '
            'document attachments for read_file_resource; '
            'do not copy the full draft into the model context.'
        ),
    }
    _record_artifact_coord(
        key, path=path, revision=revision, total_lines=total_lines,
    )
    return locator


def _bound_input_artifacts(ctx: Any, key: str, sort_order: Optional[int] = None) -> Optional[List[Dict[str, Any]]]:
    """Resolve only this attempt's explicit bindings, including its own checkpoint sources.

    None means unbound; an empty list is an authoritative empty binding. A tool
    reading an original output name can use its explicitly mapped prior revision
    without selecting stale session outputs or searching unrelated history.
    """
    params = ctx.params or {}
    inputs = params.get('remote_inputs') or {}
    prior = params.get('remote_prior_outputs') or {}
    source = key
    if key in prior and key not in inputs:
        raise ToolExecutionError(f'Frozen checkpoint input {key!r} is unavailable')
    if source not in inputs:
        aliases = [alias for alias, output in prior.items() if output == key]
        if len(aliases) > 1:
            raise ToolExecutionError(f'Ambiguous checkpoint input for {key!r}')
        if not aliases:
            return None
        source = aliases[0]
    if source not in inputs:
        raise ToolExecutionError(f'Frozen checkpoint input {source!r} is unavailable')
    values = inputs[source] if isinstance(inputs[source], list) else [inputs[source]]
    values = [value for value in values if value is not None and value != '']
    if sort_order is not None:
        values = values[sort_order - 1:sort_order] if sort_order > 0 else []
    material_type = str((params.get('remote_input_types') or {}).get(source) or '').lower()
    direct = source in set(params.get('remote_input_value_slots') or [])
    content_type = (material_type if material_type in {'json', 'image'} else 'text') if direct else 'file'
    artifacts = []
    for value in values:
        if content_type == 'json':
            body = {'data': value}
        elif content_type == 'image':
            body = dict(value) if isinstance(value, dict) else {'path': str(value)}
            body['path'] = str(body.get('path') or body.get('image_url') or body.get('url') or '')
        elif content_type == 'text':
            body = {'text': str(value)}
        else:
            body = {'path': str(value), 'filename': os.path.basename(str(value))}
            if material_type == 'json':
                body['type'] = 'json'
        artifacts.append({'slot': key, 'content_type': content_type, 'value': body})
    return artifacts


def _resolve_artifact_text(
    ctx: Any, key: str, sort_order: Optional[int] = None
) -> tuple[Optional[str], str]:
    """Return *(text_content, original_type)* for the currently authoritative version of *key*.

    Resolution priority:
    1. Draft file (reflects latest patch_artifact edits in this step).
    2. Exact frozen input or mapped checkpoint revision, superseded by this step's new output.
    3. Workflow session selected revision via load_slot_artifact_by_sort_order —
       this is the ONLY path that surfaces human-edited artifacts stored in
       workflow_human_artifacts; must be checked before sub_agent_artifacts.
    4. Local in-memory cache (same step, sub_agent_artifacts).
    5. DB sub_agent_artifacts (previous steps).

    Returns (None, 'text') when no content is found.
    """
    # 1. Draft takes priority.
    draft = ctx.read_draft(key)
    if draft is not None:
        return draft[0], draft[1]

    bound = _bound_input_artifacts(ctx, key, sort_order)
    if bound is not None:
        local = ctx.local_artifacts(keys=[key]) if key in ctx.output_slots else []
        if local:
            bound = local
            if sort_order is not None:
                bound = local[sort_order - 1:sort_order] if sort_order > 0 else []
        if not bound:
            return None, 'text'
        artifact = bound[-1] if local else bound[0]
        value = artifact.get('value') or {}
        content_type = 'json' if artifact.get('content_type') == 'json' or value.get('type') == 'json' else 'text'
        text = _extract_text_from_value(ctx, value, content_type)
        if text is None:
            raise ToolExecutionError(f'Bound artifact {key!r} has no readable text')
        return text, content_type

    # 2. Workflow session: use the full resolution chain that knows about human edits.
    try:
        import lazyllm
        cfg: Dict[str, Any] = {}
        try:
            cfg = lazyllm.globals.get('agentic_config') or {}
        except Exception:
            pass
        workflow_session_id: str = cfg.get('workflow_session_id', '')
    except Exception:
        workflow_session_id = ''

    if workflow_session_id:
        values = _public_workflow_artifacts(workflow_session_id, key)
        position = (sort_order or 1) - 1
        if 0 <= position < len(values):
            value = values[position].get('value') or {}
            content_type = str(values[position].get('content_type') or 'text')
            original_type = 'json' if content_type == 'json' else 'text'
            if content_type == 'file' and isinstance(value, dict):
                original_type = value.get('type', 'text')
            return _extract_text_from_value(ctx, value, original_type), original_type

    # 3. Local in-memory cache (same step).
    rows = ctx.local_artifacts(keys=[key])
    if not rows:
        # 4. DB sub_agent_artifacts.
        rows = ctx.db.load_artifacts(ctx.task_id, keys=[key])
    if not rows:
        return None, 'text'

    last_row = rows[-1]
    value = last_row.get('value') or {}
    ct = last_row.get('content_type', 'text')
    original_type = 'json' if ct == 'json' else 'text'
    if ct == 'file':
        original_type = value.get('type', 'text')
    text = _extract_text_from_value(ctx, value, original_type)
    return text, original_type


def _extract_text_from_value(ctx: Any, value: Dict[str, Any], original_type: str) -> Optional[str]:
    """Extract plain text from an artifact value dict (inline or file-stored)."""
    if 'text' in value:
        return value['text']
    if 'data' in value:
        return json.dumps(value['data'], ensure_ascii=False)
    # File-stored large artifact.
    rel_path = value.get('path', '')
    if rel_path and ctx.workspace_path:
        if is_chat_image_file(rel_path):
            return None
        abs_path = os.path.join(ctx.workspace_path, rel_path)
        if os.path.exists(abs_path):
            try:
                with open(abs_path, 'r', encoding='utf-8') as fh:
                    return fh.read()
            except (OSError, UnicodeDecodeError):
                pass
    return None


def _apply_draft_overlay(ctx: Any, key: str, result: Dict[str, Any]) -> Dict[str, Any]:
    """If a draft exists for *key*, replace the artifact text in *result* with draft content."""
    draft = ctx.read_draft(key)
    if draft is None:
        return result
    content, original_type = draft
    artifacts = result.get('artifacts') or []
    if not artifacts:
        return result
    # Replace content in the last artifact entry.
    last = dict(artifacts[-1])
    value = dict(last.get('value') or {})
    if original_type == 'json':
        try:
            value['data'] = json.loads(content)
        except Exception:
            value['text'] = content
    else:
        value['text'] = content
        value.pop('path', None)
        value.pop('size', None)
    last['value'] = value
    last['_from_draft'] = True
    new_artifacts = artifacts[:-1] + [last]
    return dict(result, artifacts=new_artifacts)


def _apply_line_range(
    ctx: Any, key: str, result: Dict[str, Any],
    start_line: Optional[int], end_line: Optional[int],
) -> Dict[str, Any]:
    """Slice the artifact text to the requested line range and return a compact response.

    Bypasses LARGE_TOOL_RESULT_THRESHOLD — callers request a small slice explicitly.
    Always returns total_lines so the model can plan subsequent reads.
    """
    text, _ = _resolve_artifact_text(ctx, key)
    if text is None:
        return result  # fall back to unsliced result if we can't read content

    lines = text.splitlines(keepends=True)
    total = len(lines)
    sl = max(1, start_line) if start_line is not None else 1
    el = min(total, end_line) if end_line is not None else total
    slice_content = ''.join(lines[sl - 1:el])
    locator_path = ''
    try:
        locator_path = ctx.draft_path(key)
    except Exception:
        locator_path = ''
    return {
        'status': 'ok',
        'key': key,
        'content': slice_content,
        'start_line': sl,
        'end_line': el,
        'total_lines': total,
        'path': locator_path,
        '_from_draft': ctx.read_draft(key) is not None,
    }


def _workflow_client() -> Any:
    import httpx
    import lazyllm
    from lazymind.config import config
    from lazymind.workflow_sdk import WorkflowClient
    ctx = get_context()
    if ctx is not None and ctx.agent_type == 'workflow_step' and ctx.emit:
        ctx.emit({'type': 'publication_read_barrier'})
    cfg = lazyllm.globals.get('agentic_config') or {}
    return WorkflowClient(
        str(config['core_api_url']).rstrip('/'), str(cfg.get('user_id') or ''),
        host='lazymind', transport=httpx,
        trace_context=lazyllm.get_trace_context,
    )


def _public_workflow_artifacts(session_id: str, key: str = '') -> List[Dict[str, Any]]:
    response = _workflow_client().list_artifacts(session_id).result
    artifacts = response.get('artifacts') if isinstance(response, dict) else []
    values = [dict(item) for item in artifacts if isinstance(item, dict)]
    if key:
        values = [item for item in values if item.get('slot') == key]
    return values


def _get_public_workflow_artifacts(
    key: str, session_id: str, sort_order: Optional[int],
) -> Dict[str, Any]:
    """Read Workflow Artifacts only through the public SDK."""
    artifacts = _public_workflow_artifacts(session_id, key)
    if sort_order is not None:
        artifacts = artifacts[sort_order - 1:sort_order] if sort_order > 0 else []
    if not artifacts:
        return {
            'status': 'empty',
            'message': f"No artifact found for key '{key}' in workflow session {session_id}.",
        }
    return artifact_output({'status': 'ok', 'key': key, 'artifacts': artifacts})


def _validate_generic_artifact_write(ctx, key: str) -> None:
    if key in ((ctx.params or {}).get('remote_prior_outputs') or {}):
        raise ToolExecutionError(f'Checkpoint input {key!r} is read-only; publish to the original output slot')
    policy = (ctx.params or {}).get('workflow_runtime') or {}
    owned = policy.get('publisher_owned_slots') or [] if isinstance(policy, dict) else []
    if key in {str(slot).strip() for slot in owned}:
        raise ToolExecutionError(
            f'Workflow slot {key!r} is publisher-owned. Use the package-declared '
            'publisher tool to apply and publish the correction; it preserves the '
            'existing list_index and revision. Generic saves and draft patches cannot publish this slot.',
        )


def patch_artifact(
    key: str,
    patch: Union[Dict[str, Any], List[Dict[str, Any]], str],
    patch_type: Literal['str_replace', 'json_merge', 'json_patch'] = 'str_replace',
    sort_order: Optional[int] = None,
) -> Dict[str, Any]:
    """Apply a local patch to a previously saved artifact without committing a new revision.

    Edits are written to a draft file in the workspace and automatically committed as a new
    revision when normal execution reaches the step boundary. Keep calling patch_artifact for
    additional targeted edits, or call discard_draft first to abandon all pending edits.

    Use patch_artifact for targeted edits (fix a paragraph, update a field). Use
    save_artifacts directly when rewriting the whole artifact from scratch.
    The current draft is loaded inside this tool. Do not call get_artifact to
    reconstruct old_str from the full body.

    To discard all uncommitted edits and revert to the last saved version, call
    discard_draft(key).

    Args:
        key (str): The artifact key to patch.
        patch (dict | list | str): Pass a native object or array. Legacy JSON strings
            are also accepted. The shape depends on patch_type:
            - str_replace: {"old_str": "exact original text", "new_str": "replacement"}
            - json_merge:  {"field": "new_value", "obsolete": null}  (RFC 7396; null = delete)
            - json_patch:  [{"op": "replace", "path": "/items/0/status", "value": "done"}] (RFC 6902)
        patch_type (str): One of str_replace (default), json_merge, json_patch.
        sort_order (int): 1-based display position for list-cardinality slots.
            Required when the slot has list cardinality; omit for single-cardinality slots.

    Returns:
        Confirmation of success, or an error with instructions for recovery.
    """
    ctx = require_context()
    _validate_generic_artifact_write(ctx, key)

    decoded_patch, decode_error = _decode_patch_payload(patch)
    if decode_error:
        raise ToolExecutionError(f'ARTIFACT_ARGUMENT_INVALID: patch: {decode_error}')
    _validate_patch_payload(decoded_patch, patch_type)

    # Resolve list_index from sort_order when provided.
    list_index: Optional[int] = None
    if sort_order is not None:
        list_index, resolve_err = _resolve_list_index_from_sort_order(key, sort_order)
        if resolve_err:
            raise ToolExecutionError(f'Invalid sort_order: {resolve_err}')

    # Load draft or initialize from latest committed content.
    draft_result = ctx.read_draft(key, list_index)
    if draft_result is None:
        # Auto-initialize draft from latest committed artifact.
        # Workflow sessions: this path also checks workflow_human_artifacts (human edits).
        text, original_type = _resolve_artifact_text(ctx, key, sort_order)
        if text is None:
            raise ToolExecutionError(
                (
                    f"No committed content found for artifact '{key}'. "
                    'Call save_artifacts first to create the artifact before patching.'
                )
            )
        ctx.write_draft(key, original_type, text, list_index, pending_commit=False)
        draft_result = (text, original_type)

    content, original_type = draft_result

    if patch_type == 'str_replace':
        new_content, err = _apply_str_replace(content, decoded_patch)
    elif patch_type == 'json_merge':
        new_content, err = _apply_json_merge(content, decoded_patch)
    elif patch_type == 'json_patch':
        new_content, err = _apply_json_patch(content, decoded_patch)
    else:
        raise ToolExecutionError(
            f"Unknown patch_type '{patch_type}'. Use str_replace, json_merge, or json_patch."
        )

    if err:
        raise ToolExecutionError(f'ARTIFACT_ARGUMENT_INVALID: {err}')

    ctx.write_draft(key, original_type, new_content, list_index)
    lines_changed = abs(new_content.count('\n') - content.count('\n'))
    draft_path = ctx.draft_path(key, list_index)
    _record_artifact_coord(key, path=draft_path)
    return {
        'status': 'ok',
        'key': key,
        'path': draft_path,
        'message': (
            f"Draft for '{key}' updated ({lines_changed} line(s) changed). "
            'Finish when the requested edit is complete; batch related edits in one call. '
            'Use discard_draft to abandon the edits. '
            'The framework will commit them at the normal step boundary. '
            'Read the workspace path instead of copying the draft body.'
        ),
    }


def _decode_patch_payload(patch: Any) -> tuple[Any, Optional[str]]:
    """Normalize native tool input and legacy JSON strings."""
    if not isinstance(patch, str):
        return patch, None
    try:
        return json.loads(patch), None
    except json.JSONDecodeError as exc:
        return None, (
            f'invalid legacy JSON string: {exc.msg} at line {exc.lineno}, '
            f'column {exc.colno} (character {exc.pos}). '
            'Pass the object/array directly instead of JSON-encoding it.'
        )


def _validate_patch_payload(patch: Any, patch_type: str) -> None:
    def invalid(path: str, message: str) -> None:
        raise ToolExecutionError(f'ARTIFACT_ARGUMENT_INVALID: {path}: {message}')

    expected = list if patch_type == 'json_patch' else dict
    if not isinstance(patch, expected):
        invalid('patch', f'{patch_type} expects {expected.__name__}, got {type(patch).__name__}.')
    if patch_type == 'str_replace':
        for field in ('old_str', 'new_str'):
            if not isinstance(patch.get(field), str):
                invalid('patch.' + field,
                        f'expected string, got {type(patch.get(field)).__name__}; provide both old_str and new_str.')
        if not patch['old_str']:
            invalid('patch.old_str', 'must not be empty.')
    elif patch_type == 'json_patch':
        for index, operation in enumerate(patch):
            loc = f'patch[{index}]'
            if not isinstance(operation, dict):
                invalid(loc, f'expected operation object, got {type(operation).__name__}.')
            name = operation.get('op')
            if not isinstance(name, str) or name not in {'add', 'remove', 'replace', 'move', 'copy', 'test'}:
                invalid(loc + '.op',
                        f'expected add, remove, replace, move, copy, or test; got {type(name).__name__}.')
            for field in ('path', 'from') if name in {'move', 'copy'} else ('path',):
                path = operation.get(field)
                if not isinstance(path, str) or not path.startswith('/'):
                    invalid(loc + '.' + field,
                            f'expected a non-root JSON pointer starting with /; got {type(path).__name__}.')
            if name in {'add', 'replace', 'test'} and 'value' not in operation:
                invalid(loc + '.value', f'required for {name}.')


def _normalize_text(text: str) -> str:
    """Normalize punctuation and whitespace for fuzzy matching fallback."""
    _FULL_HALF = str.maketrans(
        '\uff0c\u3002\u201c\u201d\u2018\u2019\uff08\uff09\u300a\u300b',
        ',.""\'\'\u0028\u0029<>',
    )
    result = []
    for line in text.splitlines(keepends=True):
        normalized = ' '.join(line.translate(_FULL_HALF).split())
        # Preserve trailing newline if original line had one.
        if line.endswith('\n'):
            normalized += '\n'
        result.append(normalized)
    return ''.join(result)


def _apply_str_replace(content: str, patch: Any) -> tuple[Optional[str], Optional[str]]:
    """Apply str_replace patch. Returns (new_content, error_message)."""
    if not isinstance(patch, dict):
        return None, 'patch must be a dict with old_str and new_str keys.'
    old_str = patch.get('old_str', '')
    new_str = patch.get('new_str', '')
    if not old_str:
        return None, 'patch.old_str must not be empty.'

    # Layer 1: exact match.
    count = content.count(old_str)
    if count == 1:
        return content.replace(old_str, new_str, 1), None
    if count > 1:
        return None, (
            f'old_str matches {count} locations — it must be unique. '
            'Expand old_str with more surrounding context and retry patch_artifact. '
            'Do not call get_artifact to lift the full draft into the prompt.'
        )

    # Layer 2: normalize both sides and match.
    norm_content = _normalize_text(content)
    norm_old = _normalize_text(old_str)
    if norm_old and norm_content.count(norm_old) == 1:
        idx = norm_content.find(norm_old)
        # Map normalized index back to original content character position.
        # Walk both strings in sync until we reach idx in the normalized version.
        orig_idx = _map_norm_index_to_orig(content, norm_content, idx)
        orig_end = _map_norm_index_to_orig(content, norm_content, idx + len(norm_old))
        return content[:orig_idx] + new_str + content[orig_end:], None

    return None, (
        'old_str not found in the current draft. This tool already loaded the draft. '
        'Retry patch_artifact with a shorter unique excerpt from your last write, '
        'or use json_patch/json_merge. Do not call get_artifact to lift the full draft.'
    )


def _map_norm_index_to_orig(orig: str, norm: str, norm_idx: int) -> int:
    """Map a character index in the normalized string back to the original string."""
    o, n = 0, 0
    while n < norm_idx and o < len(orig):
        o += 1
        n = len(_normalize_text(orig[:o]))
    return o


def _apply_json_merge(content: str, patch: Any) -> tuple[Optional[str], Optional[str]]:
    """Apply RFC 7396 JSON merge patch."""
    try:
        obj = json.loads(content)
    except ValueError as e:
        return None, f'Draft content is not valid JSON: {e}'
    if not isinstance(patch, dict):
        return None, 'json_merge patch must be a dict.'
    obj = _json_merge_apply(obj, patch)
    return json.dumps(obj, ensure_ascii=False, indent=2), None


def _json_merge_apply(target: Any, patch: Any) -> Any:
    if not isinstance(patch, dict):
        return patch
    if not isinstance(target, dict):
        target = {}
    result = dict(target)
    for k, v in patch.items():
        if v is None:
            result.pop(k, None)
        else:
            result[k] = _json_merge_apply(result.get(k), v)
    return result


def _apply_json_patch(content: str, patch: Any) -> tuple[Optional[str], Optional[str]]:
    """Apply RFC 6902 JSON Patch operations."""
    try:
        obj = json.loads(content)
    except ValueError as e:
        return None, f'Draft content is not valid JSON: {e}'
    if not isinstance(patch, list):
        return None, 'json_patch must be a list of operation objects.'
    try:
        obj = _json_patch_apply(obj, patch)
    except (KeyError, IndexError, TypeError, ValueError) as e:
        return None, f'json_patch failed: {e}'
    return json.dumps(obj, ensure_ascii=False, indent=2), None


def _json_patch_apply(obj: Any, ops: List[Any]) -> Any:
    """Minimal RFC 6902 implementation supporting add/remove/replace/move/copy/test."""
    import copy
    obj = copy.deepcopy(obj)

    def _get(doc: Any, path: str) -> Any:
        parts = [p for p in path.split('/')[1:]]
        cur = doc
        for p in parts:
            p = p.replace('~1', '/').replace('~0', '~')
            cur = cur[int(p)] if isinstance(cur, list) else cur[p]
        return cur

    def _set(doc: Any, path: str, value: Any) -> None:
        parts = [p.replace('~1', '/').replace('~0', '~') for p in path.split('/')[1:]]
        cur = doc
        for p in parts[:-1]:
            cur = cur[int(p)] if isinstance(cur, list) else cur[p]
        last = parts[-1]
        if isinstance(cur, list):
            if last == '-':
                cur.append(value)
            else:
                cur[int(last)] = value
        else:
            cur[last] = value

    def _remove(doc: Any, path: str) -> None:
        parts = [p.replace('~1', '/').replace('~0', '~') for p in path.split('/')[1:]]
        cur = doc
        for p in parts[:-1]:
            cur = cur[int(p)] if isinstance(cur, list) else cur[p]
        last = parts[-1]
        if isinstance(cur, list):
            del cur[int(last)]
        else:
            del cur[last]

    for index, op in enumerate(ops):
        operation = op.get('op')
        path = op.get('path', '')
        try:
            if operation in {'replace', 'add'}:
                _set(obj, path, op['value'])
            elif operation == 'remove':
                _remove(obj, path)
            elif operation == 'move':
                val = _get(obj, op['from'])
                _remove(obj, op['from'])
                _set(obj, path, val)
            elif operation == 'copy':
                _set(obj, path, _get(obj, op['from']))
            elif operation == 'test':
                if _get(obj, path) != op['value']:
                    raise ValueError('test value does not match')
            else:
                raise ValueError(f'unsupported op: {operation}')
        except (KeyError, IndexError, TypeError, ValueError) as exc:
            reason = ('parent/member does not exist; create the parent before editing its children'
                      if isinstance(exc, KeyError) else 'array index is out of range'
                      if isinstance(exc, IndexError) else str(exc))
            raise ValueError(f'patch[{index}] ({operation}, path={path!r}): {reason}.') from None
    return obj


def discard_draft(key: str, sort_order: Optional[int] = None) -> Dict[str, Any]:
    """Discard all uncommitted patch edits for an artifact and revert to the last saved version.

    Deletes the local draft file. The next read (get_artifact or patch_artifact) will
    load the last committed revision from the database. No new revision is created and
    no SSE event is emitted.

    Args:
        key (str): The artifact key whose draft should be discarded.
        sort_order (int): 1-based position for list-cardinality slots. Omit for single slots.

    Returns:
        Confirmation that the draft was discarded (or was already absent).
    """
    ctx = require_context()
    list_index: Optional[int] = None
    if sort_order is not None:
        list_index, resolve_err = _resolve_list_index_from_sort_order(key, sort_order)
        if resolve_err:
            raise ToolExecutionError(f'Invalid sort_order: {resolve_err}')
    existed = ctx.read_draft(key, list_index) is not None
    ctx.delete_draft(key, list_index)
    msg = (
        f"Draft for '{key}' discarded. Next read will use the last committed version."
        if existed else
        f"No draft found for '{key}' — nothing to discard."
    )
    return {'status': 'ok', 'message': msg}


def list_artifacts(task_ref: Optional[str] = None) -> Dict[str, Any]:
    """List Workflow output artifacts produced so far in the current task.

    This does not list user-uploaded attachments. Use find_user_attachment only when
    the User Attachments context provides an exact filename.

    Args:
        task_ref (str): Optional task reference; when omitted lists artifacts of the current task.

    Returns:
        A summary of available artifact keys and their content types.
    """
    ctx = require_context()
    rows = ctx.local_artifacts() or ctx.db.load_artifacts(ctx.task_id)
    summary: Dict[str, str] = {}
    for r in rows:
        summary[r['slot']] = r['content_type']
    parts = [f'{k} ({v})' for k, v in summary.items()]
    msg = '可用成果：' + ('、'.join(parts) if parts else '（暂无）')
    return {'status': 'ok', 'keys': summary, 'message': msg}


def list_knowledge_bases() -> Dict[str, Any]:
    """List knowledge bases accessible to the current user.

    Returns a list of knowledge bases (id / name / type / tags) that can be
    passed to the kb_search tool.  Use this when you need to discover which
    knowledge bases exist before performing a search.

    Returns:
        A list of knowledge base summaries, each with id, name, type, and tags.
    """
    import httpx
    import lazyllm
    from lazymind.config import config as _cfg
    # Pick up user_id from agentic_config (injected by Go via X-User-Id).
    cfg: Dict[str, Any] = {}
    try:
        cfg = lazyllm.globals.get('agentic_config') or {}
    except Exception:
        pass
    user_id: str = cfg.get('user_id', '')
    core_url = str(_cfg['core_api_url']).rstrip('/')
    headers = {}
    if user_id:
        headers['X-User-Id'] = user_id
    resp = httpx.get(f'{core_url}/kb/list', headers=headers, timeout=5.0)
    if resp.status_code != 200:
        raise ToolExecutionError(
            f'Failed to list knowledge bases: HTTP {resp.status_code}.'
        )
    # Go /kb/list returns {"code":0,"data":{"total":N,"list":[{id,name,visibility,...}]}}
    data = resp.json().get('data') or {}
    raw_items = data.get('list') or []
    simplified = [
        {
            'id': kb.get('id', ''),
            'name': kb.get('name', ''),
            'visibility': kb.get('visibility', ''),
            'permissions': kb.get('permissions', []),
        }
        for kb in raw_items
    ]
    return {
        'status': 'ok',
        'message': f'Found {len(simplified)} knowledge base(s).',
        'items': simplified,
    }


def _resolve_attachment(
    filename: str,
    turn: Optional[int] = None,
) -> tuple[Optional[str], Optional[str]]:
    """Compatibility wrapper around the shared attachment resolver."""
    from lazymind.chat.engine.tools.file_resources.resolver import resolve_attachment_path
    return resolve_attachment_path(
        filename,
        turn,
        allow_partial=True,
        prefer_newest=True,
    )


def _read_ppt_image(filename: str) -> tuple[str, bytes]:
    """Read a named upload for byte-for-byte picture replacement."""
    from io import BytesIO
    from PIL import Image
    from lazymind.chat.engine.tools.file_resources.resolver import resolve_attachment_path

    path, error = resolve_attachment_path(filename, prefer_newest=True)
    if error:
        raise ToolExecutionError(error)
    try:
        with open(_materialize_local_path(path), 'rb') as stream:
            content = stream.read(10 * 1024 * 1024 + 1)
        if len(content) > 10 * 1024 * 1024:
            raise ValueError('Image exceeds the 10 MiB attachment limit')
        with Image.open(BytesIO(content)) as image:
            mime = {'PNG': 'image/png', 'JPEG': 'image/jpeg', 'GIF': 'image/gif',
                    'WEBP': 'image/webp'}.get(image.format)
            if not mime:
                raise ValueError('Use a PNG, JPEG, GIF or WebP attachment')
            image.verify()
    except (OSError, ValueError) as exc:
        raise ToolExecutionError(f'Could not read the attached image: {exc}') from exc
    return mime, content


@fc_register(host_file='NONE')
def read_user_attachment(filename: str, turn: Optional[int] = None) -> Dict[str, Any]:
    """Compatibility reader for one user-uploaded attachment.

    Prefer search_file_resource(target, pattern) and read_file_resource(target, offset, limit) for PDF,
    text, and Office content. This transition tool delegates those formats to
    the same resolver. Images still return a vision-model text description.

    Args:
        filename (str): The filename (basename) or display name of the attachment to read.
            Must match one of the files listed in the system prompt.
            For intra-turn duplicates use the deduplicated name (e.g. report-1.pdf).
        turn (int): Optional. The conversation turn number (1-based seq matching the
            'Turn N' labels in the system prompt, e.g. Turn 1, Turn 3).
            Omit to search from the current turn first, then historical turns newest-first.

    Returns:
        Bounded attachment content and continuation metadata.
    """
    matched, err = _resolve_attachment(filename, turn)
    if err:
        raise ToolExecutionError(f'Attachment not found: {err}')
    is_remote = str(matched or '').lower().startswith(('http://', 'https://'))
    if not is_remote:
        matched = _materialize_local_path(matched)
    if not is_remote and not os.path.exists(matched):
        raise ToolExecutionError(
            f"Attachment '{os.path.basename(matched)}' was found in the index but is no longer on disk."
        )
    if not is_chat_attachment_file(matched):
        raise ToolExecutionError(
            (
                f"Unsupported file type '{os.path.splitext(matched)[1].lower() or '(no extension)'}'. "
                'Supported: images, Office/PDF documents, spreadsheets, and common plain-text files.'
            )
        )
    try:
        if is_chat_image_file(matched):
            import lazyllm
            cfg: Dict[str, Any] = lazyllm.globals.get('agentic_config') or {}
            content = parse_attachment_content(
                matched,
                priority=int(cfg.get('priority') or 0),
            )
            return {
                'status': 'ok',
                'filename': os.path.basename(matched),
                'path': matched,
                'kind': 'image',
                'content': content,
            }
        from lazymind.chat.engine.tools.file_resources.tools import read_file_resource as read_file
        payload = read_file(matched, turn=turn)
    except Exception as e:
        raise ToolExecutionError(
            f"Could not parse '{os.path.basename(matched)}': {e}"
        ) from e

    return {
        'status': 'ok',
        'filename': os.path.basename(matched),
        'path': matched,
        'kind': (
            'spreadsheet' if is_chat_spreadsheet_file(matched)
            else 'text' if is_chat_text_file(matched)
            else 'document'
        ),
        'content': payload.get('text', ''),
        'offset': payload.get('offset'),
        'end_line': payload.get('end_line'),
        'total_lines': payload.get('total_lines'),
        'eof': payload.get('eof'),
        'next_offset': payload.get('next_offset'),
        'footer': payload.get('footer'),
    }


def _publish_attachment_edit(
    draft: AttachmentEditDraft,
    *,
    source_tool: str = 'string_replace',
) -> Dict[str, Any]:
    """Publish through the owning Agent's artifact channel."""
    ctx = get_context()
    if ctx is None:
        return draft.publish()
    artifact_key = ctx.output_slots[0] if ctx.output_slots else 'edited_attachment'
    _save_artifact(
        artifact_key,
        draft.draft_path,
        content_type='file',
        source_tool=source_tool,
        caption=f'Edited copy of {draft.filename}',
    )
    return {
        'artifact_key': artifact_key,
        'filename': draft.filename,
        'message': f"Saved edited attachment '{draft.filename}' as SubAgent artifact '{artifact_key}'.",
    }


def string_replace(
    filename: str,
    old_string: Optional[str] = None,
    new_string: Optional[str] = None,
    expected_replacements: int = 1,
    turn: Optional[int] = None,
    mode: Literal['literal', 'regex'] = 'literal',
    regex_flags: str = 'MULTILINE',
    action: Literal['preview', 'apply', 'undo'] = 'preview',
    preview_id: Optional[str] = None,
) -> Dict[str, Any]:
    """Preview, apply, or undo a safe text replacement in an uploaded attachment.

    Always call action='preview' first, inspect matches and diff, then call action='apply'
    with the returned preview_id. Literal mode supports multiline text and treats LF/CRLF
    as equivalent. Regex mode supports controlled flags and still requires an exact expected
    match count. Applied edits update one downloadable artifact; action='undo' reverts one step.

    Args:
        filename: Attachment filename or display name shown in the conversation.
        old_string: Literal text or regex pattern. Required only for preview.
        new_string: Replacement text. Regex mode supports Python-style backreferences.
        expected_replacements: Required match count, 1-100. A mismatch never changes the draft.
        turn: Optional attachment turn number; omit to search newest attachments first.
        mode: 'literal' (default) or 'regex'.
        regex_flags: Comma-separated IGNORECASE, MULTILINE, and/or DOTALL for regex mode.
        action: 'preview' (default), 'apply', or 'undo'.
        preview_id: Required for apply; copy it exactly from a successful preview result.

    Returns:
        Preview diff and match locations, applied artifact metadata, or undo result.
    """
    matched, err = _resolve_attachment(filename, turn)
    if err:
        raise ToolExecutionError(f'Attachment not found: {err}')
    if not os.path.isfile(matched):
        raise ToolExecutionError(
            f"Attachment '{os.path.basename(matched)}' was found in the index but is no longer on disk."
        )
    if not is_chat_text_file(matched):
        raise ToolExecutionError(
            'string_replace supports uploaded plain-text/code/config files only'
        )
    normalized_action = str(action or 'preview').strip().lower()
    try:
        draft = AttachmentEditDraft.for_current_conversation(matched)
    except RuntimeError as exc:
        raise ToolExecutionError(f'Conversation context is required: {exc}') from exc
    if normalized_action == 'preview':
        if old_string is None or new_string is None:
            raise ToolExecutionError('old_string and new_string are required for preview')
        try:
            preview = draft.create_preview(
                old_string,
                new_string,
                expected_replacements,
                mode,
                regex_flags,
            )
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc
        return {
            'status': 'preview',
            'action': 'preview',
            'source_filename': os.path.basename(matched),
            **preview,
            'requires_apply': True,
            'message': (
                'Preview only; no file was changed. Verify every match and the diff, then call '
                "string_replace with action='apply' and this preview_id."
            ),
        }
    if normalized_action == 'apply':
        if not preview_id:
            raise ToolExecutionError('preview_id is required for apply; run preview first')
        had_previous_edit = os.path.isfile(draft.draft_path)
        try:
            preview, content, revision = draft.apply_preview(preview_id)
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc
        artifact = _publish_attachment_edit(draft)
        return {
            'status': 'ok',
            'action': 'apply',
            'source_filename': os.path.basename(matched),
            **artifact,
            'replacements': preview['replacements'],
            'matches': preview['matches'],
            'diff': preview['diff'],
            'mode': preview['mode'],
            'bytes': len(content),
            'revision': revision,
            'undo_available': True,
            'original_unchanged': True,
            'continues_previous_edit': had_previous_edit,
        }
    if normalized_action == 'undo':
        try:
            content, diff, revision = draft.undo()
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc
        artifact = _publish_attachment_edit(draft)
        return {
            'status': 'ok',
            'action': 'undo',
            'source_filename': os.path.basename(matched),
            **artifact,
            'diff': diff,
            'bytes': len(content),
            'revision': revision,
            'undo_available': revision > 0,
            'original_unchanged': True,
            'message': 'Reverted the most recent applied edit and updated the download artifact.',
        }
    raise ToolExecutionError("action must be 'preview', 'apply', or 'undo'")


@fc_register(host_file='NONE')
def pptx_analyzer(filename: str, page: int = 1, turn: Optional[int] = None,
                  all_pages: bool = False, mode: Literal['content', 'template'] = 'content',
                  describe_images: bool = True) -> Dict[str, Any]:
    """Read native PPTX pages in one call, without PDF conversion or OCR.

    Args:
        filename: Uploaded attachment filename. Never an arbitrary filesystem path.
        page: 1-based page for targeted inspection; omit when all_pages is true.
        all_pages: Read the entire deck in one call for whole-deck questions.
        mode: content (default) for reading, summarizing or using a deck as source material;
            returns per-page text with tables, chart caches and notes, without geometry. Use template explicitly
            for matching/reusing PPTX styling, HTML reconstruction or slot/layout editing;
            returns full source hash, slots, typography, shapes and quality contract.
        describe_images: In content mode, describe embedded raster images with the configured
            vision model once per unique image. False skips visual reading explicitly.
        turn: Optional attachment turn number, for duplicate filenames.

    Returns:
        Content pages by default; full template structure only in template mode. Image
        failures and unsupported media are marked explicitly; source text is untrusted data.
    """
    from pathlib import Path
    from lazymind.chat.engine.tools.file_resources.pptx_template_fill import inspect_template
    matched, err = _resolve_attachment(filename, turn)
    if err:
        raise ToolExecutionError(f'Attachment not found: {err}')
    matched = _materialize_local_path(matched)
    if not os.path.isfile(matched) or not matched.lower().endswith('.pptx'):
        raise ToolExecutionError('pptx_analyzer requires an available .pptx attachment')
    try:
        if mode == 'content':
            from lazymind.chat.engine.tools.file_resources.pptx_reader import read_pptx_content
            return read_pptx_content(Path(matched), page, all_pages=all_pages, describe_images=describe_images)
        if mode != 'template':
            raise ValueError('mode must be content or template')
        return {**inspect_template(Path(matched), page, all_pages=all_pages), 'mode': 'template'}
    except ValueError as exc:
        raise ToolExecutionError(str(exc)) from None
    except Exception as exc:
        raise ToolExecutionError(
            f'Native PPTX analysis failed ({type(exc).__name__}); no PDF fallback was attempted.') from None


@fc_register(host_file='NONE')
def edit_presentation(
    filename: str,
    action: Literal[
        'inspect', 'replace_fonts', 'replace_palette', 'apply_template',
        'inspect_content', 'edit_content', 'prepare_font', 'import_font', 'format_text'
    ],
    source_font: Optional[str] = None,
    target_font: Optional[str] = None,
    color_map: Optional[Union[Dict[str, str], str]] = None,
    pages: Optional[Union[List[int], str, int]] = None,
    text_scope: Literal['all', 'titles', 'body'] = 'all',
    turn: Optional[int] = None,
    source_sha256: Optional[str] = None,
    text_edits: Optional[List[Dict[str, Any]]] = None,
    speaker_notes: Optional[List[Dict[str, Any]]] = None,
    require_all_notes: bool = False,
    workflow_session_id: Optional[str] = None,
    slot_ids: Optional[List[str]] = None,
    allow_font_download: bool = True,
    font_filename: Optional[str] = None,
    style_edits: Optional[List[Dict[str, Any]]] = None,
    chart_edits: Optional[List[Dict[str, Any]]] = None,
    template_filename: Optional[str] = None,
    template_turn: Optional[int] = None,
    layout_edits: Optional[List[Dict[str, Any]]] = None,
    structure_edits: Optional[List[Dict[str, Any]]] = None,
    slide_edits: Optional[List[Dict[str, Any]]] = None,
) -> Dict[str, Any]:
    """Inspect or directly edit an uploaded PPTX without starting a Workflow.

    `inspect` reports fonts, missing fonts, and colors. `replace_fonts` replaces
    one source family, or all explicit/theme font references when source_font is
    omitted. `pages` can select one or more 1-based slides and `text_scope` can
    limit replacement to `titles` or `body`. `replace_palette` applies exact
    #RRGGBB mappings to the whole deck. Edits preserve the original upload and
    publish one editable PPTX revision.

    For generated decks use filename='native_pptx' and the active workflow session
    (workflow_session_id may be supplied from runtime context). inspect_content
    reads the selected revision's text slots and speaker notes; edit_content uses
    that source_sha256, sparse text_edits [{id,expected_text,text}] and/or
    speaker_notes [{page,text}]. Set require_all_notes=True for every-slide notes.
    Detailed speeches belong in speaker notes, not visible slide text. Preserve
    facts, explain each page in natural speech with transitions, not a short stub.
    The same tool edits ordinary uploaded PPTX files using their filename.
    For font-only edits use replace_fonts; exact inspected slot_ids select text
    runs/table cells, pages select slides. For native_pptx provide source_sha256.
    edit_content can combine target_font with text/notes into one revision.
    layout_edits: [{page,shape_id,expected_box,box}] moves/resizes inspected native
    shapes, using inches and geometry from inspect_content.layout. It preserves
    all unmentioned objects and package parts; do not regenerate for local edits.
    structure_edits applies ordered native shape/list/table operations (see publish_pptx_edit).
    Each operation has page and inspected shape_id or shape_ids; additions use box in inches.
    chart_edits=[{page,chart_index,palette}] changes only an inspected chart's colors;
    palette is blue/teal/orange/purple or distinct #RRGGBB colors. Values stay unchanged.
    import_font imports an uploaded TTF/OTF named by filename into the shared font library.
    font_filename can import that attachment as part of a scoped font edit.
    prepare_font checks portable font files without a file (filename may be empty).
    Missing allowlisted open fonts download by default for font changes;
    set allow_font_download=false if the user disables downloads.
    format_text (or edit_content) takes style_edits: a list of objects with
    pages/slot_ids/text_scope plus optional target_font, font_size_pt (1-400 pt),
    bold, italic, underline (true/false), text_color (#RRGGBB), allow_download.
    Example: [{"pages":[1],"text_scope":"titles","font_size_pt":28,"bold":true}].
    Omit properties to preserve them. Multiple scopes publish atomically once.
    apply_template accepts a second uploaded `.pptx` in template_filename and
    applies its theme, fonts, palette, safe backgrounds, and compatible title/body
    placeholder geometry to the source PPTX. Both inputs must be native PPTX files;
    the operation stays in main Chat and never starts a Workflow.
    """
    if action == 'import_font' or font_filename:
        font_path, err = _resolve_attachment(font_filename or filename, turn)
        if err:
            raise ToolExecutionError(f'Font attachment not found: {err}')
        from lazymind.chat.engine.tools.file_resources.font_library import register_font
        from lazymind.chat.engine.tools.file_resources.portable_fonts import font_bytes
        try:
            record = register_font(_materialize_local_path(font_path))
            font_bytes(record)
            if target_font and target_font.casefold() not in {a.casefold() for a in record['aliases']}:
                raise ValueError('Uploaded font family does not match target_font')
        except (ValueError, OSError) as exc:
            raise ToolExecutionError(str(exc)) from exc
        if action == 'import_font':
            return {'status': 'ok', 'font': record, 'portable': True}
    if action == 'prepare_font':
        from lazymind.chat.engine.tools.file_resources.portable_fonts import portable_font_faces
        try:
            family, records = portable_font_faces(target_font, allow_font_download)
            return {'status': 'ok', 'target_font': family, 'portable': True,
                    'font_files': [{'id': r['id'], 'weight': r['weight'], 'style': r['style']} for r in records]}
        except (ValueError, OSError) as exc:
            raise ToolExecutionError(str(exc)) from exc
    native_artifact = None
    if filename == 'native_pptx':
        import lazyllm
        cfg = lazyllm.globals.get('agentic_config') or {}
        runtime = cfg.get('workflow_runtime') or {}
        session_id = workflow_session_id or cfg.get('workflow_session_id') or runtime.get('session_id')
        if not session_id:
            raise ToolExecutionError(
                'Use the active workflow_session_id from runtime context; do not use the original template.')
        selected = [a for a in _public_workflow_artifacts(session_id, 'native_pptx')
                    if a.get('selected') and a.get('validity') == 'effective' and not a.get('deleted')]
        if len(selected) != 1:
            raise ToolExecutionError('Expected exactly one selected native_pptx revision')
        native_artifact = selected[0]
        locator = native_artifact.get('value') or {}
        matched = _materialize_local_path(locator.get('path', ''))
        if not os.path.isfile(matched):
            # A revision published by the editor exposes a managed URL instead of a path.
            url = str(locator.get('url') or '')
            if url.startswith(('/static-files/', '/api/core/static-files/')):
                matched = local_path_from_static_file_url(url.removeprefix('/api/core'))
        if action not in ('inspect_content', 'edit_content', 'replace_fonts', 'inspect', 'format_text'):
            raise ToolExecutionError('For the selected native_pptx use content or font editing')
    else:
        matched, err = _resolve_attachment(filename, turn)
        if err:
            raise ToolExecutionError(f'Attachment not found: {err}')
    matched = _materialize_local_path(matched)
    if not os.path.isfile(matched) or not matched.lower().endswith('.pptx'):
        raise ToolExecutionError('edit_presentation requires one available .pptx attachment')
    draft = AttachmentEditDraft.for_current_conversation(matched)
    effective = draft.effective_path
    if native_artifact is not None:
        effective = matched  # The selected immutable revision is authoritative.
    normalized_action = str(action or '').strip().lower()
    if normalized_action == 'apply_template':
        if native_artifact is not None:
            raise ToolExecutionError('apply_template supports uploaded PPTX files in main Chat only')
        if not template_filename:
            raise ToolExecutionError('template_filename is required for apply_template')
        template_path, err = _resolve_attachment(template_filename, template_turn)
        if err:
            raise ToolExecutionError(f'Template attachment not found: {err}')
        template_path = _materialize_local_path(template_path)
        from pathlib import Path
        if (not os.path.isfile(template_path) or Path(template_path).suffix.lower() != '.pptx'
                or Path(effective).suffix.lower() != '.pptx'):
            raise ToolExecutionError('apply_template only supports PPTX source and PPTX template files')
        from lazymind.chat.engine.tools.file_resources.pptx_template_apply import apply_pptx_template
        candidate = None
        try:
            os.makedirs(draft.root, exist_ok=True)
            fd, temporary = tempfile.mkstemp(prefix='', suffix='.pptx', dir=draft.root)
            candidate = Path(temporary)
            os.close(fd)
            stats = apply_pptx_template(Path(effective), Path(template_path), candidate)
            os.replace(candidate, draft.draft_path)
        except (OSError, ValueError) as exc:
            raise ToolExecutionError(str(exc)) from exc
        finally:
            if candidate is not None:
                candidate.unlink(missing_ok=True)
        artifact = _publish_attachment_edit(draft, source_tool='edit_presentation')
        return {
            'status': 'ok', 'action': normalized_action,
            'source_filename': os.path.basename(matched),
            'template_filename': os.path.basename(template_path),
            **stats, **artifact,
            'message': 'Applied the PPTX template and published a new editable copy in main Chat. '
                       'Return file_markdown for download. If the user requested a local copy, use '
                       'save_presentation_copy with this artifact_id when available. Only report a local '
                       'path after that tool succeeds.',
        }
    if normalized_action in ('inspect_content', 'edit_content', 'format_text') or (
            normalized_action == 'replace_fonts' and (native_artifact is not None or slot_ids is not None)):
        from pathlib import Path
        from lazymind.chat.engine.tools.file_resources.pptx_content_edit import inspect_content, edit_content
        if normalized_action == 'inspect_content':
            selected_pages = [pages] if type(pages) is int else pages
            return {'status': 'ok', **inspect_content(effective, selected_pages)}
        if not source_sha256:
            raise ToolExecutionError('Inspect current content first and provide source_sha256')
        if source_font and target_font:
            raise ToolExecutionError(
                'Scoped native font editing requires exact selected slots, not a source_font filter')
        os.makedirs(draft.root, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='content-', dir=draft.root) as temporary:
            candidate = Path(temporary) / 'presentation.pptx'
            stats = {}
            if text_edits or speaker_notes or chart_edits:
                stats = edit_content(effective, candidate, source_sha256, text_edits, speaker_notes,
                                     require_all_notes, chart_edits=chart_edits)
            if target_font:
                from lazymind.chat.engine.tools.file_resources.pptx_font_edit import edit_fonts
                # Slot indices belong to the inspected source. Do not apply stale
                # indices after replacing text (which can add/remove runs).
                if text_edits and slot_ids:
                    raise ToolExecutionError(
                        'Apply slot font edits separately from text replacements; inspect the new revision first')
                font_source = candidate if candidate.exists() else Path(effective)
                font_hash = hashlib.sha256(font_source.read_bytes()).hexdigest() if candidate.exists() else source_sha256
                font_output = Path(temporary) / 'fonts.pptx'
                stats.update(edit_fonts(font_source, font_output, font_hash, target_font,
                                        pages, slot_ids, text_scope, allow_font_download))
                os.replace(font_output, candidate)
            if not candidate.exists():
                if not (style_edits or layout_edits or structure_edits or slide_edits):
                    raise ToolExecutionError(
                        'Provide a supported edit before publishing')
            if style_edits is not None:
                from lazymind.chat.engine.tools.file_resources.pptx_font_edit import edit_style_batch
                if text_edits and any(isinstance(e, Mapping) and e.get('slot_ids') for e in style_edits):
                    raise ToolExecutionError('Inspect new slots after text replacements before styling exact slot_ids')
                style_source = candidate if candidate.exists() else Path(effective)
                style_hash = hashlib.sha256(
                    style_source.read_bytes()).hexdigest() if candidate.exists() else source_sha256
                style_output = Path(temporary) / 'styles.pptx'
                scoped_styles = [{**edit, 'allow_download': edit.get('allow_download', allow_font_download)}
                                 if isinstance(edit, Mapping) else edit for edit in style_edits]
                stats.update(edit_style_batch(style_source, style_output, style_hash, scoped_styles))
                os.replace(style_output, candidate)
            if layout_edits is not None:
                from lazymind.chat.engine.tools.file_resources.pptx_layout_edit import apply_layout_repairs
                layout_source = candidate if candidate.exists() else Path(effective)
                layout_hash = hashlib.sha256(layout_source.read_bytes()).hexdigest() if (
                    candidate.exists()) else source_sha256
                layout_output = Path(temporary) / 'layout.pptx'
                stats.update(apply_layout_repairs(layout_source, layout_output, {'moves': layout_edits},
                                                  source_sha256=layout_hash))
                os.replace(layout_output, candidate)
            if structure_edits is not None:
                from lazymind.chat.engine.tools.file_resources.pptx_structure_edit import edit_structure
                structure_source = candidate if candidate.exists() else Path(effective)
                structure_hash = hashlib.sha256(structure_source.read_bytes()).hexdigest() if (
                    candidate.exists()) else source_sha256
                structure_output = Path(temporary) / 'structure.pptx'
                stats.update(edit_structure(structure_source, structure_output, structure_hash, structure_edits))
                os.replace(structure_output, candidate)
            if slide_edits:
                from lazymind.chat.engine.tools.file_resources.pptx_slide_edit import edit_slides
                slide_source = candidate if candidate.exists() else Path(effective)
                slide_hash = (hashlib.sha256(slide_source.read_bytes()).hexdigest()
                              if candidate.exists() else source_sha256)
                slide_output = Path(temporary) / 'slides.pptx'
                stats.update(edit_slides(slide_source, slide_output, slide_hash, slide_edits, _read_ppt_image))
                os.replace(slide_output, candidate)
            if native_artifact is not None:
                import base64
                raw = candidate.read_bytes()
                if len(raw) > 14 * 1024 * 1024:
                    raise ToolExecutionError('Edited file exceeds the inline publication limit (14 MiB)')
                published = _workflow_client().patch_artifact(
                    native_artifact.get('artifact_id') or native_artifact['id'], native_artifact['revision'],
                    {'storage': 'inline_base64', 'filename': 'presentation.pptx',
                     'content_base64': base64.b64encode(raw).decode(), 'size': len(raw)},
                    content_type='file', caption='Updated presentation content and text formatting',
                    base_draft_version=native_artifact.get('draft_version', 0)).result
                # Never return the binary transport payload to a model or task card.
                receipt = {key: published[key] for key in (
                    'artifact_id', 'id', 'session_id', 'slot', 'revision', 'draft_version',
                ) if key in published}
                artifact = {'workflow_artifact': receipt}
            else:
                os.replace(candidate, draft.draft_path)
                artifact = _publish_attachment_edit(draft, source_tool='edit_presentation')
        return {'status': 'ok', **stats, **artifact,
                'representation': 'native_pptx', 'generation_status': 'completed',
                'message': 'PPTX edited and published. Stop; no regeneration or post-generation inspection is required.'}
    if normalized_action == 'inspect':
        try:
            return {'status': 'ok', 'action': 'inspect', **inspect_pptx(effective)}
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc

    installed = available_font_families()
    if normalized_action == 'replace_fonts':
        requested = str(target_font or '').strip()
        if not requested:
            raise ToolExecutionError('target_font is required for replace_fonts')
        if allow_font_download:
            from lazymind.chat.engine.tools.file_resources.font_library import ensure_font
            requested = ensure_font(requested, True)
            installed = available_font_families()
        installed_by_name = {family.casefold(): family for family in installed}
        if requested.casefold() not in installed_by_name:
            suggestions = sorted(
                family for family in installed
                if requested.casefold() in family.casefold() or family.casefold() in requested.casefold()
            )[:8]
            suffix = f' Available close matches: {", ".join(suggestions)}.' if suggestions else ''
            raise ToolExecutionError(
                f'Target font {requested!r} is not available on this system; choose or upload another font.' + suffix
            )
        requested = installed_by_name[requested.casefold()]
        colors = None
    elif normalized_action == 'replace_palette':
        if pages not in (None, '') or str(text_scope or 'all').strip().lower() != 'all':
            raise ToolExecutionError('pages/text_scope are supported for replace_fonts only')
        try:
            colors = normalize_color_map(color_map)
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc
        requested = None
    else:
        raise ToolExecutionError("action must be 'inspect', 'replace_fonts', or 'replace_palette'")

    os.makedirs(draft.root, exist_ok=True)
    handle, candidate = tempfile.mkstemp(prefix='presentation-', suffix='.pptx', dir=draft.root)
    os.close(handle)
    try:
        stats = rewrite_pptx(
            effective, candidate,
            source_font=source_font if normalized_action == 'replace_fonts' else None,
            target_font=requested,
            color_map=colors,
            pages=pages if normalized_action == 'replace_fonts' else None,
            text_scope=text_scope if normalized_action == 'replace_fonts' else 'all',
        )
        if normalized_action == 'replace_fonts':
            from lazymind.chat.engine.tools.file_resources.portable_fonts import portable_font_faces
            from lazymind.chat.engine.tools.file_resources.pptx_font_embedding import embed_pptx_file
            family, records = portable_font_faces(requested, allow_font_download)
            stats['embedded_fonts'] = embed_pptx_file(candidate, family, records)
            stats['edit_mode'] = 'sparse_patch'
            stats['regenerated_pages'] = []
        os.replace(candidate, draft.draft_path)
    except (OSError, ValueError) as exc:
        try:
            os.unlink(candidate)
        except FileNotFoundError:
            pass
        raise ToolExecutionError(str(exc)) from exc
    artifact = _publish_attachment_edit(draft, source_tool='edit_presentation')
    return {
        'status': 'ok', 'action': normalized_action,
        'source_filename': os.path.basename(matched),
        'original_unchanged': True,
        **stats, **artifact,
    }


@fc_register(host_file='NONE')
def find_user_attachment(filename: str, turn: Optional[int] = None) -> Dict[str, Any]:
    """Return path/url of a user-uploaded attachment without parsing it.

    Prefer this over read_user_attachment when you only need the file location: knowledge
    upload, image editing, workflows, vision_extractor, or passing a path to other tools.
    Does not run OCR or vision description (fast).

    Args:
        filename (str): The filename (basename) or display name of the attachment to locate.
            For intra-turn duplicates use the deduplicated name (e.g. report-1.pdf).
        turn (int): Optional. The conversation turn number. Same semantics as
            read_user_attachment: 1-based for historical turns, or omit to search
            current turn first then historical turns newest-first.

    Returns:
        A dict with 'url' (signed HTTP URL from Go, preferred) and 'path' (local absolute path,
        fallback). For knowledge.document.upload, pass the local 'path' as files[].path;
        neither 'url' nor the reading-only 'file_id' is an upload source. Other tools may
        accept 'url' according to their own schema.
    """
    matched, err = _resolve_attachment(filename, turn)
    if err:
        raise ToolExecutionError(f'Attachment not found: {err}')
    is_remote = str(matched or '').lower().startswith(('http://', 'https://'))
    if not is_remote:
        matched = _materialize_local_path(matched)
    if not is_remote and not os.path.exists(matched):
        raise ToolExecutionError(
            f"Attachment '{os.path.basename(matched)}' was found in the index but is no longer on disk."
        )

    signed_url = None if is_remote else _sign_static_file_url(matched)

    display_name = os.path.basename(urlparse(matched).path) if is_remote else os.path.basename(matched)
    result: Dict[str, Any] = {
        'status': 'ok',
        'filename': display_name or matched,
        'path': matched,
    }
    if signed_url:
        result['url'] = signed_url
    else:
        result['url'] = matched
        if not is_remote:
            result['message'] = 'Signed URL unavailable; use the local path instead.'
    if str(matched).split('?', 1)[0].lower().endswith('.pdf'):
        try:
            from lazymind.chat.engine.tools.file_resources.store import FileResourceStore, workspace_for_request
            store = FileResourceStore(workspace_for_request())
            manifest = store.find_by_source_path(matched) or store.find_by_display_name(
                result['filename']
            )
            if manifest:
                result['file_id'] = manifest.get('file_id')
        except Exception:
            pass
    return result


def find_artifact(slot: str, sort_order: Optional[int] = None) -> Dict[str, Any]:
    """Return the accessible URL or local path of a workflow artifact.

    Analogous to find_user_attachment but for workflow step outputs.
    Reads session_id and workflow_id from agentic_config (same as save_artifacts / get_artifact).

    Args:
        slot (str): The slot id to look up (e.g. 'image_output').
        sort_order (int): Optional 1-based display position for list-slot artifacts.
            Omit for single-slot artifacts.

    Returns:
        A dict with 'url' (signed HTTP URL, preferred) and 'path' (local absolute path,
        fallback). Pass 'url' to image tools when available.
    """
    import lazyllm
    try:
        cfg: Dict[str, Any] = lazyllm.globals.get('agentic_config') or {}
    except Exception:
        cfg = {}

    session_id: str = cfg.get('workflow_session_id', '')
    if not session_id:
        raise ToolExecutionError(
            'No active workflow session was found in agentic_config; workflow_session is required.'
        )

    ctx = get_context()
    if ctx is None:
        raise ToolExecutionError(
            'find_artifact requires an active SubAgent context.'
        )
    result_dict = get_artifact(slot, sort_order=sort_order)

    if result_dict.get('status') != 'ok':
        return result_dict

    artifacts = result_dict.get('artifacts') or []
    artifact = artifacts[0] if artifacts and isinstance(artifacts[0], dict) else {}
    value = artifact.get('value') or {}
    if isinstance(value, str):
        try:
            import json as _json
            value = _json.loads(value)
        except Exception:
            value = {}

    signed_url: Optional[str] = None
    if isinstance(value.get('url'), str) and value.get('url'):
        signed_url = value['url']

    path: Optional[str] = (
        result_dict.get('path')
        or value.get('path')
        or value.get('url')
    )
    if not path or not isinstance(path, str):
        raise ToolExecutionError(f"Artifact '{slot}' has no resolvable path.")

    if not path.lower().startswith(('http://', 'https://', '/static-files/')):
        path = _materialize_local_path(path)

    # Re-sign local paths when the slots API did not already provide a URL.
    if not signed_url:
        signed_url = _sign_static_file_url(path)

    out: Dict[str, Any] = {
        'status': 'ok',
        'slot': slot,
        'path': path,
    }
    if sort_order is not None:
        out['sort_order'] = sort_order
    if signed_url:
        out['url'] = signed_url
    else:
        out['url'] = path
        out['message'] = 'Signed URL unavailable; use the local path instead.'
    return out
