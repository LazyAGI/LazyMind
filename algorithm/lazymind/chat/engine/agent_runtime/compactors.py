from __future__ import annotations

import hashlib
import json
import os
import re
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable, Optional

from lazymind.config import config

from .active_context import classify_special_tool, content_sha256
from .context_estimator import estimate_tokens

_ERROR_LINE = re.compile(
    r'(error|exception|traceback|failed|fatal|panic|assert)',
    re.IGNORECASE,
)
_EXIT_CODE = re.compile(r'(?:exit(?:\s*code)?|return(?:ed)?\s*code|status)\s*[:=]?\s*(-?\d+)', re.I)
_URL = re.compile(r'https?://[^\s\'"<>]+', re.IGNORECASE)
_IMAGE_TOOLS = {'image_generator', 'image_editor'}


@dataclass(frozen=True)
class ToolCompactionPlan:
    content: str
    compactor: str
    before_tokens: int
    after_tokens: int
    spill_path: str = ''
    spill_bytes: int = 0
    spill_text: str = ''


def _as_text(content: Any) -> str:
    if content is None:
        return ''
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = []
        for part in content:
            if isinstance(part, dict):
                parts.append(str(part.get('text') or part.get('content') or part))
            else:
                parts.append(str(part))
        return '\n'.join(parts)
    if isinstance(content, dict):
        try:
            return json.dumps(content, ensure_ascii=False, indent=2, default=str)
        except (TypeError, ValueError):
            return str(content)
    return str(content)


def _observation_value(observation: Any) -> Any:
    if not isinstance(observation, dict) or observation.get('version') != 1:
        return None
    if observation.get('ok') is False:
        return None
    return observation.get('value')


def _structured_payload(content: Any, observation: Any = None) -> Any:
    observed = _observation_value(observation)
    if isinstance(observed, (dict, list)):
        return observed
    if isinstance(content, (dict, list)):
        return content
    text = _as_text(content)
    stripped = text.strip()
    if not stripped or stripped[0] not in '{[':
        return None
    try:
        return json.loads(stripped)
    except (TypeError, ValueError):
        return None


def _result_payload(parsed: Any) -> dict[str, Any]:
    current = parsed
    if isinstance(current, dict) and current.get('ok') is True and 'value' in current:
        current = current.get('value')
    if not isinstance(current, dict):
        return {}
    result = current.get('result')
    return result if isinstance(result, dict) else current


def _file_result_details(tool_name: str, content: Any, observation: Any = None) -> dict[str, Any]:
    if _classify(tool_name) != 'file':
        return {}
    parsed = _structured_payload(content, observation)
    payload = _result_payload(parsed)
    if not payload:
        return {}
    locator = (
        payload.get('target')
        or payload.get('file_id')
        or payload.get('filepath')
        or payload.get('path')
        or payload.get('file')
        or payload.get('filename')
    )
    if not locator:
        return {}
    body = ''
    for key in ('text', 'content', 'body'):
        if isinstance(payload.get(key), str):
            body = payload[key]
            break
    return {
        'locator': str(locator),
        'offset': payload.get('offset', payload.get('start_line')),
        'end_line': payload.get('end_line'),
        'next_offset': payload.get('next_offset'),
        'total_lines': payload.get('total_lines'),
        'eof': payload.get('eof'),
        'line_unit': payload.get('line_unit'),
        'truncated_lines': payload.get('truncated_lines', []),
        'body': body,
    }


def _head_tail(text: str, head: int = 600, tail: int = 400) -> str:
    if len(text) <= head + tail + 80:
        return text
    omitted = len(text) - head - tail
    return f'{text[:head]}\n...[{omitted} chars omitted]...\n{text[-tail:]}'


def _pick_error_lines(text: str, limit: int = 8) -> list[str]:
    lines = []
    for line in text.splitlines():
        if _ERROR_LINE.search(line):
            lines.append(line.strip())
            if len(lines) >= limit:
                break
    return lines


def _drop_artifact_bodies(payload: Any) -> Any:
    if isinstance(payload, list):
        return [_drop_artifact_bodies(item) for item in payload]
    if not isinstance(payload, dict):
        return payload
    skipped = {'text', 'content', 'body', 'data', 'value', 'markdown', 'html'}
    cleaned: dict[str, Any] = {}
    for key, item in payload.items():
        lowered = str(key).lower()
        if lowered in skipped and isinstance(item, (str, dict, list)):
            if lowered == 'value' and isinstance(item, dict):
                cleaned[key] = {
                    nested_key: nested
                    for nested_key, nested in item.items()
                    if str(nested_key).lower() not in {'text', 'content', 'body', 'data', 'markdown'}
                }
            continue
        cleaned[key] = _drop_artifact_bodies(item)
    return cleaned


def compact_skill_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    payload = _result_payload(_structured_payload(content, observation))
    name = str(payload.get('skill_key') or payload.get('name') or '')
    if not name or payload.get('status') not in (None, '', 'ok'):
        return _as_text(content), 'skill_unmodified'
    body = payload.get('content')
    digest = content_sha256(body) if isinstance(body, str) else str(payload.get('hash') or '')
    args = {'name': name}
    if tool_name in ('read_reference', 'read_skill_resource'):
        if not payload.get('rel_path'):
            return _as_text(content), 'skill_unmodified'
        args['rel_path'] = payload['rel_path']
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name}',
        f'Name: {name}',
        f'Path: {payload.get("path") or payload.get("rel_path") or ""}',
        f'Hash: {digest}',
        f'Reload with {tool_name}({json.dumps(args, ensure_ascii=False)}) before using these instructions.',
    ]
    if payload.get('spill_path'):
        lines.append(f'Spill: {payload["spill_path"]}')
    return '\n'.join(lines), 'skill_locator'


def compact_artifact_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    parsed = _structured_payload(content, observation)
    payload = _drop_artifact_bodies(parsed) if parsed is not None else {}
    if not isinstance(payload, dict):
        payload = {'tool': tool_name}
    key = (
        payload.get('key')
        or payload.get('slot')
        or ((payload.get('results') or [{}])[0].get('key') if isinstance(payload.get('results'), list) else '')
        or ''
    )
    path = payload.get('path') or payload.get('locator') or ''
    revision = payload.get('revision') or payload.get('seq') or payload.get('sort_order') or ''
    total_lines = payload.get('total_lines')
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name or "artifact"}',
        f'Key: {key}',
        f'Path: {path}',
        f'Revision: {revision}',
    ]
    if total_lines is not None:
        lines.append(f'Total lines: {total_lines}')
    if payload.get('start_line') is not None or payload.get('end_line') is not None:
        lines.append(f'Range: {payload.get("start_line")}-{payload.get("end_line")}')
    lines.append('Artifact body lives in the workspace; locator only.')
    return '\n'.join(lines), 'file_locator'


def _classify(tool_name: str) -> str:
    special = classify_special_tool(tool_name)
    if special:
        return special
    name = str(tool_name or '').strip().lower()
    if name in _IMAGE_TOOLS:
        return 'image'
    if not name:
        return 'generic'
    if any(token in name for token in (
        'run_script', 'run_skill_script', 'shell', 'terminal', 'bash', 'execute_command', 'cmd',
    )):
        return 'shell'
    if any(token in name for token in (
        'url_fetch', 'web_search', 'kb_search', 'kb_tmp_search', 'kb_keyword',
        'academic_search', 'search_provider', 'search_in_files', 'grep', 'glob',
    )) or name.endswith('_search') or 'search' in name:
        return 'search'
    if any(token in name for token in (
        'read', 'read_file_resource', 'read_user_attachment', 'feishuwikifs_read', 'cat_file',
    )) or name.endswith('_read') or name.endswith('.read') or name == 'read' \
            or name.endswith('_read_file') or name.endswith('_read_with_references'):
        return 'file'
    if 'read' in name and any(token in name for token in ('file', 'fs', 'local', 'attachment')):
        return 'file'
    return 'generic'


def compact_shell_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    text = _as_text(content)
    parsed = _structured_payload(content, observation)
    command = ''
    exit_code = ''
    body = text
    if isinstance(parsed, dict):
        command = str(
            parsed.get('command')
            or parsed.get('cmd')
            or parsed.get('script')
            or ((parsed.get('result') or {}) if isinstance(parsed.get('result'), dict) else {}).get('command')
            or ''
        )
        for key in ('exit_code', 'returncode', 'status', 'code'):
            if key in parsed and parsed[key] is not None:
                exit_code = str(parsed[key])
                break
        for key in ('stdout', 'stderr', 'output', 'result', 'msg'):
            value = parsed.get(key)
            if isinstance(value, str) and value.strip():
                body = value
                break
            if isinstance(value, dict):
                nested = value.get('stdout') or value.get('output') or value.get('content')
                if isinstance(nested, str) and nested.strip():
                    body = nested
                    break
    if not exit_code:
        match = _EXIT_CODE.search(text)
        if match:
            exit_code = match.group(1)
    errors = _pick_error_lines(body)
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name or "shell"}',
    ]
    if command:
        lines.append(f'Command: {command}')
    if exit_code != '':
        lines.append(f'Result: exit code {exit_code}')
    if errors:
        lines.append('Key errors:')
        lines.extend(f'- {item}' for item in errors[:5])
    lines.append('Output excerpt:')
    lines.append(_head_tail(body, head=500, tail=400))
    return '\n'.join(lines), 'shell'


def compact_file_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    text = _as_text(content)
    details = _file_result_details(tool_name, content, observation)
    locator = details.get('locator', '')
    offset = details.get('offset')
    end_line = details.get('end_line')
    next_offset = details.get('next_offset')
    total_lines = details.get('total_lines')
    eof = details.get('eof')
    body = details.get('body') or text
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name or "file"}',
    ]
    if locator:
        lines.append(f'Target: {locator}')
    if offset is not None or end_line is not None or total_lines is not None:
        lines.append(
            f'Read range: offset={offset if offset is not None else "?"} '
            f'end={end_line if end_line is not None else "?"} '
            f'total_lines={total_lines if total_lines is not None else "?"}'
        )
    if eof is not None:
        lines.append(f'EOF: {bool(eof)}')
    if details.get('line_unit'):
        lines.append(f'Line unit: {details["line_unit"]}')
    if details.get('truncated_lines'):
        lines.append(f'Clipped physical lines: {details["truncated_lines"]}. '
                     'Their omitted suffixes require authorized bounded Shell extraction; '
                     'next_offset only reads later physical lines.')
    if next_offset is not None:
        reader, argument = ('read', 'file_path') if tool_name == 'read' else ('read_file_resource', 'target')
        payload = _result_payload(_structured_payload(content, observation))
        view = ''
        if tool_name == 'read' and isinstance(payload, dict):
            if payload.get('read_argument') == 'path':
                argument = 'path'
            if payload.get('view') == 'text':
                view = ", view='text'"
        lines.append(f'Continue with {reader}({argument}={locator!r}, offset={next_offset}{view}).')
    lines.append('Content excerpt:')
    lines.append(_head_tail(body, head=500, tail=300))
    return '\n'.join(lines), 'file_locator' if locator else 'file'


def compact_search_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    text = _as_text(content)
    parsed = _structured_payload(content, observation)
    query = ''
    urls: list[str] = []
    snippets: list[str] = []
    if isinstance(parsed, dict):
        query = str(
            parsed.get('query')
            or parsed.get('keyword')
            or parsed.get('q')
            or ((parsed.get('result') or {}) if isinstance(parsed.get('result'), dict) else {}).get('query')
            or ''
        )
        candidates = []
        for key in ('results', 'items', 'documents', 'matches', 'hits'):
            value = parsed.get(key)
            if isinstance(value, list):
                candidates = value
                break
        result = parsed.get('result')
        if not candidates and isinstance(result, dict):
            for key in ('results', 'items', 'documents', 'matches', 'hits'):
                value = result.get(key)
                if isinstance(value, list):
                    candidates = value
                    break
            for key in ('text', 'content', 'final_url'):
                if isinstance(result.get(key), str) and result[key].strip():
                    snippets.append(result[key].strip()[:400])
        for item in candidates[:5]:
            if isinstance(item, dict):
                title = str(item.get('title') or item.get('name') or item.get('path') or '')
                if tool_name == 'grep' and parsed.get('view') == 'text' and type(item.get('text_offset')) is int:
                    title = f"read(path={title!r}, offset={item['text_offset']}, view='text')"
                url = str(item.get('url') or item.get('link') or item.get('href') or '')
                snippet = str(
                    item.get('snippet')
                    or item.get('content')
                    or item.get('text')
                    or item.get('summary')
                    or ''
                )
                if url:
                    urls.append(url)
                if title or snippet:
                    snippets.append(f'{title}: {snippet}'.strip(': ').strip()[:400])
            elif isinstance(item, str):
                snippets.append(item[:400])
    if not urls:
        urls = _URL.findall(text)[:5]
    if not snippets:
        snippets = [_head_tail(text, head=500, tail=200)]
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name or "search"}',
    ]
    if query:
        lines.append(f'Query: {query}')
    if urls:
        lines.append('Sources:')
        lines.extend(f'- {url}' for url in urls[:5])
    lines.append('Top snippets:')
    lines.extend(f'- {snippet}' for snippet in snippets[:5])
    return '\n'.join(lines), 'search'


def _image_result_metadata(tool_name: str, content: Any, observation: Any = None) -> list[str]:
    if str(tool_name or '').strip().lower() not in _IMAGE_TOOLS:
        return []
    if isinstance(observation, dict) and observation.get('ok') is False and observation.get('error'):
        return ['Image tool failure (no successful output is confirmed):',
                json.dumps({'ok': False, 'error': observation['error']}, ensure_ascii=False)]
    parsed = _structured_payload(content, observation)
    if not isinstance(parsed, dict):
        return []
    payload = _result_payload(parsed)
    # Keep exact locators, never a head/tail excerpt of signed URLs. Prompts and
    # provider metadata can be much longer than the actual image result.
    fields = ('local_path', 'image_url', 'image_markdown')
    evidence = {key: payload[key] for key in ('ok', 'success', 'status', 'error', 'message', 'msg') if key in payload}
    for key in ('ok', 'error'):
        if key in parsed:
            evidence[key] = parsed[key]
    if isinstance(observation, dict) and observation.get('ok') is False:
        evidence['ok'] = False
    failed = evidence.get('ok') is False or evidence.get('success') is False or bool(evidence.get('error'))
    if not failed:
        evidence.update({key: payload[key] for key in fields if isinstance(payload.get(key), str)})
        images = payload.get('images')
        if isinstance(images, list):
            evidence['images'] = [
                {key: item[key] for key in fields if isinstance(item.get(key), str)}
                for item in images if isinstance(item, dict)
            ]
    if not evidence:
        return []
    return ['Image tool evidence (copy output links exactly; do not invent file_id references):',
            json.dumps(evidence, ensure_ascii=False, separators=(',', ':'))]


def compact_image_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    metadata = _image_result_metadata(tool_name, content, observation)
    if not metadata:
        # Unknown/failed result formats must not lose their diagnostic content.
        return _as_text(content), 'noop'
    return '\n'.join(['[Earlier tool result compacted]', f'Tool: {tool_name}', *metadata]), 'image'


def compact_generic_result(tool_name: str, content: Any, observation: Any = None) -> tuple[str, str]:
    _ = observation
    text = _as_text(content)
    if len(text) <= 1200:
        return text, 'generic'
    lines = [
        '[Earlier tool result compacted]',
        f'Tool: {tool_name or "tool"}',
        f'Original length: {len(text)} chars',
        'Excerpt:',
        _head_tail(text, head=500, tail=400),
    ]
    return '\n'.join(lines), 'generic'


_COMPACTORS: dict[str, Callable[[str, Any, Any], tuple[str, str]]] = {
    'image': compact_image_result,
    'shell': compact_shell_result,
    'file': compact_file_result,
    'search': compact_search_result,
    'skill': compact_skill_result,
    'artifact': compact_artifact_result,
    'generic': compact_generic_result,
}


def compact_tool_result(
    tool_name: str,
    content: Any,
    observation: Any = None,
) -> tuple[str, str, int, int]:
    """Return compacted content, compactor id, before tokens, after tokens."""
    before = estimate_tokens(_as_text(content))
    kind = _classify(tool_name)
    compacted, compactor = _COMPACTORS[kind](tool_name, content, observation)
    after = estimate_tokens(compacted)
    if kind in ('skill', 'artifact'):
        return compacted, compactor, before, after
    if after >= before:
        # Keep original when compaction does not help.
        return _as_text(content), 'noop', before, before
    return compacted, compactor, before, after


def tool_result_utf8_size(content: Any) -> int:
    return len(_as_text(content).encode('utf-8', errors='replace'))


def spill_threshold_bytes() -> int:
    return max(1, int(config['context_compression_spill_bytes']))


def is_oversized_tool_result(content: Any, threshold: Optional[int] = None) -> bool:
    limit = spill_threshold_bytes() if threshold is None else max(1, int(threshold))
    return tool_result_utf8_size(content) > limit


def _spill_filename(tool_name: str, content: str) -> str:
    safe = re.sub(r'[^A-Za-z0-9_.-]+', '_', tool_name or 'tool').strip('._')[:80]
    digest = hashlib.sha256(content.encode('utf-8', errors='replace')).hexdigest()[:16]
    return f'{safe or "tool"}_{digest}.txt'


def _is_browser_tool(tool_name: str) -> bool:
    normalized = str(tool_name or '').strip().lower()
    return normalized.startswith(('mcp_browser_', 'browser_', 'browser.'))


def _browser_json_envelope(text: str) -> tuple[str, Any, str] | None:
    """Parse the JSON object embedded in an MCP browser text response."""
    if not text:
        return None
    start = text.find('{')
    if start < 0:
        return None
    try:
        payload, consumed = json.JSONDecoder().raw_decode(text[start:])
    except (TypeError, ValueError, json.JSONDecodeError):
        return None
    if not isinstance(payload, dict):
        return None
    return text[:start], payload, text[start + consumed:]


def _format_browser_spill_text(tool_name: str, text: str) -> str:
    """Make browser snapshots searchable without changing their information."""
    if not _is_browser_tool(tool_name):
        return text
    envelope = _browser_json_envelope(text)
    if envelope is None:
        return text
    prefix, payload, suffix = envelope

    def render(value: Any, depth: int = 0) -> str:
        indent = '  ' * depth
        if isinstance(value, dict):
            entries = [
                f'{indent}  {json.dumps(key)}: {render(item, depth + 1)}'
                for key, item in value.items()
            ]
            return '{\n' + ',\n'.join(entries) + '\n' + indent + '}'
        if isinstance(value, list):
            # Keep each AX element (name + ref + role) on one searchable line.
            return '[\n' + ',\n'.join(
                indent + '  ' + json.dumps(item, ensure_ascii=False, separators=(',', ':'), default=str)
                for item in value
            ) + '\n' + indent + ']'
        return json.dumps(value, ensure_ascii=False, default=str)

    rendered = render(payload)
    return f'{prefix}{rendered}{suffix}'


def _browser_spill_metadata(tool_name: str, content: Any) -> list[str]:
    if not _is_browser_tool(tool_name):
        return []
    envelope = _browser_json_envelope(_as_text(content))
    if envelope is None:
        return []
    _prefix, payload, _suffix = envelope
    result = payload.get('result') if isinstance(payload.get('result'), dict) else payload
    if not isinstance(result, dict):
        return []
    lines = ['Browser result metadata:']
    for key in ('session_id', 'revision', 'url', 'title'):
        value = result.get(key)
        if value not in (None, ''):
            lines.append(f'- {key}: {value}')
    elements = result.get('elements')
    if isinstance(elements, list):
        lines.append(f'- element_count: {len(elements)}')
    for key in ('scroll', 'limitations'):
        if result.get(key):
            lines.append(f'- {key}: {json.dumps(result[key], ensure_ascii=False, default=str)}')
    page_state = result.get('page_state')
    if isinstance(page_state, dict):
        compact_state = json.dumps(
            page_state, ensure_ascii=False, separators=(',', ':'), default=str,
        )
        lines.append(f'- page_state: {compact_state}')
    return lines if len(lines) > 1 else []


def _spill_text_and_name(
    workspace: str,
    tool_name: str,
    content: Any,
    observation: Any = None,
) -> tuple[str, str]:
    """One invocation writes one file; file-resources reuse the full parsed.md."""
    text = _as_text(content)
    details = _file_result_details(tool_name, content, observation)
    payload = _result_payload(_structured_payload(content, observation))
    file_id = str(payload.get('file_id') or '')
    if not file_id.startswith('fr_'):
        locator = str(details.get('locator') or '')
        if locator.startswith('fr_'):
            file_id = locator
    if file_id.startswith('fr_') and workspace:
        parsed = os.path.join(workspace, 'file-resources', file_id, 'parsed.md')
        if os.path.isfile(parsed):
            try:
                full = Path(parsed).read_text(encoding='utf-8', errors='replace')
            except OSError:
                full = ''
            if full:
                return full, f'{file_id}.txt'
    text = _format_browser_spill_text(tool_name, text)
    return text, _spill_filename(tool_name, text)


def spill_tool_result_to_workspace(
    workspace: str,
    tool_name: str,
    content: Any,
    observation: Any = None,
) -> Optional[str]:
    root = os.path.realpath(str(workspace or ''))
    if not root:
        return None
    text, filename = _spill_text_and_name(root, tool_name, content, observation)
    return _write_spill(root, os.path.join('tool_spills', filename), text)


def _write_spill(root: str, rel_path: str, text: str) -> str:
    spill_dir = os.path.join(root, 'tool_spills')
    os.makedirs(spill_dir, exist_ok=True)
    path = os.path.join(root, rel_path)
    temporary = ''
    try:
        with tempfile.NamedTemporaryFile(
            mode='w',
            encoding='utf-8',
            dir=spill_dir,
            prefix='.spill-',
            suffix='.tmp',
            delete=False,
        ) as handle:
            temporary = handle.name
            handle.write(text)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, path)
    finally:
        if temporary and os.path.exists(temporary):
            os.unlink(temporary)
    return os.path.relpath(path, root)


def workspace_spill_uri(rel_path: str) -> str:
    """Return the model-facing URI for a result stored in a workspace spill file."""
    normalized = str(rel_path or '').replace(os.sep, '/')
    return f'workspace://{normalized}'


def format_spilled_tool_notice(
    tool_name: str,
    content: Any,
    rel_path: str,
    size_bytes: int,
    workspace: str = '',
    observation: Any = None,
) -> str:
    size_kb = size_bytes / 1024
    lines = [
        '[Large tool result offloaded to workspace]',
        f'Tool: {tool_name or "tool"}',
        f'File path: {workspace_spill_uri(rel_path)}',
        f'Size: {size_kb:.1f} KB',
        'Use read_file_resource(target="' + workspace_spill_uri(rel_path) + '", offset=1) '
        'to inspect evidence. Continue with the returned next_offset only if more evidence is needed. '
        'Omitting offset repeats the first window; turn is not a page number.',
    ]
    lines.extend(_browser_spill_metadata(tool_name, content))
    lines.extend(_image_result_metadata(tool_name, content, observation))
    lines.extend([
        'Excerpt:',
        _head_tail(_as_text(content), head=500, tail=300),
    ])
    return '\n'.join(lines)


def compact_or_spill_tool_result(
    tool_name: str,
    content: Any,
    *,
    observation: Any = None,
    workspace: Optional[str] = None,
    threshold: Optional[int] = None,
) -> tuple[str, str, int, int, str, int]:
    text = _as_text(content)
    before = estimate_tokens(text)
    size_bytes = tool_result_utf8_size(content)
    limit = spill_threshold_bytes() if threshold is None else max(1, int(threshold))
    if workspace and size_bytes > limit:
        try:
            rel_path = spill_tool_result_to_workspace(
                workspace, tool_name, content, observation,
            )
        except Exception:
            rel_path = None
        if rel_path:
            notice = format_spilled_tool_notice(tool_name, content, rel_path, size_bytes, workspace, observation)
            return notice, 'spill', before, estimate_tokens(notice), rel_path, size_bytes
    compacted, compactor, before_tokens, after_tokens = compact_tool_result(
        tool_name,
        content,
        observation,
    )
    return compacted, compactor, before_tokens, after_tokens, '', 0


def plan_tool_result_compaction(
    tool_name: str,
    content: Any,
    *,
    observation: Any = None,
    workspace: Optional[str] = None,
    threshold: Optional[int] = None,
) -> ToolCompactionPlan:
    text = _as_text(content)
    before = estimate_tokens(text)
    size_bytes = tool_result_utf8_size(content)
    limit = spill_threshold_bytes() if threshold is None else max(1, int(threshold))
    if workspace and size_bytes > limit:
        spill_text, filename = _spill_text_and_name(
            workspace, tool_name, content, observation,
        )
        rel_path = os.path.join('tool_spills', filename)
        spill_bytes = len(spill_text.encode('utf-8', errors='replace'))
        notice = format_spilled_tool_notice(tool_name, content, rel_path, spill_bytes, workspace, observation)
        after = estimate_tokens(notice)
        if after < before:
            return ToolCompactionPlan(
                notice,
                'spill',
                before,
                after,
                spill_path=rel_path,
                spill_bytes=spill_bytes,
                spill_text=spill_text,
            )
    compacted, compactor, before_tokens, after_tokens = compact_tool_result(
        tool_name,
        content,
        observation,
    )
    return ToolCompactionPlan(
        compacted, compactor, before_tokens, after_tokens,
    )


def commit_tool_result_plan(
    plan: ToolCompactionPlan,
    *,
    workspace: Optional[str] = None,
) -> ToolCompactionPlan:
    if plan.compactor != 'spill' or not plan.spill_path or not workspace:
        return plan
    _write_spill(os.path.realpath(workspace), plan.spill_path, plan.spill_text)
    return plan
