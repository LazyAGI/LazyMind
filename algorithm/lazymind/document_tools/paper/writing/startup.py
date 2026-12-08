"""Paper-writing startup questions and the brief frozen at workflow launch."""

import json
import re
from decimal import Decimal
from xml.etree import ElementTree


_SIZE = re.compile(
    r'(?:大约|约|至少|至多|不超过|不少于|about\s+|around\s+|at least\s+|at most\s+)?'
    r'\s*(\d[\d,]*(?:\.\d+)?)\s*([k千万]?)'
    r'(?:\s*[-–—~～至到]\s*(\d[\d,]*(?:\.\d+)?)\s*([k千万]?))?'
    r'\s*(?:字/词|字|词|words?|(?:Chinese\s+)?characters?)?\s*(?:左右|以上|以内)?',
    re.I,
)
_CONFIRMED = '\n\nConfirmed workflow parameters:\n'
_BRIEF_FIELDS = ('target_venue', 'research_direction', 'paper_language', 'word_target', 'reference_count')
_REFERENCE_DEFAULT_HINT = '（默认）'
_REFERENCE_TIME_HINT = '（可能耗时更长）'
_REFERENCE_RANGE = re.compile(
    r'(?:大约|约|至少|不少于|至多|不超过|about\s+|around\s+|at\s+least\s+|at\s+most\s+)?'
    r'\s*([1-9]\d*)\s*(?:(?:[-–—~～至到]|\s+to\s+)\s*([1-9]\d*))?'
    r'\s*\+?\s*(?:篇|papers?|references?|refs?)?\s*(?:左右|以上|以内)?',
    re.I,
)
_MIN_WORD_TARGET = re.compile(r'^(?:至少|不少于|at\s+least\s+)|(?:以上|\+)\s*$', re.I)
_EXISTING_TASK_INPUTS = ('manuscript_file', 'manuscript_text', 'review_request', 'seed_pool', 'experiment_question')


def tagged_bindings(value):
    """Decode the flat field tags MiniMax sometimes returns for a nested tool argument."""
    message = 'Invalid input_bindings. Retry using a JSON object mapping each material ID to a string.'
    try:
        root = ElementTree.fromstring('<bindings>' + value + '</bindings>')
    except ElementTree.ParseError:
        raise ValueError(message) from None
    if not len(root) or (root.text or '').strip():
        raise ValueError(message)
    bindings = {}
    for field in root:
        if field.tag in bindings or field.attrib or len(field) or (field.tail or '').strip():
            raise ValueError(message)
        bindings[field.tag] = field.text or ''
    return bindings


def startup_bindings(bindings, request, *, supports_review):
    """Fill missing writing requirements from an explicit structured brief and default scope."""
    bindings = dict(bindings or {})
    brief = None
    try:
        parsed = json.loads(bindings.get('paper_input') or '{}')
        if isinstance(parsed, dict):
            brief = parsed
    except (TypeError, ValueError):
        brief = None
    if not str(bindings.get('paper_writing_scope') or '').strip():
        has_existing = any(str(bindings.get(key) or '').strip() for key in _EXISTING_TASK_INPUTS)
        if not has_existing and brief:
            has_existing = any(brief.get(key) for key in ('manuscript', 'review', 'review_data'))
        bindings['paper_writing_scope'] = 'existing_task' if has_existing else 'new_paper'
    if supports_review and bindings['paper_writing_scope'] == 'existing_task' and bindings.get('review_request'):
        bindings['paper_writing_scope'] = 'peer_review'
    if bindings['paper_writing_scope'] == 'peer_review':
        # A suggested venue is not a user choice. Submitted card answers are resolved separately.
        venue = (bindings.get('target_venue') or '').strip().casefold()
        request_text = request.casefold()
        if venue == 'general':
            grounded = re.search(r'通用(?:学术)?标准|(?:暂无|没有|不指定|不限|无)(?:特定|指定)?(?:投稿)?'
                                 r'(?:目标|会议|期刊)|general (?:academic |review )?standards?|no '
                                 r'(?:specific )?(?:venue|target)',
                                 request_text)
        else:
            grounded = venue in request_text
        if not grounded:
            bindings.pop('target_venue', None)
    if not brief:
        return bindings
    constraints = brief.get('constraints')
    constraints = constraints if isinstance(constraints, dict) else {}
    for key, value in (('research_direction', brief.get('question')),
                       ('paper_language', constraints.get('paper_language')),
                       ('word_target', constraints.get('word_target'))):
        if value and not bindings.get(key):
            bindings[key] = str(value)
    return bindings


def prepare_clarification(values, missing):
    """Return the confirmed values and the missing questions to display."""
    values = dict(values)
    proposed_options = values.pop('research_direction_options', '')
    reference_count = values.get('reference_count')
    if isinstance(reference_count, str) and reference_count.strip().endswith(_REFERENCE_DEFAULT_HINT):
        values['reference_count'] = 'default'

    unit = {'zh-CN': '字', 'en': '词'}.get(values.get('paper_language'), '字/词')
    questions = []
    for field in missing:
        if field['id'] == 'research_direction':
            try:
                options = json.loads(proposed_options or '[]')
            except (TypeError, ValueError):
                options = []
            reserved = {'suggest_topics', '__ask_user_other__', *(field.get('choices') or [])}
            options = options if isinstance(options, list) else []
            directions = (item.strip() for item in options if isinstance(item, str))
            choices = list(dict.fromkeys(
                item for item in directions if 0 < len(item) <= 100 and '\n' not in item and item not in reserved
            ))[:3]
            field = {**field, 'type': 'single' if choices else 'text', 'choices': choices, 'allow_other': True}
        elif field['id'] == 'word_target':
            field = {**field, 'choices': [f'约 3000 {unit}', f'6000–8000 {unit}', f'1 万{unit}以上']}
        elif field['id'] == 'reference_count':
            from lazymind.config import config

            minimum = config['paper_review_min_paper_count']
            maximum = config['paper_review_max_paper_count']
            field = {
                **field,
                'choices': [
                    f'{minimum}–{maximum} 篇{_REFERENCE_DEFAULT_HINT}',
                    f'{maximum}–{maximum + 10} 篇{_REFERENCE_TIME_HINT}',
                    f'{maximum + 10}–{maximum + 20} 篇{_REFERENCE_TIME_HINT}',
                ],
            }
        questions.append(field)
    return values, questions


def confirmed_reference_range(launch_request):
    value = confirmed_requirements(launch_request).get('reference_count', '')
    selection = str(value).strip().removesuffix(_REFERENCE_TIME_HINT).strip()
    match = _REFERENCE_RANGE.fullmatch(selection)
    if not match:
        return None
    try:
        minimum = int(match[1])
        maximum = int(match[2] or match[1])
    except ValueError:
        return None
    return (minimum, maximum) if minimum <= maximum else None


def confirmed_requirements(launch_request):
    """Read the canonical brief appended by workflow preparation."""
    _, marker, payload = launch_request.rpartition(_CONFIRMED)
    if not marker:
        return {}
    try:
        values, _ = json.JSONDecoder().raw_decode(payload)
    except ValueError:
        return {}
    if not isinstance(values, dict) or values.get('paper_writing_scope') != 'new_paper':
        return {}
    return {key: values[key] for key in _BRIEF_FIELDS if key in values}


def is_minimum_word_target(value):
    """Return True when the confirmed length expresses an open lower bound (e.g. '1 万字以上')."""
    return bool(value and _MIN_WORD_TARGET.search(str(value).strip()))


def planning_target(value):
    """Translate a total or range to the existing integer planning budget."""
    match = _SIZE.fullmatch(str(value).strip())
    if not match:
        return None
    low, low_scale, high, high_scale = match.groups()
    scales = {'': 1, 'k': 1000, '千': 1000, '万': 10000}
    lower = Decimal(low.replace(',', '')) * scales[(low_scale or high_scale or '').lower()]
    upper = Decimal(high.replace(',', '')) * scales[(high_scale or low_scale).lower()] if high else lower
    return int((lower + upper) / 2) if 1 <= lower <= upper else None
