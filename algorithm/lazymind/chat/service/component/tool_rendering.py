from __future__ import annotations

import json
import re
from html import escape
from typing import Any

from lazymind.chat.engine.agent_runtime.env_redaction import redact_session_env_arguments
from .tool_render_templates import (
    KB_EMPTY_RESULT_MESSAGES,
    TOOL_RENDER_FALLBACKS,
    TOOL_RENDER_PROFILES,
)

_TOOL_PREVIEW_TAG = 'tp'
_TOOL_RESULT_PREVIEW_TAG = 'trp'
_TOOL_CALL_TAG = 'tool_call'
_TOOL_RESULT_TAG = 'tool_result'

_SEARCH_TOOL_RE = re.compile(
    r'^(?P<class_name>[A-Za-z0-9]+Search|WikipediaToolkit)_'
    r'(?P<method>search|get_content|get_contents|meta_search|meta_catalog)$'
)


def _humanize_search_brand(class_name: str) -> str:
    if class_name.endswith('Search'):
        stem = class_name[:-len('Search')]
    elif class_name.endswith('Toolkit'):
        stem = class_name[:-len('Toolkit')]
    else:
        stem = class_name
    stem = re.sub(r'([A-Z]+)([A-Z][a-z])', r'\1 \2', stem)
    return re.sub(r'([a-z0-9])([A-Z])', r'\1 \2', stem)


def _search_tool_match(tool_name: str) -> re.Match | None:
    for candidate in _tool_name_suffixes(tool_name):
        match = _SEARCH_TOOL_RE.fullmatch(candidate)
        if match:
            return match
    return None


def _render_tool_context(tool_name: str) -> tuple[str, dict[str, str]]:
    match = _search_tool_match(tool_name)
    if not match:
        return tool_name, {}
    brand = _humanize_search_brand(match.group('class_name'))
    method = match.group('method')
    return f'search_provider_{method}', {'brand': brand, 'method': method.replace('_', ' ')}


_REPRESENTATIVE_TOOL_ARGUMENTS = {
    name: profile['argument']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('argument')
}
_TOOL_CALL_PREVIEW_TEMPLATES = {
    name: profile['call']['en']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('call')
}
_ZH_TOOL_CALL_PREVIEW_TEMPLATES = {
    name: profile['call']['zh']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('call')
}
_TOOL_RESULT_PREVIEW_TEMPLATES = {
    name: profile['success']['en']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('success')
}
_ZH_TOOL_RESULT_PREVIEW_TEMPLATES = {
    name: profile['success']['zh']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('success')
}
_TOOL_RESULT_FAILURE_TEMPLATES = {
    name: profile['failure']['en']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('failure')
}
_ZH_TOOL_RESULT_FAILURE_TEMPLATES = {
    name: profile['failure']['zh']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('failure')
}
_TOOL_RESULT_APPROVAL_TEMPLATES = {
    name: profile['approval']['en']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('approval')
}
_ZH_TOOL_RESULT_APPROVAL_TEMPLATES = {
    name: profile['approval']['zh']
    for name, profile in TOOL_RENDER_PROFILES.items()
    if profile.get('approval')
}

_TOOL_CALL_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['call']['en']
_ZH_TOOL_CALL_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['call']['zh']
_TOOL_RESULT_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['success']['en']
_ZH_TOOL_RESULT_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['success']['zh']
_TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['failure']['en']
_ZH_TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['failure']['zh']
_TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['approval']['en']
_ZH_TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE = TOOL_RENDER_FALLBACKS['approval']['zh']
_KB_EMPTY_RESULT_MESSAGES = KB_EMPTY_RESULT_MESSAGES

_FALLBACK_REPRESENTATIVE_RESULT_KEYS = (
    'result',
    'content',
    'text',
    'reason',
    'message',
    'stdout',
    'stderr',
    'status',
    'path',
)

_FALLBACK_REPRESENTATIVE_ARGUMENT_KEYS = (
    'query',
    'keyword',
    'keywords',
    'url',
    'urls',
    'path',
    'file',
    'filename',
    'rel_path',
    'name',
    'title',
    'topic',
    'pattern',
    'target',
    'node_id',
    'id',
    'src',
    'dst',
    'text',
    'content',
)

_LOW_SIGNAL_ARGUMENT_KEYS = {
    'include_content',
    'include_metadata',
    'include_raw',
    'max_results',
    'limit',
    'top_k',
    'k',
    'page',
    'page_size',
    'offset',
}

_MAX_REPRESENTATIVE_RESULT_LENGTH = 200
_MAX_TOOL_RESULT_PREVIEW_LENGTH = 50
_MAX_SUCCESS_RESULT_NORMALIZATION_DEPTH = 6

_ZH_PREVIEW_RE = re.compile('[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]')


def _tool_name_suffixes(tool_name: str) -> list[str]:
    if not tool_name:
        return []
    parts = tool_name.split('_')
    return ['_'.join(parts[i:]) for i in range(len(parts))]


def _resolve_tool_key(tool_name: str, mapping: dict[str, Any]) -> Any:
    """Look up *tool_name* in *mapping*, falling back to suffix match for
    class-registered methods like ``KBToolkit_kb_search`` and explicitly
    prefixed nested Toolkit methods."""
    if not tool_name or not mapping:
        return None
    for suffix in _tool_name_suffixes(tool_name):
        if suffix in mapping:
            return mapping[suffix]
    return None


def _resolve_tool_key_regex(
    tool_name: str, mapping: dict[str, Any]
) -> tuple[Any, re.Match | None]:
    """Look up *tool_name* in *mapping* using regex keys prefixed with ``regex:``.

    Returns ``(value, match)`` when a pattern matches, otherwise ``(None, None)``.
    Regex keys have lower priority than exact keys and are only tried when
    :func:`_resolve_tool_key` returns nothing.
    """
    for key, value in mapping.items():
        if key.startswith('regex:'):
            m = re.fullmatch(key[len('regex:'):], tool_name)
            if m:
                return value, m
    return None, None


def _tool_name_is(tool_name: str, base_name: str) -> bool:
    """Return True when *tool_name* equals *base_name* or is a prefixed
    variant like ``GroupName_<base_name>``."""
    if tool_name == base_name:
        return True
    return tool_name.endswith('_' + base_name)


def _tool_name_starts(tool_name: str, prefix: str) -> bool:
    """Like ``str.startswith`` but works through group prefixes."""
    if tool_name.startswith(prefix):
        return True
    parts = tool_name.split('_')
    for i in range(1, len(parts)):
        if '_'.join(parts[i:]).startswith(prefix):
            return True
    return False


def _preview_language(value: Any) -> str:
    text = '' if value is None else str(value)
    return 'zh' if _ZH_PREVIEW_RE.search(text) else 'en'


def _language_templates(
    language: str,
    en_templates: dict[str, str],
    zh_templates: dict[str, str],
) -> dict[str, str]:
    return zh_templates if language == 'zh' else en_templates


def _language_fallback(language: str, en_fallback: str, zh_fallback: str) -> str:
    return zh_fallback if language == 'zh' else en_fallback


def _representative_tool_argument(tool_name: str, arguments: Any) -> Any:
    render_name, _ = _render_tool_context(tool_name)
    expression = _resolve_tool_key(render_name, _REPRESENTATIVE_TOOL_ARGUMENTS)
    if not isinstance(arguments, dict):
        return arguments
    if expression:
        value = _representative_expression_value(arguments, expression)
        if _is_meaningful_preview_value(value):
            return value
    return _representative_mapping_value(arguments, _FALLBACK_REPRESENTATIVE_ARGUMENT_KEYS)


def _truncate_representative_result(value: Any) -> str:
    if value is None:
        text = ''
    elif isinstance(value, (dict, list)):
        text = json.dumps(value, ensure_ascii=False, separators=(',', ':'))
    else:
        text = str(value)
    if len(text) <= _MAX_REPRESENTATIVE_RESULT_LENGTH:
        return text
    return f'{text[:_MAX_REPRESENTATIVE_RESULT_LENGTH]}...'


def _is_meaningful_preview_value(value: Any) -> bool:
    if value is None:
        return False
    if isinstance(value, str):
        return bool(value.strip())
    if isinstance(value, (list, tuple, set, dict)):
        return bool(value)
    if isinstance(value, bool):
        return False
    return True


def _representative_mapping_value(mapping: dict[str, Any], preferred_keys: tuple[str, ...]) -> Any:
    for key in preferred_keys:
        value = mapping.get(key)
        if _is_meaningful_preview_value(value):
            return value
    for key, value in mapping.items():
        if key in _LOW_SIGNAL_ARGUMENT_KEYS:
            continue
        if _is_meaningful_preview_value(value):
            return value
    return ''


def _resolve_representative_path(value: Any, path: str) -> Any:
    if not path:
        return value
    current = value
    parts = path.split('.')
    for index, part in enumerate(parts):
        if isinstance(current, list):
            remaining_path = '.'.join(parts[index:])
            return [
                resolved for item in current
                if _is_meaningful_preview_value(
                    resolved := _resolve_representative_path(item, remaining_path)
                )
            ]
        if not isinstance(current, dict):
            return None
        current = current.get(part)
    return current


def _representative_expression_value(arguments: dict[str, Any], expression: str) -> Any:
    def expression_part_value(part: str) -> Any:
        value = _resolve_representative_path(arguments, part)
        if _is_meaningful_preview_value(value) or '.' not in part:
            return value
        head, leaf = part.split('.', 1)
        return (
            _resolve_representative_path(arguments, leaf)
            or _resolve_representative_path(arguments, head)
        )

    for separator in (' <-> ', '/'):
        if separator not in expression:
            continue
        parts = [part.strip() for part in expression.split(separator)]
        values = [expression_part_value(part) for part in parts]
        if any(isinstance(value, list) for value in values):
            max_count = max((len(value) for value in values if isinstance(value, list)), default=0)
            previews = []
            for index in range(min(max_count, 2)):
                item_parts = [
                    _tool_preview_value(value[index] if isinstance(value, list) and index < len(value) else value)
                    for value in values
                ]
                item_parts = [part for part in item_parts if part]
                if item_parts:
                    previews.append(separator.join(item_parts))
            if previews:
                text = ', '.join(previews)
                if max_count > 2:
                    return f'{text} and {max_count - 2} more'
                return text
        item_parts = [_tool_preview_value(value) for value in values]
        item_parts = [part for part in item_parts if part]
        if item_parts:
            return separator.join(item_parts)
    return _resolve_representative_path(arguments, expression)


def _friendly_preview_text(value: Any) -> str:
    if value is None:
        return ''
    if isinstance(value, str):
        return value
    if isinstance(value, bool):
        return ''
    if isinstance(value, dict):
        representative = _representative_mapping_value(
            value,
            _FALLBACK_REPRESENTATIVE_ARGUMENT_KEYS + _FALLBACK_REPRESENTATIVE_RESULT_KEYS,
        )
        if representative is value or not _is_meaningful_preview_value(representative):
            return 'the selected options'
        return _friendly_preview_text(representative)
    if isinstance(value, (list, tuple, set)):
        items = list(value)
        if not items:
            return ''
        friendly_items = [
            _friendly_preview_text(item)
            for item in items[:2]
            if _is_meaningful_preview_value(item)
        ]
        friendly_items = [item for item in friendly_items if item]
        if friendly_items:
            preview = ', '.join(friendly_items)
            if len(items) > 2:
                return f'{preview} and {len(items) - 2} more'
            return preview
        return f'{len(items)} items'
    return str(value)


def _tool_preview_value(value: Any) -> str:
    text = _truncate_representative_result(_friendly_preview_text(value))
    return text.replace('\n', ' ').strip()


def _tool_call_preview_value(tool_name: str, arguments: Any, language: str = 'en') -> str:
    # These calls can include private queries, identifiers and unpublished filenames.
    # Keep the tool payload intact, but never cache a representative value for the preview.
    if (_resolve_tool_key(tool_name, TOOL_RENDER_PROFILES) or {}).get('library_result'):
        return ''
    preview = _tool_preview_value(_representative_tool_argument(tool_name, arguments))
    return preview


def _truncate_tool_result_preview(value: Any) -> str:
    text = _tool_preview_value(value)
    if len(text) <= _MAX_TOOL_RESULT_PREVIEW_LENGTH:
        return text
    return f'{text[:_MAX_TOOL_RESULT_PREVIEW_LENGTH]}...'


def _tool_result_status(result: Any) -> str:
    if isinstance(result, dict):
        if result.get('ok') is False and result.get('needs_approval') is True:
            return 'needs_approval'
        if result.get('ok') is False:
            return 'failed'
        if result.get('status') == 'mailbox_not_enabled':
            return 'failed'
        payload = result.get('value')
        if isinstance(payload, dict) and payload.get('status') == 'mailbox_not_enabled':
            return 'failed'
    return 'ok'


def _human_failure_text(value: Any, depth: int = 0) -> str:
    if value is None or depth >= 12:
        return ''

    def extract(nested: Any) -> str:
        return _human_failure_text(nested, depth + 1)

    if isinstance(value, dict):
        if value.get('ok') is False:
            text = extract(
                value.get('last_error') or value.get('value') or value.get('msg') or value.get('error')
            )
            if text:
                return text
        for key in ('last_error', 'message', 'msg', 'error', 'detail', 'reason', 'result', 'data'):
            text = extract(value.get(key))
            if text:
                return text
        nested = value.get('value')
        if nested is not None and nested is not value:
            return extract(nested)
        return ''
    if isinstance(value, (list, tuple)):
        return '; '.join(filter(None, (extract(item) for item in value)))
    text = str(value).strip()
    if text.startswith(('"', '{', '[')):
        try:
            return extract(json.loads(text))
        except json.JSONDecodeError:
            pass
    for match in re.finditer(r'[\[{]', text):
        try:
            nested, _ = json.JSONDecoder().raw_decode(text[match.start():])
        except json.JSONDecodeError:
            continue
        return extract(nested)
    if '{' in text or text.startswith('['):
        return ''
    return text


def _tool_result_failure_detail(result: Any) -> str:
    text = _human_failure_text(result)
    if text:
        return _truncate_tool_result_preview(text)
    if isinstance(result, dict) and result.get('ok') is False and result.get('value'):
        return _truncate_tool_result_preview(result['value'])
    if isinstance(result, (dict, list)):
        return ''
    return _truncate_tool_result_preview(result)


def _ensure_trailing_newline(text: str) -> str:
    return text if text.endswith('\n') else f'{text}\n'


class _SafeFormatContext(dict):
    def __missing__(self, key: str) -> '_MissingTemplateValue':
        return _MissingTemplateValue(key)


class _MissingTemplateValue:
    """Preserve unresolved dotted placeholders without raising AttributeError."""

    def __init__(self, path: str) -> None:
        self._path = path

    def __getattr__(self, key: str) -> '_MissingTemplateValue':
        return _MissingTemplateValue(f'{self._path}.{key}')

    def __format__(self, _spec: str) -> str:
        return f'{{{self._path}}}'

    def __str__(self) -> str:
        return f'{{{self._path}}}'


class _TemplateResult:
    """Attribute-access wrapper used by dotted result template paths."""

    def __init__(self, value: dict[str, Any], path: str = 'result') -> None:
        self._value = value
        self._path = path

    def __getattr__(self, key: str) -> Any:
        if key not in self._value:
            return f'{{{self._path}.{key}}}'
        value = self._value[key]
        if isinstance(value, dict):
            return _TemplateResult(value, f'{self._path}.{key}')
        text = _truncate_representative_result(
            _friendly_preview_text(value)
        ).replace('\n', ' ').strip()
        return f'**{text}**' if text else f'{{{self._path}.{key}}}'


def _render_preview_template(
    tool_name: str,
    value: str,
    template_map: dict[str, str],
    fallback_template: str,
    result: Any = None,
) -> str:
    render_name, render_context = _render_tool_context(tool_name)
    template = template_map.get(render_name)
    match_group = None
    if template is None:
        template, m = _resolve_tool_key_regex(render_name, template_map)
        if m:
            match_group = m.group(1) if m.lastindex else m.group(0)
    if template is None:
        template = _resolve_tool_key(render_name, template_map)
    template = template or fallback_template
    preview_value = value or 'the current item'
    context = {
        key: f'**{item}**'
        for key, item in render_context.items()
    }
    business_value = _normalized_success_business_value(result)
    result_mapping = _tool_result_mapping(result)
    if result_mapping is None and result is not None:
        result_mapping = {
            'outcome': _tool_result_status(result),
            'reason': _tool_result_failure_detail(result),
        }
    if result_mapping is not None:
        context['result'] = _TemplateResult(result_mapping)
    output = _truncate_tool_result_preview(business_value)
    if output:
        context['output'] = f'**{output}**'
    count = _tool_result_count(business_value)
    if _tool_name_is(tool_name, 'search_tools') and isinstance(business_value, list):
        count = len(business_value)
    if count is not None:
        context['count'] = f'**{count}**'
        requested = count
        if isinstance(business_value, dict) and isinstance(business_value.get('requested'), int):
            requested = business_value['requested']
        context['requested'] = f'**{requested}**'
    context['value'] = f'**{preview_value}**'
    context['tool_name'] = f'**{tool_name}**'
    context['match'] = f'**{match_group or render_name}**'
    return _ensure_trailing_newline(template.format_map(_SafeFormatContext(context)))


def _load_tools_preview(operations: dict[str, Any], state: str, language: str) -> str:
    profile = TOOL_RENDER_PROFILES['load_tools']
    loaded, unloaded = operations.get('loaded'), operations.get('unloaded')
    if loaded and unloaded:
        variant = 'mixed'
    elif loaded:
        variant = 'load'
    elif unloaded:
        variant = 'unload'
    else:
        variant = ''
    templates = profile['variants'].get(variant, profile)
    template = templates[state]['zh' if language == 'zh' else 'en']
    return _render_preview_template('load_tools', '', {'load_tools': template}, '', operations)


def _tool_call_preview(
    tool_name: str, preview_value: str, language: str = 'en', arguments: Any = None,
) -> str:
    if _tool_name_is(tool_name, 'load_tools') and isinstance(arguments, dict):
        return _load_tools_preview({
            'loaded': arguments.get('tool_names'),
            'unloaded': arguments.get('unload_tool_names'),
        }, 'call', language)
    return _render_preview_template(
        tool_name,
        preview_value,
        _language_templates(language, _TOOL_CALL_PREVIEW_TEMPLATES, _ZH_TOOL_CALL_PREVIEW_TEMPLATES),
        _language_fallback(language, _TOOL_CALL_FALLBACK_TEMPLATE, _ZH_TOOL_CALL_FALLBACK_TEMPLATE),
    )


def _normalized_success_business_value(value: Any, depth: int = 0) -> Any:
    """Normalize JSON-serialized successful business values for rendering."""
    if depth >= _MAX_SUCCESS_RESULT_NORMALIZATION_DEPTH:
        return value
    if isinstance(value, dict) and value.get('ok') is False:
        return value
    if isinstance(value, dict) and value.get('ok') is True and 'value' in value:
        return _normalized_success_business_value(value.get('value'), depth + 1)
    if isinstance(value, str):
        try:
            parsed = json.loads(value)
        except (TypeError, ValueError):
            return value
        if isinstance(parsed, (dict, list)):
            return _normalized_success_business_value(parsed, depth + 1)
        return value
    if isinstance(value, dict) and isinstance(value.get('result'), (dict, str)):
        nested = _normalized_success_business_value(value.get('result'), depth + 1)
        if isinstance(nested, (dict, list)):
            return nested
    return value


def _tool_result_mapping(value: Any) -> dict[str, Any] | None:
    """Build the stable mapping consumed by dotted result templates."""
    if isinstance(value, dict) and value.get('ok') is False:
        return {
            **value,
            'outcome': 'failed',
            'reason': _human_failure_text(value) or 'Tool call failed',
        }
    payload = _normalized_success_business_value(value)
    return payload if isinstance(payload, dict) else None


def _tool_result_count(value: Any) -> int | None:
    payload = _normalized_success_business_value(value)
    if isinstance(payload, dict):
        items = payload.get('items')
        if isinstance(items, list):
            return len(items)
        for key in ('total', 'total_count', 'count'):
            raw = payload.get(key)
            if isinstance(raw, int):
                return raw
        return None
    if not isinstance(payload, list):
        return None
    return sum(
        1 for item in payload
        if not (
            isinstance(item, dict)
            and str(item.get('title') or '').strip().lower() == 'summary'
            and not str(item.get('url') or '').strip()
        )
    )


def _library_result_preview(tool_name: str, profile: dict, payload: Any, language: str) -> str:
    """Only static states and validated counts belong in library progress messages."""
    lang = 'zh' if language == 'zh' else 'en'

    def render(state: str, count: int = 0) -> str:
        return _ensure_trailing_newline(profile[state][lang].format(count=f'**{count}**'))

    # The knowledge manager wraps list/aggregate results in an MCP envelope.
    # Check its error flag before trusting any structured output.
    for _ in range(2):
        if not isinstance(payload, dict):
            break
        if (payload.get('ok') is False or payload.get('isError') is True or payload.get('error')
                or payload.get('status') in ('failed', 'error', 'cancelled')):
            return render('failure')
        if 'structuredContent' not in payload:
            break
        payload = payload['structuredContent']
    data = payload if isinstance(payload, dict) else {}
    kind = profile['library_result']
    if kind == 'read':
        content = data.get('content')
        text = content.get('text') if isinstance(content, dict) else None
        if isinstance(text, str) and text.strip():
            return render('excerpts' if content.get('truncated') else 'success')
        passages = data.get('passages')
        if isinstance(passages, list) and any(
            isinstance(item, dict) and isinstance(item.get('text'), str) and item['text'].strip()
            for item in passages
        ):
            return render('excerpts')
        return render('empty')

    if kind == 'aggregate':
        count = data.get('total_count')
    elif isinstance(data.get('items'), list):
        count = len(data['items'])
    else:
        count = data.get('total') if kind == 'segments' else None
    if type(count) is not int or not 0 <= count < 2**63:
        return _ensure_trailing_newline('未能确认本次查询结果。' if lang == 'zh' else 'Query results were not confirmed.')
    if count == 0:
        if 'empty' in profile:
            return render('empty')
        return _ensure_trailing_newline(_resolve_tool_key(tool_name, _KB_EMPTY_RESULT_MESSAGES)[lang])
    if count == 1 and lang == 'en' and profile.get('singular_en'):
        return _ensure_trailing_newline(profile['singular_en'])
    return render('success', count)


def _tool_result_preview(tool_name: str, result: Any, value: str = '', language: str = 'en') -> str:
    if _tool_name_is(tool_name, 'search_tools') or _tool_name_is(tool_name, 'load_tools'):
        result = _normalized_success_business_value(result)
    business_value = _normalized_success_business_value(result)
    profile = _resolve_tool_key(tool_name, TOOL_RENDER_PROFILES) or {}
    if profile.get('library_result'):
        return _library_result_preview(tool_name, profile, business_value, language)
    if (isinstance(business_value, dict)
            and business_value.get('ok') is not False
            and business_value.get('status') == 'needs_input'
            and not business_value.get('outcome')
            and any(re.fullmatch(r'trigger_.+_workflow', name) for name in _tool_name_suffixes(tool_name))):
        return _ensure_trailing_newline(
            '工作流正在等待补充必要信息，请填写问题卡片后继续。' if language == 'zh'
            else 'The workflow is waiting for required information. Complete the question card to continue.'
        )
    if (isinstance(business_value, dict)
            and business_value.get('outcome') in {'workflow_approval_required', 'workflow_input_required'}
            and business_value.get('user_notice')):
        return _ensure_trailing_newline(str(business_value['user_notice']))
    status = _tool_result_status(result)
    if _tool_name_starts(tool_name, 'MailToolkit_'):
        payload = _normalized_success_business_value(result)
        mail_status = payload.get('status') if isinstance(payload, dict) else ''
        if (status == 'failed' or (isinstance(payload, dict) and payload.get('ok') is False)
                or mail_status in {'failed', 'partial_sent', 'delivery_unknown'}):
            detail = _human_failure_text(payload) or ('邮件操作失败，请检查邮件卡片。' if language == 'zh'
                                                      else 'Mail operation failed. Review the mail card.')
            detail = _truncate_tool_result_preview(detail)
            if mail_status in {'partial_sent', 'delivery_unknown'}:
                return _ensure_trailing_newline(detail)
            result = {'ok': False, 'value': detail}
            value = detail
            status = 'failed'
            preview = _render_preview_template(
                tool_name, value,
                _language_templates(language, _TOOL_RESULT_FAILURE_TEMPLATES, _ZH_TOOL_RESULT_FAILURE_TEMPLATES),
                _language_fallback(language, _TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE,
                                   _ZH_TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE),
                result,
            )
            return preview if detail in preview else _ensure_trailing_newline(f'{preview.rstrip()} {detail}')
        elif _tool_name_is(tool_name, 'MailToolkit_send_draft') and mail_status in {
            'draft', 'needs_mailbox', 'sending',
        }:
            return _ensure_trailing_newline(
                '邮件尚未确认发送完成。' if language == 'zh'
                else 'Mail delivery has not been confirmed.'
            )
    if status == 'needs_approval':
        return _render_preview_template(
            tool_name,
            value or _tool_result_failure_detail(result),
            _language_templates(language, _TOOL_RESULT_APPROVAL_TEMPLATES, _ZH_TOOL_RESULT_APPROVAL_TEMPLATES),
            _language_fallback(
                language,
                _TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE,
                _ZH_TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE,
            ),
            result,
        )
    if status == 'failed':
        return _render_preview_template(
            tool_name,
            value or _tool_result_failure_detail(result),
            _language_templates(language, _TOOL_RESULT_FAILURE_TEMPLATES, _ZH_TOOL_RESULT_FAILURE_TEMPLATES),
            _language_fallback(
                language,
                _TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE,
                _ZH_TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE,
            ),
            result,
        )
    business_value = _normalized_success_business_value(result)
    render_name, _ = _render_tool_context(tool_name)
    if (render_name in {'advance_step', 'advance_step_and_hand_off', 'resume_and_rerun_step'}
            and isinstance(business_value, dict)):
        display = (business_value.get('workflow_state') or {}).get('display') or business_value.get('display') or {}
        outcome = business_value.get('outcome') or ''
        state = display.get('status') or business_value.get('status')
        if state == 'paused' or outcome == 'workflow_paused':
            notice = ('工作流已暂停，等待恢复。', 'Workflow paused; waiting to resume.')
        elif state == 'failed' or outcome == 'step_failed' or business_value.get('attempt_status') in {
            'failed', 'cancelled', 'interrupted',
        }:
            notice = ('步骤执行失败，请查看失败原因。', 'Step failed. Review the failure details.')
        elif outcome == 'workflow_approval_required' or display.get('approval_step_id'):
            notice = ('步骤结果等待人工确认。', 'Step result is waiting for approval.')
        elif outcome == 'workflow_input_required' or state in {'waiting_input', 'waiting_for_input', 'needs_input'}:
            notice = ('工作流等待补充信息。', 'Workflow is waiting for additional information.')
        elif state == 'completed' or (business_value.get('projection') or {}).get('completed'):
            notice = ('工作流已完成。', 'Workflow completed.')
        elif outcome == 'step_succeeded' or business_value.get('attempt_status') == 'succeeded':
            notice = ('步骤已完成。', 'Step completed.')
        else:
            notice = None
        if notice:
            return _ensure_trailing_newline(notice[0 if language == 'zh' else 1])
    if render_name == 'search_provider_meta_search' and isinstance(business_value, dict):
        profile = TOOL_RENDER_PROFILES[render_name]
        variant = 'empty' if _tool_result_count(business_value) == 0 else (
            'with_total' if isinstance(business_value.get('total_count'), int) else 'success')
        template = profile[variant]['zh' if language == 'zh' else 'en']
        return _render_preview_template(tool_name, value, {render_name: template}, template, result)
    if re.fullmatch(r'trigger_(.+)_workflow', tool_name) and isinstance(business_value, dict):
        profile = TOOL_RENDER_PROFILES['regex:trigger_(.+)_workflow']
        templates = profile['outcomes'].get(business_value.get('outcome'), profile['success'])
        return _ensure_trailing_newline(templates['zh' if language == 'zh' else 'en'])
    if _tool_name_is(tool_name, 'load_tools') and isinstance(business_value, dict):
        return _load_tools_preview(business_value, 'success', language)
    if _tool_name_is(tool_name, 'search_tools') and business_value == []:
        templates = TOOL_RENDER_PROFILES['search_tools']['empty']
        return _ensure_trailing_newline(templates['zh' if language == 'zh' else 'en'])
    if (
        isinstance(business_value, dict)
        and business_value.get('total') == 0
        and _tool_name_is(tool_name, 'grep')
    ):
        return _ensure_trailing_newline(
            '文件中没有找到匹配行。' if language == 'zh' else
            'No matching lines were found in the file.'
        )
    if (
        isinstance(business_value, dict)
        and business_value.get('total') == 0
        and _tool_name_starts(tool_name, 'kb_')
    ):
        msg = _resolve_tool_key(tool_name, _KB_EMPTY_RESULT_MESSAGES)
        if msg:
            return _ensure_trailing_newline(msg.get(language) or msg.get('en', ''))
    preview = _render_preview_template(
        tool_name,
        value,
        _language_templates(language, _TOOL_RESULT_PREVIEW_TEMPLATES, _ZH_TOOL_RESULT_PREVIEW_TEMPLATES),
        _language_fallback(language, _TOOL_RESULT_FALLBACK_TEMPLATE, _ZH_TOOL_RESULT_FALLBACK_TEMPLATE),
        result,
    )
    if render_name in {'write', 'edit'} and isinstance(business_value, dict):
        added, removed = business_value.get('lines_added'), business_value.get('lines_removed')
        if type(added) is int and added >= 0 and type(removed) is int and removed >= 0:
            return _ensure_trailing_newline(f'{preview.rstrip()} +{added} −{removed}')
    return preview


def _encode_tool_payload(payload: dict[str, Any]) -> str:
    encoded = json.dumps(payload, ensure_ascii=False, separators=(',', ':'))
    return (
        encoded
        .replace('</tool_call', '\\u003c/tool_call')
        .replace('</tool_result', '\\u003c/tool_result')
        .replace('<script', '\\u003cscript')
    )


def _tool_call_frame_text(tool_call: dict[str, Any], language: str = 'en') -> tuple[str, str]:
    function = tool_call.get('function') or {}
    tool_call_id = str(tool_call.get('id') or '')
    tool_name = str(function.get('name', ''))
    raw_args = function.get('arguments', {})
    if isinstance(raw_args, str):
        try:
            arguments = json.loads(raw_args)
        except json.JSONDecodeError:
            arguments = raw_args
    else:
        arguments = raw_args
    arguments = redact_session_env_arguments(tool_name, arguments)
    preview_value = _tool_call_preview_value(tool_name, arguments, language)
    payload = {
        'id': tool_call_id,
        'name': tool_name,
        'arguments': arguments if isinstance(arguments, dict) else {},
    }
    preview = _tool_call_preview(tool_name, preview_value, language, arguments)
    encoded = _encode_tool_payload(payload)
    text = (
        f'<{_TOOL_PREVIEW_TAG} id="{escape(tool_call_id, quote=True)}">{preview}</{_TOOL_PREVIEW_TAG}>'
        f'<{_TOOL_CALL_TAG}>{encoded}</{_TOOL_CALL_TAG}>'
    )
    return text, preview_value if tool_call_id else ''


def _tool_result_frame_text(tool_result: dict[str, Any], language: str = 'en', preview_value: str = '') -> str:
    tool_call_id = str(tool_result.get('id') or '')
    tool_name = str(tool_result.get('name', ''))
    result = tool_result.get('result')
    payload = {
        'id': tool_call_id,
        'name': tool_name,
        'result': result,
    }
    if _tool_name_is(tool_name, 'ask_user'):
        encoded = _encode_tool_payload(payload)
        return f'<{_TOOL_RESULT_TAG}>{encoded}</{_TOOL_RESULT_TAG}>'
    preview = _tool_result_preview(tool_name, result, preview_value, language)
    encoded = _encode_tool_payload(payload)
    return (
        f'<{_TOOL_RESULT_PREVIEW_TAG} id="{escape(tool_call_id, quote=True)}">{preview}</{_TOOL_RESULT_PREVIEW_TAG}>'
        f'<{_TOOL_RESULT_TAG}>{encoded}</{_TOOL_RESULT_TAG}>'
    )
