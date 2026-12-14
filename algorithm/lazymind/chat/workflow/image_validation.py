"""Shared deterministic image-route and meme-brief validation for every executor."""
from __future__ import annotations

import json
import re
from typing import Any, List, Optional

from lazyllm.tools.agent import ToolExecutionError


def validate_image_classification(user_request: str, source_count: int, route: str, rationale: str,
                                  delivery_mode: str = 'not_applicable',
                                  needs_external_material: bool = False) -> dict[str, Any]:
    """Validate semantic intent against actual bindings, without inventing uploads."""
    if not user_request.strip():
        raise ToolExecutionError('The immutable workflow launch request is empty')
    if route not in {'ordinary', 'edit', 'meme'}:
        raise ToolExecutionError('route must be ordinary, edit, or meme')
    if not isinstance(rationale, str) or not rationale.strip():
        raise ToolExecutionError('A semantic classification rationale is required')
    allowed_modes = {'static', 'dynamic', 'unspecified'} if route == 'meme' else {'not_applicable'}
    if delivery_mode not in allowed_modes:
        raise ToolExecutionError('delivery_mode does not match the final deliverable')
    if not isinstance(needs_external_material, bool):
        raise ToolExecutionError('needs_external_material must be a boolean')
    if route == 'edit' and (source_count > 1 or (not source_count and not needs_external_material)):
        raise ToolExecutionError('Editing requires one bound source image or requested source retrieval')
    return {'route': route, 'rationale': rationale.strip(), 'needs_external_material': needs_external_material,
            'has_upload': bool(source_count), 'delivery_mode': delivery_mode}


_MEME_COUNT_PATTERNS = (
    re.compile(
        r'(?P<count>[0-9０-９]{1,2}|[一二两三四五六七八九十]{1,3})\s*'
        r'(?:个|款|枚|张)\s*(?:全新(?:的)?\s*)?(?:动态|静态|GIF|gif)?\s*'
        r'(?:表情包|表情|动图|场景|状态)'
    ),
    re.compile(
        r'(?:场景|状态|表情包|表情|动图)\s*'
        r'(?:(?:数量|数)\s*[：:=为]?|[：:=为])\s*'
        r'(?P<count>[0-9０-９]{1,2}|[一二两三四五六七八九十]{1,3})'
    ),
)
_QUOTE_DELIMITERS = '\"\'“”‘’「」『』《》'


def _chinese_number(value: str) -> Optional[int]:
    normalized = str(value or '').translate(str.maketrans('０１２３４５６７８９', '0123456789'))
    if normalized.isdigit():
        return int(normalized)
    digits = {'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5,
              '六': 6, '七': 7, '八': 8, '九': 9}
    if normalized == '十':
        return 10
    if '十' in normalized:
        left, right = normalized.split('十', 1)
        tens = digits.get(left, 1) if left else 1
        ones = digits.get(right, 0) if right else 0
        return tens * 10 + ones
    return digits.get(normalized)


def _request_parameters(text: str) -> tuple[str, dict]:
    """Separate Core's structured startup answers from natural-language captions."""
    narrative, marker, encoded = text.rpartition('\n\nConfirmed workflow parameters:\n')
    if marker:
        try:
            parameters = json.loads(encoded)
        except (ValueError, TypeError):
            pass
        else:
            if isinstance(parameters, dict):
                return narrative, parameters
    return text, {}


def _explicit_meme_count(user_input: str) -> Optional[int]:
    text = str(user_input or '')
    launch, marker, update = text.partition('User update (overrides conflicting launch requirements):\n')
    if marker:
        return _explicit_meme_count(update) or _explicit_meme_count(launch)
    text, parameters = _request_parameters(text)
    confirmed_count = _positive_int(parameters.get('image_count'))
    if confirmed_count:
        return confirmed_count
    for pattern in _MEME_COUNT_PATTERNS:
        match = pattern.search(text)
        if match:
            count = _chinese_number(match.group('count'))
            if count and count > 0:
                return count
    return None


def _clean_requested_item(value: str) -> str:
    return str(value or '').strip().strip(_QUOTE_DELIMITERS).strip(' ，,、；;。.!！?？')


def _explicit_meme_captions(user_input: str, expected_count: Optional[int]) -> List[str]:
    """Extract only an unambiguous, ordered caption list from the launch request."""
    text = str(user_input or '')
    launch, marker, update = text.partition('User update (overrides conflicting launch requirements):\n')
    if marker:
        return _explicit_meme_captions(update, expected_count) or _explicit_meme_captions(launch, expected_count)
    text, parameters = _request_parameters(text)
    confirmed_caption = parameters.get('caption')
    if isinstance(confirmed_caption, str) and confirmed_caption.strip():
        # A single caption can contain punctuation. Split a multi-caption answer
        # only when its ordered items match the confirmed requested count.
        if expected_count == 1:
            return [confirmed_caption.strip()]
        for separator in (r'[\r\n]+', r'[；;]+', r'[、]+'):
            items = [item.strip() for item in re.split(separator, confirmed_caption) if item.strip()]
            if expected_count and len(items) == expected_count:
                return items
    marked_caption_pattern = re.compile(
        rf'(?:字幕|文字)(?:逐字)?\s*(?:为|是|[：:])?\s*'
        rf'[{re.escape(_QUOTE_DELIMITERS)}]'
        rf'(?P<caption>[^{re.escape(_QUOTE_DELIMITERS)}\r\n]{{1,40}}?)'
        rf'[{re.escape(_QUOTE_DELIMITERS)}]'
    )
    marked = [
        _clean_requested_item(match.group('caption'))
        for match in marked_caption_pattern.finditer(text)
    ]
    marked = [value for value in marked if value]
    if expected_count and len(marked) == expected_count:
        return marked
    if expected_count is None and len(marked) >= 2:
        return marked
    if expected_count:
        number_tokens = [str(expected_count)]
        chinese = {
            1: '一', 2: '二', 3: '三', 4: '四', 5: '五', 6: '六',
            7: '七', 8: '八', 9: '九', 10: '十', 11: '十一', 12: '十二',
        }.get(expected_count)
        if chinese:
            number_tokens.append(chinese)
        number_pattern = '|'.join(re.escape(value) for value in number_tokens)
        list_pattern = re.compile(
            rf'(?:覆盖|包括|包含|分别(?:为|是)|字幕(?:为|是)|文字(?:为|是))'
            rf'(?P<body>[^。！？\n]{{1,240}}?)'
            rf'(?:这|以上)?\s*(?:{number_pattern})\s*个\s*(?:场景|状态|表情(?:包)?)'
        )
        for match in list_pattern.finditer(text):
            body = match.group('body')
            items = [
                _clean_requested_item(item)
                for item in re.split(r'\s*(?:、|,|，|;|；|/|\band\b)\s*', body)
            ]
            items = [item for item in items if item]
            if len(items) == expected_count and all(len(item) <= 40 for item in items):
                return items

    quote_pattern = re.compile(
        rf'[{re.escape(_QUOTE_DELIMITERS)}]'
        rf'(?P<caption>[^{re.escape(_QUOTE_DELIMITERS)}\r\n]{{1,40}}?)'
        rf'[{re.escape(_QUOTE_DELIMITERS)}]'
    )
    quoted = [_clean_requested_item(match.group('caption')) for match in quote_pattern.finditer(text)]
    quoted = [value for value in quoted if value]
    if expected_count and len(quoted) == expected_count:
        return quoted
    if expected_count is None and len(quoted) >= 2 and re.search(r'字幕|文字|场景|状态|表情', text):
        return quoted
    return []


def _positive_int(value: Any) -> Optional[int]:
    if isinstance(value, bool):
        return None
    if isinstance(value, int) and value > 0:
        return value
    if isinstance(value, str) and value.strip().isdigit() and int(value.strip()) > 0:
        return int(value.strip())
    return None


def validate_meme_brief_data(
    meme_brief_data: Any,
    user_input: str,
) -> dict[str, Any]:
    """Validate a meme brief against its structure and immutable launch request.

    The launch request is authoritative for an explicit pack count and for an
    unambiguous ordered caption list. This closes the gap where a model-produced
    brief could silently reduce a four-state request to two states while still
    satisfying the generic "JSON artifact exists" check.
    """
    if not isinstance(meme_brief_data, dict):
        raise ToolExecutionError('meme_brief_data must be a JSON object, not text or a list')

    errors: List[str] = []
    required_fields = (
        'delivery_mode', 'caption_mode', 'states', 'caption_source',
        'caption_review_status', 'character_source', 'requested_count',
        'planned_count', 'count_status', 'allowed_count',
        'requires_count_decision', 'brief_status', 'cost_profile',
    )
    missing = [field for field in required_fields if field not in meme_brief_data]
    if missing:
        errors.append('missing required fields: ' + ', '.join(missing))

    delivery_mode = str(meme_brief_data.get('delivery_mode') or '').strip().lower()
    caption_mode = str(meme_brief_data.get('caption_mode') or '').strip().lower()
    caption_source = str(meme_brief_data.get('caption_source') or '').strip().lower()
    caption_review = str(meme_brief_data.get('caption_review_status') or '').strip().lower()
    count_status = str(meme_brief_data.get('count_status') or '').strip().lower()
    brief_status = str(meme_brief_data.get('brief_status') or '').strip().lower()
    requested_count = _positive_int(meme_brief_data.get('requested_count'))
    planned_count = _positive_int(meme_brief_data.get('planned_count'))
    allowed_count = _positive_int(meme_brief_data.get('allowed_count'))
    requires_decision = meme_brief_data.get('requires_count_decision')

    if delivery_mode not in {'static', 'dynamic'}:
        errors.append('delivery_mode must be static or dynamic')
    if caption_mode not in {'caption', 'no_text'}:
        errors.append('caption_mode must be caption or no_text')
    if caption_source not in {'provided', 'proposed'}:
        errors.append('caption_source must be provided or proposed')
    if caption_review not in {'pending', 'approved', 'needs_revision'}:
        errors.append('caption_review_status is invalid')
    if count_status not in {'compliant', 'over_limit'}:
        errors.append('count_status must be compliant or over_limit')
    if brief_status not in {'approved', 'blocked'}:
        errors.append('brief_status must be approved or blocked')
    if requires_decision not in {True, False}:
        errors.append('requires_count_decision must be a JSON boolean')
    if requested_count is None:
        errors.append('requested_count must be a positive integer')
    if planned_count is None:
        errors.append('planned_count must be a positive integer')

    expected_limit = 5 if delivery_mode == 'dynamic' else 12 if delivery_mode == 'static' else None
    if expected_limit is not None and allowed_count != expected_limit:
        errors.append(f'allowed_count must be {expected_limit} for {delivery_mode} delivery')

    states = meme_brief_data.get('states')
    if not isinstance(states, list) or not states:
        errors.append('states must be a non-empty ordered list')
        states = []

    state_ids: List[str] = []
    captions: List[str] = []
    for index, state in enumerate(states):
        if not isinstance(state, dict):
            errors.append(f'states[{index}] must be an object')
            continue
        state_id = str(
            state.get('state_id') or state.get('id') or state.get('state') or state.get('name') or ''
        ).strip()
        if not state_id:
            errors.append(f'states[{index}] requires state_id (or id/state/name)')
        state_ids.append(state_id)
        if 'caption' not in state:
            errors.append(f'states[{index}] requires caption')
        captions.append(str(state.get('caption') or '').strip())

    nonempty_state_ids = [value for value in state_ids if value]
    if len(set(nonempty_state_ids)) != len(nonempty_state_ids):
        errors.append('state identifiers must be distinct')
    if caption_mode == 'caption':
        if any(not value for value in captions):
            errors.append('caption mode requires one non-empty caption per state')
        if len(set(captions)) != len(captions):
            errors.append('captions must be distinct')
    elif caption_mode == 'no_text' and any(captions):
        errors.append('no_text mode requires an empty caption for every state')

    if requested_count is not None and planned_count is not None and expected_limit is not None:
        if requested_count <= expected_limit:
            if count_status != 'compliant':
                errors.append('a within-limit request must have count_status=compliant')
            if planned_count != requested_count:
                errors.append('planned_count must equal requested_count for a compliant request')
            if len(states) != requested_count:
                errors.append(
                    f'states contains {len(states)} items but requested_count is {requested_count}'
                )
            if requires_decision is not False:
                errors.append('a compliant request must set requires_count_decision=false')
        else:
            if count_status != 'over_limit':
                errors.append('an over-limit request must have count_status=over_limit')
            if planned_count != expected_limit:
                errors.append(f'over-limit planned_count must equal allowed_count {expected_limit}')
            if len(states) != requested_count:
                errors.append('an over-limit brief must preserve every requested state')
            if requires_decision is not True:
                errors.append('an over-limit request must set requires_count_decision=true')

    should_be_approved = (
        count_status == 'compliant'
        and caption_review == 'approved'
        and requires_decision is False
    )
    expected_brief_status = 'approved' if should_be_approved else 'blocked'
    if brief_status and brief_status != expected_brief_status:
        errors.append(
            f'brief_status must be {expected_brief_status} for the current count and caption status'
        )
    if not meme_brief_data.get('character_source'):
        errors.append('character_source must identify the selected character source')
    explicit_count = _explicit_meme_count(user_input)
    explicit_captions = _explicit_meme_captions(user_input, explicit_count)
    if explicit_count is None and explicit_captions:
        explicit_count = len(explicit_captions)
    if explicit_count is not None and requested_count != explicit_count:
        errors.append(
            f'launch request explicitly asks for {explicit_count} states but requested_count is '
            f'{requested_count!r}'
        )
    if explicit_count is not None and explicit_count <= (expected_limit or explicit_count):
        if len(states) != explicit_count:
            errors.append(
                f'launch request explicitly asks for {explicit_count} states but brief contains '
                f'{len(states)}'
            )
    if explicit_captions and caption_mode == 'caption':
        if captions != explicit_captions:
            errors.append(
                'captions must preserve the launch request verbatim and in order: '
                + ' | '.join(explicit_captions)
            )
        if caption_source != 'provided':
            errors.append('caption_source must be provided when captions came from the launch request')

    if errors:
        raise ToolExecutionError('Meme brief validation failed: ' + '; '.join(errors[:12]))
    return {
        'valid': True,
        'requested_count': requested_count,
        'planned_count': planned_count,
        'state_count': len(states),
        'explicit_request_count': explicit_count,
        'captions_preserved': not explicit_captions or captions == explicit_captions,
    }
