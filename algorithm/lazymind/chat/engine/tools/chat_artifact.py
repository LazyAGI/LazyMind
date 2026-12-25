from __future__ import annotations

import json
import hashlib
import os
import shutil
import tempfile
import unicodedata
import uuid
from pathlib import Path
from typing import Any, Dict, Literal, Optional
from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.agent.base import _write_agent_data
from .host_file_resolution import FileResolution, open_input_file
from .host_access_guard import get_host_access_guard
from .workspace_context import get_workspace_permission_context
from .conversation_workspace import (
    _CHAT_FILE_DIRECTORY, _scope_hash, _current_artifact_scope, _resolve_workspace_path, pptx_storage_path,
)

_MAX_ARTIFACT_BYTES = 2 * 1024 * 1024


def _safe_filename(filename: str, content_type: str) -> str:
    name = str(filename or '').strip()
    if (not name or name in {'.', '..'} or '/' in name or '\\' in name
            or os.path.basename(name) != name):
        raise ToolExecutionError(
            'filename must be a plain file name without a directory path'
        )
    if len(name) > 255 or any(unicodedata.category(char) == 'Cc' for char in name):
        raise ToolExecutionError('filename is invalid or too long')
    if content_type in {'text', 'json'} and '.' not in name:
        name += '.json' if content_type == 'json' else '.txt'
    return name


def _normalize_caption(caption: Optional[str]) -> Optional[str]:
    normalized = str(caption).strip() if caption else None
    if normalized and len(normalized) > 2000:
        raise ToolExecutionError('caption exceeds the 2000 character limit')
    return normalized


def _preview_group(value: Optional[str]) -> Optional[str]:
    if value is None:
        return None
    if not isinstance(value, str) or not value.strip() or len(value.strip()) > 255:
        raise ToolExecutionError('preview_group must be a non-empty string of at most 255 characters')
    return value.strip()


def _published_file_directory(user_id: str, conversation_id: str, artifact_id: str) -> str:
    workspace_root = os.path.realpath(
        os.environ.get('LAZYMIND_SUBAGENT_WORKSPACE')
        or os.environ.get('LAZYMIND_AGENTIC_WORKSPACE')
        or '/data/subagent',
    )
    return os.path.join(
        workspace_root,
        _CHAT_FILE_DIRECTORY,
        _scope_hash(user_id),
        _scope_hash(conversation_id),
        artifact_id,
    )


def _resolve_source_file(path: str, user_id: str, conversation_id: str) -> str:
    raw_path = str(path or '').strip()
    if not raw_path:
        raise ToolExecutionError('path is required')
    guard = get_host_access_guard()
    if guard is not None:
        guard.validate()
        source = raw_path
    else:
        _, source = _resolve_workspace_path(raw_path, user_id, conversation_id)
    if not os.path.isfile(source):
        raise ToolExecutionError(
            f'path must point to an existing regular file, got {path!r}.'
        )
    return source


def _file_markdown(filename: str, artifact_id: str) -> str:
    return f'[{filename}](file_id:{artifact_id})'


def _artifact_metadata(
    encoded_value: bytes,
    change_summary: Optional[str],
    logical_key: Optional[str],
) -> Dict[str, Any]:
    summary = str(change_summary).strip() if change_summary else None
    key = str(logical_key).strip() if logical_key else None
    if summary and len(summary) > 2000:
        raise ToolExecutionError('change_summary exceeds the 2000 character limit')
    if key and len(key) > 255:
        raise ToolExecutionError('logical_key exceeds the 255 character limit')
    return {
        'schema_version': 2,
        'publication': 'published',
        'change_summary': summary,
        'logical_key': key,
        'content_hash': f'sha256:{hashlib.sha256(encoded_value).hexdigest()}',
        'size': len(encoded_value),
        'idempotency_key': str(uuid.uuid4()),
    }


def resolve_chat_artifact(arguments):
    permission = get_workspace_permission_context()
    files = FileResolution(default_root=permission.cwd if permission else None)
    if arguments.get('content_type') == 'file':
        arguments['content'] = files.local(arguments.get('content'))
    return files.finish(arguments)


@fc_register(host_file=resolve_chat_artifact)
def save_chat_artifact(
    filename: str,
    content: Any,
    content_type: Literal['text', 'json', 'file'] = 'text',
    caption: Optional[str] = None,
    change_summary: Optional[str] = None,
    logical_key: Optional[str] = None,
    preview_group: Optional[str] = None,
) -> Dict[str, Any]:
    """Save a downloadable artifact produced in the current main-chat turn.

    Text and JSON values are stored directly. For any other generated attachment, use
    ``content_type='file'`` and pass its main-Agent workspace path as ``content``. Call
    once for each requested artifact. Text and JSON results also include a relative
    ``workspace_path`` that can be passed to another tool, such as a mail attachment.
    This does not create a SubAgent task.

    After a successful call, mention the saved file in the final answer by copying
    ``file_markdown`` verbatim so the filename appears as a downloadable Markdown
    link, for example ``[notes.txt](file_id:...)``. Do not paste workspace paths,
    unsigned URLs, or a bare filename without that link.

    Args:
        filename: Download filename, for example ``notes.txt``. Directory paths are rejected.
        content: Text, a JSON-compatible value, or a workspace path for a file artifact.
        content_type: Exactly one of ``text``, ``json``, or ``file``. Images and
            other binary attachments use ``file`` with a local path inside the
            current main-Agent workspace. ``image`` is not a valid value here.
        caption: Optional short human-readable description.
        preview_group: Explicit identity of one visual work within this reply. When publishing
            the same diagram in HTML, SVG or image formats, pass the same unique group to each
            save call; the UI auto-displays one format, preferring HTML, and keeps all file links.
            Use different groups for independent diagrams, even when their filenames match.
            Omit for standalone outputs. This does not merge files or their revision histories.
    """
    normalized_type = str(content_type or 'text').strip().lower()
    if normalized_type not in {'text', 'json', 'file'}:
        raise ToolExecutionError("content_type must be 'text', 'json', or 'file'")
    safe_name = _safe_filename(filename, normalized_type)
    normalized_caption = _normalize_caption(caption)
    group = _preview_group(preview_group)
    if normalized_type == 'file':
        return save_chat_file(
            safe_name, str(content or ''), normalized_caption,
            change_summary=change_summary, logical_key=logical_key, preview_group=group,
        )
    if normalized_type == 'json':
        value = {'data': content}
    else:
        text = str(content if content is not None else '')
        value = {'text': text}
    if group:
        value['preview_group'] = group
    # Measure the actual event value rather than only the raw content: JSON escaping
    # can make the persisted payload larger than its source string.
    encoded_value = json.dumps(
        value, ensure_ascii=False, separators=(',', ':'),
    ).encode('utf-8')
    if len(encoded_value) > _MAX_ARTIFACT_BYTES:
        raise ToolExecutionError('artifact content exceeds the 2 MiB limit')
    metadata = _artifact_metadata(encoded_value, change_summary, logical_key)

    artifact_id = str(uuid.uuid4())
    user_id, conversation_id = _current_artifact_scope()
    # Tool results are model-facing locators, so keep their separator stable
    # across hosts while the resolver maps them to the native filesystem.
    workspace_path = f'.generated_artifacts/{artifact_id}/{safe_name}'
    _, mirrored_path = _resolve_workspace_path(workspace_path, user_id, conversation_id)
    mirrored_dir = os.path.dirname(mirrored_path)
    temporary = os.path.join(mirrored_dir, f'.{uuid.uuid4().hex[:8]}.tmp')
    mirrored_bytes = (
        str(content if content is not None else '').encode('utf-8')
        if normalized_type == 'text'
        else json.dumps(content, ensure_ascii=False, indent=2).encode('utf-8')
    )
    os.makedirs(mirrored_dir, exist_ok=False)
    try:
        with open(temporary, 'xb') as handle:
            handle.write(mirrored_bytes)
        os.replace(temporary, mirrored_path)
        _write_agent_data(
            'artifact_created',
            artifact_id=artifact_id,
            filename=safe_name,
            content_type=normalized_type,
            value=value,
            caption=normalized_caption,
            **metadata,
        )
    except Exception:
        shutil.rmtree(mirrored_dir, ignore_errors=True)
        raise
    return {
        'artifact_id': artifact_id,
        'filename': safe_name,
        'content_type': normalized_type,
        'workspace_path': workspace_path,
        'file_markdown': _file_markdown(safe_name, artifact_id),
        'message': (
            f"Saved downloadable artifact '{safe_name}'. Pass workspace_path to another "
            'tool when it needs the generated file, including MailToolkit_compose_draft.'
        ),
    }


def save_chat_file(
    filename: str,
    path: str,
    caption: Optional[str],
    artifact_id: Optional[str] = None,
    replace_existing: bool = False,
    change_summary: Optional[str] = None,
    logical_key: Optional[str] = None,
    preview_group: Optional[str] = None,
) -> Dict[str, Any]:
    filename = _safe_filename(filename, 'file')
    group = _preview_group(preview_group)
    user_id, conversation_id = _current_artifact_scope()
    source = _resolve_source_file(path, user_id, conversation_id)
    artifact_id = artifact_id or str(uuid.uuid4())
    destination_dir = _published_file_directory(user_id, conversation_id, artifact_id)
    destination = (
        pptx_storage_path(destination_dir, filename)
        if filename.lower().endswith('.pptx') else os.path.join(destination_dir, filename)
    )
    # The adjacent temporary basename fits wherever the short PPTX storage name fits.
    temporary = os.path.join(destination_dir, f'.{uuid.uuid4().hex[:8]}')
    created_directory = False
    created_temporary = False

    try:
        if replace_existing:
            os.makedirs(destination_dir, exist_ok=True)
        else:
            os.makedirs(destination_dir, exist_ok=False)
            created_directory = True
        with open_input_file(source) as incoming, open(temporary, 'xb') as outgoing:
            created_temporary = True
            shutil.copyfileobj(incoming, outgoing)
        os.replace(temporary, destination)
        size = os.path.getsize(destination)
        value = {'filename': filename, 'path': destination, 'size': size}
        if group:
            value['preview_group'] = group
        metadata = _artifact_metadata(
            json.dumps(value, ensure_ascii=False, separators=(',', ':')).encode('utf-8'),
            change_summary, logical_key,
        )
        _write_agent_data(
            'artifact_created',
            artifact_id=artifact_id,
            filename=filename,
            content_type='file',
            value=value,
            caption=caption,
            replace_existing=replace_existing,
            **metadata,
        )
    except Exception:
        if created_temporary:
            try:
                os.unlink(temporary)
            except FileNotFoundError:
                pass
        if created_directory:
            shutil.rmtree(destination_dir, ignore_errors=True)
        raise

    return {
        'artifact_id': artifact_id,
        'filename': filename,
        'content_type': 'file',
        'size': size,
        'file_markdown': _file_markdown(filename, artifact_id),
        'message': f"Saved downloadable artifact '{filename}'.",
    }


def _resolve_presentation_copy(arguments):
    files = FileResolution()
    arguments['file_path'] = files.local(arguments['file_path'], 'write')
    return files.finish(arguments)


@fc_register(host_file=_resolve_presentation_copy)
def save_presentation_copy(artifact_id: str, file_path: str) -> Dict[str, Any]:
    """Save a published chat PPTX to a new file only when the user requests local delivery.

    Use the artifact_id returned by edit_presentation and a .pptx file_path in an existing
    directory. Relative paths use the current workspace. Keep the chat download available
    if permission is denied or the file already exists. Never retry via shell.
    """
    guard = get_host_access_guard()
    if not guard or not any(t.path == file_path and t.operation == 'write' for t in guard.targets):
        raise ToolExecutionError('Saving a local copy requires workspace write authorization.')
    target = Path(file_path)
    if target.suffix.lower() != '.pptx' or ':' in target.name:
        raise ToolExecutionError('Choose a new .pptx filename.')
    try:
        key = str(uuid.UUID(artifact_id))
    except ValueError as exc:
        raise ToolExecutionError('Use the artifact_id returned by edit_presentation.') from exc
    directory = Path(_published_file_directory(*_current_artifact_scope(), key))
    sources = [p for p in directory.glob('*') if p.suffix.lower() == '.pptx' and p.is_file()]
    if len(sources) != 1:
        raise ToolExecutionError('Expected one published PPTX in this conversation.')
    guard.validate()
    if not target.parent.is_dir():
        raise ToolExecutionError('Choose an existing destination folder.')
    if target.exists():
        raise ToolExecutionError('The destination already exists. Choose a different filename.')
    with open_input_file(str(sources[0])) as source:
        fd, temporary = tempfile.mkstemp(dir=target.parent, prefix='')
        try:
            with os.fdopen(fd, 'wb') as stream:
                shutil.copyfileobj(source, stream)
                size = stream.tell()
            guard.validate()
            # Both operations fail if another writer created the destination.
            if os.name == 'nt':
                os.rename(temporary, target)
            else:
                os.link(temporary, target)
        finally:
            Path(temporary).unlink(missing_ok=True)
    return {'file_path': file_path, 'size': size, 'artifact_id': key}
