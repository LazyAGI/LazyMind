from __future__ import annotations

from lazyllm.tools import fc_register

import json
import re
from typing import Any, Dict, List, Literal, Optional

from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.agent.base import _write_agent_data


INTENT_FIELDS = {
    'goal', 'deliverable', 'execution_mode', 'constraints', 'corrections',
    'emphasized_points', 'superseded',
}
SCALAR_FIELDS = {'goal', 'deliverable', 'execution_mode'}
LIST_FIELDS = INTENT_FIELDS - SCALAR_FIELDS
VALID_OPERATIONS = {'set', 'add', 'remove', 'supersede'}
FIELD_ALIASES = {'constraint': 'constraints'}


def intent_query_is_user_input(workflow_context: Any) -> bool:
    """Classify server-admitted control input without matching user wording."""
    return not (
        isinstance(workflow_context, dict)
        and workflow_context.get('synthetic_source') in ('driver', 'adaptive_answer')
    )


def intent_tools_for_query(
    tool: Any, query: str, *, has_selected_library: bool = False,
) -> List[Any]:
    """Keep one-off library imports out of durable intent mutation."""
    # Title keywords and refusals to modify a plan are not durable changes.
    instruction = re.sub(r'《[^》]*》|“[^”]*”|"[^"]*"', '', query)
    clauses = re.split(r'[，,；;。\n]|但是|但|同时|\band\b', instruction, flags=re.I)
    persistent_change = any(
        re.search(
            r'^\s*(?:请)?(?:以后|今后|后续|从现在起|始终|每次|长期)|'
            r'^\s*(?:please\s+)?(?:from now on|always|every time)\b', clause, re.I,
        ) or (
            not re.search(r'不要|无需|不必|别|\b(?:do not|don\'t|never)\b', clause, re.I)
            and re.search(
                r'(?:修改|更新|调整|设置|改变).{0,12}(?:研究(?:计划|目标)|工作流|长期目标)|'
                r'(?:研究(?:计划|目标)|工作流|长期目标).{0,12}(?:改为|改成|设为|设成|修改|更新|调整)|'
                r'\b(?:change|update|set)\b.{0,30}\b(?:research (?:plan|goal)|workflow)\b',
                clause, re.I,
            )
        )
        for clause in clauses
    )
    library = r'(?:资料库|知识库|文献库|论文库|文献集|\b(?:library|collection)\b)'
    action = r'(?:导入|加入|添加|收录|入库|保存到|\b(?:import|add|save)\b)'
    # An explicit library destination also covers a title without the word paper.
    paper_import = re.search(action + r'[^，,；;。\n]{0,80}' + library, query, re.I)
    if has_selected_library and not paper_import:
        # Only infer an omitted destination, never override an explicit file target.
        paper_import = re.search(
            r'(?:把|将).+' + action + r'(?:到)?\s*[。.!！]?$', query, re.I,
        )
    return [] if paper_import and not persistent_change else [tool]


def normalize_intent_document(value: Any) -> Dict[str, Any]:
    if not isinstance(value, dict):
        return {}
    if isinstance(value.get('text'), str) and value['text'].strip():
        return {
            'version': 2,
            'revision': int(value.get('revision') or 0),
            'constraints': [value['text'].strip()],
        }
    result: Dict[str, Any] = {
        'version': 2,
        'revision': int(value.get('revision') or 0),
    }
    for field in SCALAR_FIELDS:
        text = str(value.get(field) or '').strip()
        if text:
            result[field] = text
    for field in LIST_FIELDS:
        items = value.get(field) or []
        if isinstance(items, list):
            clean = [str(item).strip() for item in items if str(item).strip()]
            if clean:
                result[field] = list(dict.fromkeys(clean))
    return result


def render_intent_section(title: str, value: Any) -> str:
    document = normalize_intent_document(value)
    visible = {k: v for k, v in document.items() if k not in {'version', 'revision'} and v}
    if not visible:
        return ''
    return (
        f'## {title}\n'
        'This is an inherited baseline. Preserve every item the user does not explicitly change.\n'
        + json.dumps(visible, ensure_ascii=False, indent=2)
    )


def _description(workflow_enabled: bool) -> str:
    scopes = (
        '- conversation: persists for later turns in this conversation.\n'
        if not workflow_enabled else
        '- conversation: persists after the current workflow run ends.\n'
        '- workflow_session: applies only to the active workflow run.\n'
        '- workflow_step: applies only to one canonical step_id from the authoritative workflow context.\n'
    )
    return f'''Update durable user intent by applying a minimal patch.

Call this before the final answer when the user changes, corrects, rejects,
narrows, or persistently emphasizes a goal, deliverable, or constraint.
Pausing, resuming, and approving a Workflow are lifecycle controls, not content
requirements; do not rewrite durable intent for these controls alone.
The stored intent is a baseline: preserve everything the user did not explicitly change.
Do not record assistant inferences, tool results, task progress, or one-off wording requests.

Available scopes for this turn:
{scopes}
Do not choose a workflow scope merely because a workflow is active. Use conversation when
the requirement must survive after the workflow ends. Workflow step discovery and lifecycle
belong to the workflow framework; do not invent a step_id.

Args:
    scope (str): One of the available scopes listed above.
    operations (List[Dict[str, str]]): Atomic patch operations. Each item must contain
        op (set/add/remove/supersede), field, value, and a short evidence excerpt copied
        from the current user request. Use set only for goal, deliverable, or
        execution_mode. Use add/remove/supersede for list fields.
        supersede.value is the EXACT OLD item being retired, never its replacement.
        Pair supersede with add on the same field in this atomic batch to store the
        new requirement. To only cancel an item without replacement, use remove.
    step_id (str, optional): Required only for workflow_step; use a canonical id already
        present in the authoritative workflow context.

Returns:
    A concise confirmation of the accepted intent patch.
'''


def build_intentwrite_tool(
    *, conversation_id: str, current_query: str, current_intent: Any = None,
    query_is_user_input: bool = True,
) -> Any:
    config: Dict[str, Any] = {
        'conversation_id': conversation_id,
        # Host continuation instructions are not new user requirements. Actual
        # late user guidance can still be appended through the steering path.
        'current_query': current_query if query_is_user_input else '',
        'current_intent': normalize_intent_document(current_intent),
        'workflow_session_id': '',
        'workflow_id': '',
        'valid_step_ids': set(),
    }

    @fc_register(host_file='NONE')
    def intentwrite(
        scope: str,
        operations: List[Dict[str, str]],
        step_id: Optional[str] = None,
    ) -> str:
        evidence_source = config['current_query']
        if not operations:
            raise ToolExecutionError('operations must not be empty.')
        clean: List[Dict[str, str]] = []
        for raw in operations:
            if not isinstance(raw, dict):
                raise ToolExecutionError('each operation must be an object.')
            op = str(raw.get('op') or '').strip()
            field = str(raw.get('field') or '').strip()
            field = FIELD_ALIASES.get(field, field)
            value = str(raw.get('value') or '').strip()
            evidence = str(raw.get('evidence') or '').strip()
            if op not in VALID_OPERATIONS or field not in INTENT_FIELDS or not value:
                raise ToolExecutionError(f'invalid intent operation: {raw!r}.')
            if op == 'set' and field not in SCALAR_FIELDS:
                raise ToolExecutionError(
                    f'set is not valid for list field {field!r}.'
                )
            if op != 'set' and field not in LIST_FIELDS:
                raise ToolExecutionError(
                    f'{op} is not valid for scalar field {field!r}.'
                )
            if not evidence or evidence not in evidence_source:
                raise ToolExecutionError(
                    'operation evidence must be copied from the current user request.'
                )
            clean.append({'op': op, 'field': field, 'value': value, 'evidence': evidence})

        for operation in clean:
            if operation['op'] == 'supersede' and not any(
                item['op'] == 'add' and item['field'] == operation['field']
                and item['value'] != operation['value'] for item in clean
            ):
                raise ToolExecutionError(
                    'supersede.value must be the exact OLD item, paired with add of the NEW '
                    'requirement on the same field. Use remove to cancel without replacement. '
                    'No intent changes were emitted.')

        allowed = {'conversation'}
        if config['workflow_session_id']:
            allowed.update({'workflow_session', 'workflow_step'})
        if scope not in allowed:
            raise ToolExecutionError(
                f'unknown scope {scope!r}; available scopes: {sorted(allowed)}.'
            )
        if scope == 'workflow_step':
            if not step_id:
                raise ToolExecutionError('step_id is required for workflow_step.')
            if step_id not in config['valid_step_ids']:
                raise ToolExecutionError(
                    f'unknown step_id {step_id!r} for the active workflow.'
                )

        _write_agent_data('intent_updated', **{
            'conversation_id': config['conversation_id'],
            'session_id': config['workflow_session_id'] if scope != 'conversation' else '',
            'scope': scope,
            'operations': clean,
            'step_id': step_id or '',
        })
        return f'Intent updated for {scope}.'

    intentwrite.__doc__ = _description(False)
    intentwrite.__annotations__ = {
        'scope': Literal['conversation'],
        'operations': List[Dict[str, str]],
        'step_id': Optional[str],
        'return': str,
    }
    intentwrite._intentwriter_config = config  # type: ignore[attr-defined]
    return intentwrite


def append_intentwrite_guidance(tool: Any, messages: List[str]) -> None:
    """Extend evidence with accepted user guidance, never assistant/tool output."""
    tool._intentwriter_config['current_query'] += '\n' + '\n'.join(messages)


def enable_workflow_intent_scopes(tool: Any, *, session_id: str, workflow_id: str,
                                  valid_step_ids: List[str]) -> Any:
    config = getattr(tool, '_intentwriter_config', None)
    if not isinstance(config, dict) or not session_id or not workflow_id:
        return tool
    config.update({
        'workflow_session_id': session_id,
        'workflow_id': workflow_id,
        'valid_step_ids': set(valid_step_ids),
    })
    tool.__doc__ = _description(True)
    tool.__annotations__ = {
        'scope': Literal['conversation', 'workflow_session', 'workflow_step'],
        'operations': List[Dict[str, str]],
        'step_id': Optional[str],
        'return': str,
    }
    return tool
