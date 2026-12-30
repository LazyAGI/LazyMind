"""Runtime extension for PPT workflow attempts, including pinned legacy revisions."""
from __future__ import annotations

import json
import os
from typing import Any

from lazymind.chat.engine.subagent.extensions import RuntimeExtension


_PUBLICATION_TOOLS = ('ppt_list_pages', 'ppt_publish_pages', 'ppt_edit_page_html', 'ppt_edit_pages_html')
_FONT_UNAVAILABLE_PREFIX = '请求的字体不可用：'


def is_ppt_workflow(params: dict) -> bool:
    return params.get('workflow_id') == 'ppt-workflow' or params.get('workflow_ref') == 'builtin:ppt-workflow'


def _json_object(value: Any) -> dict[str, Any]:
    if isinstance(value, dict):
        return value
    if isinstance(value, (str, bytes, bytearray)):
        try:
            decoded = json.loads(value)
        except ValueError:
            return {}
        if isinstance(decoded, dict):
            return decoded
    return {}


def _deck_key(path: str | None) -> str:
    if not isinstance(path, str) or not path.strip() or '\0' in path:
        return ''
    return os.path.normcase(os.path.realpath(os.path.expanduser(path.strip())))


def _publication_covers(target: tuple[str, ...], pages: set[str], expected: list[int]) -> bool:
    start = end = 0
    if target[0] == 'ppt_run_stage':
        if target[2] == 'page-html':
            return target[3] in pages
        try:
            start, end = map(int, target[3:])
        except (TypeError, ValueError):
            return False
    # A complete deck may still contain old versions inside the requested range.
    requested = {str(n) for n in expected if isinstance(n, int) and n >= start and (not end or n <= end)}
    return bool(requested) and requested <= pages


def _record_publication(state: dict, deck: str, receipt: dict) -> None:
    # A failed redraw can leave the previous deck fully published. Count only
    # successful writes after the failure, never the listing itself.
    if not deck or not state['failures']:
        return
    pages = state['republished'].setdefault(deck, set())
    published = receipt.get('published')
    if isinstance(published, dict):
        published = [published, *(receipt.get('recovered_published') or [])]
    if isinstance(published, list):
        pages.update(str(p['page']) for p in published
                     if isinstance(p, dict) and p.get('page') and p.get('ok') is not False)
    if receipt.get('page') and receipt.get('published_count'):
        pages.add(str(receipt['page']))
    if pages and receipt.get('fully_published') is True:
        failures = state['failures']
        for key in list(failures):
            if key[1] == deck and key[0] in ('ppt_generate_pages', 'ppt_run_stage'):
                if _publication_covers(key, pages, receipt.get('expected_pages') or []):
                    failures.pop(key)


def _record_tool_step(step: dict[str, Any], state: dict[str, Any]) -> None:
    """Track failed render targets without treating their published placeholders as success."""
    pending = state.setdefault('pending', {})
    failures = state.setdefault('failures', {})
    republished = state.setdefault('republished', {})
    for call in step.get('tool_calls') or []:
        if not isinstance(call, dict):
            continue
        name = call.get('name')
        if name not in ('ppt_run_stage', 'ppt_generate_pages', 'ppt_plan_page_prompts'):
            continue
        args = _json_object(call.get('args'))
        deck = _deck_key(args.get('deck_dir'))
        if name == 'ppt_run_stage':
            stage = str(args.get('stage') or '').strip().lower()
            if stage == 'page-html':
                target = (name, deck, stage, str(args.get('page') or ''))
            elif stage == 'batch-page-html':
                target = (name, deck, stage, str(args.get('start_page') or 0), str(args.get('end_page') or 0))
            else:
                continue
        else:
            target = (name, deck)
        pending[str(call.get('id') or '')] = target

    for result in step.get('tool_results') or []:
        if not isinstance(result, dict):
            continue
        name = result.get('name')
        if name not in _PUBLICATION_TOOLS and name not in (
                'ppt_generate_pages', 'ppt_run_stage', 'ppt_plan_page_prompts', 'ppt_replace_deck_fonts'):
            continue
        payload = _json_object(result.get('result', result.get('content')))
        if name in _PUBLICATION_TOOLS:
            publication = _json_object(payload.get('value'))
            if payload.get('ok') is True:
                _record_publication(state, _deck_key(publication.get('deck_dir')), publication)
            continue
        if name == 'ppt_replace_deck_fonts':
            reason = payload.get('error') or (payload.get('value') if payload.get('ok') is False else None)
            if reason:
                reason = str(reason)
                if reason.startswith(_FONT_UNAVAILABLE_PREFIX):
                    reason += '。请安装或导入相应字体，或选择当前可用的字体。'
                state['font_edit_failure'] = reason[:2000]
            elif payload.get('ok') is True:
                edit = _json_object(payload.get('value'))
                missing_font = state.get('font_edit_failure', '').startswith(_FONT_UNAVAILABLE_PREFIX)
                if edit.get('published_count') and (edit.get('target_font') or not missing_font):
                    state.pop('font_edit_failure', None)
            continue
        call_id = str(result.get('tool_call_id') or result.get('id') or '')
        target = pending.pop(call_id, None)
        if target is None and name in ('ppt_generate_pages', 'ppt_plan_page_prompts'):
            target = (name, '')
        if target is None or target[0] != name:
            continue
        if name == 'ppt_plan_page_prompts':
            # Raised tool errors are serialized as {error: ...}; successful
            # planning returns counts without a status or ok flag.
            value = _json_object(payload.get('value')) if payload.get('ok') is True else payload
            reason = value.get('error') or (payload.get('value') if payload.get('ok') is False else None)
            if reason:
                failures[target] = f'{name}: {reason}'[:2000]
            elif isinstance(value.get('page_count'), int) and value['page_count'] > 0:
                failures.pop(target, None)
            continue
        if name == 'ppt_generate_pages' and not target[1]:
            # Automatic deck discovery reports the resolved path in the result
            # or in the trailing metadata of a ToolExecutionError.
            value = payload.get('value', payload)
            if isinstance(value, str) and payload.get('ok') is False:
                value = value.rpartition('; meta=')[2]
            target = (name, _deck_key(payload.get('deck_dir') or _json_object(value).get('deck_dir')))
        if payload.get('ok') is False:
            reason = payload.get('value') or payload.get('error') or 'generation failed'
        else:
            if payload.get('ok') is True:
                payload = _json_object(payload.get('value'))
            if payload.get('status') == 'ok' and not payload.get('failed'):
                failures.pop(target, None)
                _record_publication(state, target[1], payload)
                continue
            if payload.get('status') not in ('failed', 'partial', 'skipped') and not payload.get('failed'):
                continue
            reason = payload.get('error') or payload.get('failed_detail') or payload.get('reason') or payload
        if name == 'ppt_run_stage' and target[2] == 'page-html':
            republished.get(target[1], set()).discard(target[3])
        else:
            republished.pop(target[1], None)
        failures[target] = f'{name}: {reason}'[:2000]


def _completion_failure(state: dict[str, Any]) -> tuple[str, str] | None:
    if font_failure := state.get('font_edit_failure'):
        return 'ppt_font_edit_failed', font_failure
    failures = state.get('failures')
    if failures:
        return 'ppt_generation_incomplete', '\n'.join(failures.values())
    return None


def runtime_extension(params: dict[str, Any]) -> RuntimeExtension:
    checks_generation = params.get('step_id') in ('generate_ppt', 'plan_page_prompts')
    return RuntimeExtension(
        include_reasoning=False,
        # Older HTML steps offered an export tool that writes to the native-only slot.
        disabled_tools=('ppt_export_deck',) if params.get('step_id') == 'generate_ppt' else (),
        tool_call_limits={'ppt_generate_background_images': 1},
        on_tool_step=_record_tool_step if checks_generation else None,
        completion_failure=_completion_failure if checks_generation else None,
    )
