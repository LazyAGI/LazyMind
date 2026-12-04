"""Model-history projection for Workflow steps.

Workflow state and artifacts are durable outside the model transcript.  This
module therefore projects older, completed tool rounds on overflow. Steps that
opt into context slot release also replace superseded payloads before budgeting.
It never asks an LLM to summarize execution history.
"""
from __future__ import annotations

import json
from typing import Any, Callable, Optional

from lazyllm.tools.agent import describe_tool_turns

from .budget import build_context_budget
from .compactors import (
    format_spilled_tool_notice,
    spill_tool_result_to_workspace,
    tool_result_utf8_size,
)
from .context_estimator import estimate_non_history_tokens
from .message_fields import TOOL_OBSERVATION_KEY
from .models import ContextBudget
from .pruner import estimate_history_tokens


def _parse_slot_spec(obj: Any, fallback_key: str) -> tuple[str, str] | None:
    if not isinstance(obj, dict) or obj.get('cleared') is True:
        return None
    slot = obj.get('_context_slot')
    if isinstance(slot, str) and slot.strip():
        return slot.strip(), fallback_key
    if isinstance(slot, dict):
        name = str(slot.get('name') or '').strip()
        key = str(slot.get('key') or fallback_key).strip()
        if name:
            return name, key
    return None


def _parse_tool_payload(
    message: dict[str, Any],
) -> tuple[dict[str, Any], list[tuple[dict[str, Any], str]]] | None:
    if message.get('role') != 'tool':
        return None
    payload = None
    observation = message.get(TOOL_OBSERVATION_KEY)
    if (isinstance(observation, dict) and observation.get('ok') is not False
            and isinstance(observation.get('value'), dict)):
        payload = observation['value']
    else:
        content = message.get('content')
        if isinstance(content, dict):
            payload = content
        elif isinstance(content, str) and '_context_slot' in content:
            body = content.split('\n\n[Internal runtime notice]', 1)[0].strip()
            if not body.startswith('{'):
                return None
            try:
                payload = json.loads(body)
            except json.JSONDecodeError:
                return None
    if not isinstance(payload, dict):
        return None
    wrappers = []
    if payload.get('ok') is True and isinstance(payload.get('value'), dict):
        wrappers.append((payload, 'value'))
        payload = payload['value']
    if isinstance(payload.get('result'), dict):
        wrappers.append((payload, 'result'))
        payload = payload['result']
    return payload, wrappers


def _cleared_slot_stub(name: str, key: str, payload: Any = None) -> dict[str, Any]:
    delivered = len(str(payload.get('text') or '')) if isinstance(payload, dict) else 0
    if not delivered and isinstance(payload, dict):
        delivered = len(json.dumps(payload, ensure_ascii=False, default=str))
    return {
        '_context_slot': name, 'key': key, 'status': 'already_read_and_released', 'cleared': True,
        'chars_previously_delivered': delivered,
        'note': (
            'You already received and read this full payload on an earlier turn; '
            'the runtime released its body afterward to keep context bounded. '
            'Rely on your recorded notes and move forward; do not re-read as missing.'
        ),
    }


def _clear_superseded_slots(
    prior: list[dict[str, Any]],
    current: list[dict[str, Any]],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Project superseded slot bodies out of the model history."""
    projected = [*prior, *current]
    parsed = []
    run_start_index: dict[str, int] = {}
    last_keys: dict[str, frozenset[str]] = {}
    slot_msg_counts: dict[str, int] = {}
    for index, message in enumerate(projected):
        decoded = _parse_tool_payload(message)
        if decoded is None:
            continue
        payload, wrappers = decoded
        fallback = str(message.get('tool_call_id') or '')
        top = _parse_slot_spec(payload, fallback)
        if top is not None:
            keys = frozenset((top[1],))
            if last_keys.get(top[0]) != keys:
                run_start_index[top[0]] = index
                last_keys[top[0]] = keys
            slot_msg_counts[top[0]] = slot_msg_counts.get(top[0], 0) + 1
            parsed.append((index, payload, fallback, wrappers))
            continue
        seen_keys: dict[str, set[str]] = {}
        for value in payload.values():
            if not isinstance(value, list):
                continue
            for item in value:
                nested = _parse_slot_spec(item, fallback)
                if nested is not None:
                    seen_keys.setdefault(nested[0], set()).add(nested[1])
        if seen_keys:
            for name, key_set in seen_keys.items():
                keys = frozenset(key_set)
                if last_keys.get(name) != keys:
                    run_start_index[name] = index
                    last_keys[name] = keys
                slot_msg_counts[name] = slot_msg_counts.get(name, 0) + 1
            parsed.append((index, payload, fallback, wrappers))
    if not any(count > 1 for count in slot_msg_counts.values()):
        return prior, current

    changed = False
    for index, payload, fallback, wrappers in parsed:
        top = _parse_slot_spec(payload, fallback)
        if top is not None:
            if index >= run_start_index[top[0]]:
                continue
            updated = _cleared_slot_stub(top[0], top[1], payload)
        else:
            updated_lists: dict[str, list[Any]] = {}
            for field, value in payload.items():
                if not isinstance(value, list):
                    continue
                for item_index, item in enumerate(value):
                    nested = _parse_slot_spec(item, fallback)
                    if nested is None or index >= run_start_index[nested[0]]:
                        continue
                    if field not in updated_lists:
                        updated_lists[field] = list(value)
                    updated_lists[field][item_index] = _cleared_slot_stub(nested[0], nested[1], item)
            if not updated_lists:
                continue
            updated = {**payload, **updated_lists}

        for wrapper, field in reversed(wrappers):
            updated = {**wrapper, field: updated}
        cleared = {k: v for k, v in projected[index].items() if k != TOOL_OBSERVATION_KEY}
        if isinstance(cleared.get('content'), dict):
            cleared['content'] = updated
        else:
            cleared['content'] = json.dumps(updated, ensure_ascii=False, sort_keys=True)
        projected[index] = cleared
        changed = True
    if not changed:
        return prior, current
    split = len(prior)
    return projected[:split], projected[split:]


def _next_request_tokens(
    history: list[dict[str, Any]],
    *,
    prefix: dict[str, Any],
    current_input: Any,
    reserved_runtime_context_tokens: Any,
) -> int:
    return (
        estimate_non_history_tokens(prefix, current_input)
        + max(0, int(reserved_runtime_context_tokens or 0))
        + estimate_history_tokens(history)
    )


def _spill_old_tool_result(message: dict[str, Any], workspace: Optional[str]) -> Optional[dict[str, Any]]:
    """Return a smaller file-reference message, or None when no safe projection exists."""
    if not workspace:
        return None
    content = message.get('content')
    tool_name = str(message.get('name') or '')
    try:
        rel_path = spill_tool_result_to_workspace(workspace, tool_name, content)
    except Exception:
        return None
    if not rel_path:
        return None
    notice = format_spilled_tool_notice(
        tool_name,
        content,
        rel_path,
        tool_result_utf8_size(content),
        workspace=workspace,
    )
    projected = dict(message, content=notice)
    return projected if estimate_history_tokens([projected]) < estimate_history_tokens([message]) else None


def make_workflow_history_compactor(
    *,
    max_input_tokens: Any = None,
    llm_config: Optional[dict[str, Any]] = None,
    keep_recent: int = 2,
    workspace: Optional[str] = None,
    release_context_slots: bool = False,
) -> Callable[..., tuple[list[dict[str, Any]], list[dict[str, Any]]]]:
    """Build a deterministic history compactor for Workflow steps."""
    budget = build_context_budget(max_input_tokens, llm_config=llm_config)
    default_keep = max(0, int(keep_recent))

    def _compact(
        history: list[dict[str, Any]],
        keep_full_turns: Optional[int] = None,
        *,
        budget_provider: Optional[Callable[[], ContextBudget]] = None,
        **kwargs: Any,
    ) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
        active_budget = budget_provider() if budget_provider is not None else budget
        prior = list(history)
        current = list(kwargs.get('current_round_messages') or [])
        if release_context_slots:
            prior, current = _clear_superseded_slots(prior, current)
        prefix = kwargs.get('prefix') or {}
        current_input = kwargs.get('current_input')
        reserved = kwargs.get('reserved_runtime_context_tokens')
        total = _next_request_tokens(
            prior + current,
            prefix=prefix,
            current_input=current_input,
            reserved_runtime_context_tokens=reserved,
        )
        if total <= active_budget.effective_input_budget:
            return prior, current

        effective_keep = max(
            0,
            int(default_keep if keep_full_turns is None else keep_full_turns),
        )
        # LazyLLM owns transcript pairing; LazyMind owns the overflow policy.
        layout = kwargs.get('tool_turns')
        if layout is None:
            layout = describe_tool_turns(prior, current)
        turns = [turn for turn in layout if not turn.current]
        projected = prior + current
        split = len(prior)
        dropped: set[int] = set()

        def parts():
            return (
                [message for index, message in enumerate(projected[:split]) if index not in dropped],
                projected[split:],
            )

        def fits():
            candidate_prior, candidate_current = parts()
            return _next_request_tokens(
                candidate_prior + candidate_current,
                prefix=prefix,
                current_input=current_input,
                reserved_runtime_context_tokens=reserved,
            ) <= active_budget.effective_input_budget

        # Keep recent turn structure, but allow every result body to be replaced
        # with a recoverable reference before removing any older turns.
        for turn in turns:
            for index in turn.result_indexes:
                replacement = _spill_old_tool_result(projected[index], workspace)
                if replacement is not None:
                    projected[index] = replacement
                    if fits():
                        return parts()

        # Only completed, unprotected prior turns may be removed.
        removable = turns[:-effective_keep] if effective_keep else turns
        for turn in removable:
            dropped.update(range(turn.start, turn.stop))
            if fits():
                return parts()

        # The current turn may span both lists. Keep its structure and project
        # only result bodies as the final fallback; never delete its messages.
        for turn in layout:
            if not turn.current:
                continue
            for index in turn.result_indexes:
                replacement = _spill_old_tool_result(projected[index], workspace)
                if replacement is not None:
                    projected[index] = replacement
                    if fits():
                        return parts()
        return parts()

    return _compact
