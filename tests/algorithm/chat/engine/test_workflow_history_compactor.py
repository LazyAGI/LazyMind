from __future__ import annotations

import json

import pytest
from lazyllm.tools.agent.base import TOOL_OBSERVATION_KEY, attachable_tool_observation

from lazymind.chat.engine.agent_runtime.workflow_compactor import (
    make_workflow_history_compactor,
)
from lazymind.chat.engine.subagent.context import SubAgentContext
from lazymind.chat.engine.subagent.runner import _build_subagent_plan


def _tool_turn(call_id: str, result: str, *, assistant_content: str = '') -> list[dict]:
    return [
        {
            'role': 'assistant',
            'content': assistant_content,
            'tool_calls': [{
                'id': call_id,
                'function': {'name': 'read_file', 'arguments': '{}'},
            }],
        },
        {
            'role': 'tool',
            'tool_call_id': call_id,
            'name': 'read_file',
            'content': result,
        },
    ]


def _compact(
    history: list[dict], *, workspace: str, keep_recent: int = 0, release_context_slots: bool = False,
):
    return make_workflow_history_compactor(
        max_input_tokens='32K',
        workspace=workspace,
        keep_recent=keep_recent,
        release_context_slots=release_context_slots,
    )(
        history,
        prefix={'system_prompt': 'workflow system'},
        current_input='complete the current workflow step',
        current_round_messages=[],
    )


def test_workflow_history_is_unchanged_when_complete_request_fits(tmp_path):
    history = _tool_turn('call-1', 'small result')

    prior, current = _compact(history, workspace=str(tmp_path))

    assert prior == history
    assert current == []
    assert not (tmp_path / 'tool_spills').exists()


def test_workflow_overflow_replaces_old_tool_result_with_workspace_reference(tmp_path):
    history = _tool_turn('call-1', 'x' * 120_000)

    prior, _current = _compact(history, workspace=str(tmp_path))

    assert prior[0] == history[0]
    assert prior[1]['tool_call_id'] == 'call-1'
    assert prior[1]['content'].startswith('[Large tool result offloaded to workspace]')
    assert list((tmp_path / 'tool_spills').glob('read_file_*.txt'))


def test_workflow_overflow_drops_old_complete_turn_before_recent_turn(tmp_path):
    history = (
        _tool_turn('old', 'old result', assistant_content='z' * 120_000)
        + _tool_turn('recent', 'fresh result')
    )

    prior, _current = _compact(history, workspace=str(tmp_path), keep_recent=1)

    assert [message.get('tool_call_id') for message in prior if message['role'] == 'tool'] == ['recent']
    assert [call['id'] for message in prior if message['role'] == 'assistant'
            for call in message.get('tool_calls', [])] == ['recent']


def test_workflow_overflow_spills_protected_recent_result_without_dropping_pair(tmp_path):
    history = _tool_turn('recent', 'x' * 120_000)

    prior, _current = _compact(history, workspace=str(tmp_path), keep_recent=1)

    assert prior[0]['tool_calls'][0]['id'] == 'recent'
    assert prior[1]['tool_call_id'] == 'recent'
    assert 'workspace://tool_spills/' in prior[1]['content']


def test_workflow_overflow_can_reference_current_tool_result_without_removing_pair(tmp_path):
    current_turn = _tool_turn('active', 'x' * 120_000)
    compactor = make_workflow_history_compactor(
        max_input_tokens='32K', workspace=str(tmp_path), keep_recent=2,
    )

    prior, compacted_current = compactor(
        [current_turn[0]],
        prefix={'system_prompt': 'workflow system'},
        current_input='complete the current workflow step',
        current_round_messages=[current_turn[1]],
    )

    assert prior == [current_turn[0]]
    assert compacted_current[0]['tool_call_id'] == 'active'
    assert compacted_current[0]['content'].startswith('[Large tool result offloaded to workspace]')


def test_interleaved_message_does_not_make_tool_turn_removable(tmp_path):
    history = [
        _tool_turn('call-1', 'x' * 120_000)[0],
        {'role': 'user', 'content': 'do not drop this message'},
        _tool_turn('call-1', 'x' * 120_000)[1],
    ]

    prior, _current = _compact(history, workspace=str(tmp_path))

    assert prior == history


def test_partial_current_result_split_preserves_pair_and_can_spill(tmp_path):
    history = [{
        'role': 'assistant', 'content': '', 'tool_calls': [
            {'id': 'a', 'function': {'name': 'read_file', 'arguments': '{}'}},
            {'id': 'b', 'function': {'name': 'read_file', 'arguments': '{}'}},
        ],
    }, {'role': 'tool', 'name': 'read_file', 'tool_call_id': 'a', 'content': 'x' * 120_000}]
    current = [{'role': 'tool', 'name': 'read_file', 'tool_call_id': 'b', 'content': 'fresh'}]
    compact = make_workflow_history_compactor(max_input_tokens='32K', workspace=str(tmp_path), keep_recent=0)
    prior, result = compact(history, current_round_messages=current)
    assert prior[0] == history[0]
    assert prior[1]['content'].startswith('[Large tool result offloaded to workspace]')
    assert result == current


def test_duplicate_call_ids_do_not_make_round_removable(tmp_path):
    history = _tool_turn('duplicate', 'x' * 120_000)
    history[0]['tool_calls'].append(dict(history[0]['tool_calls'][0]))
    prior, _ = _compact(history, workspace=str(tmp_path))
    assert prior == history


def test_workflow_spill_locator_uses_workspace_uri(tmp_path):
    prior, _ = _compact(_tool_turn('call-1', 'x' * 120_000), workspace=str(tmp_path))
    spill = next((tmp_path / 'tool_spills').glob('read_file_*.txt'))
    assert f'File path: workspace://tool_spills/{spill.name}' in prior[1]['content']


def test_workflow_releases_previous_batch_and_preserves_unrelated_results(tmp_path):
    prefix = _tool_turn('prefix', 'manuscript')
    schema = {'material_id': 'contract:schema', 'text': 'review schema'}
    first_slot = {'name': 'review_batch', 'key': 'batch-1'}
    first = _tool_turn('first', json.dumps({'ok': True, 'value': {
        'result': {'materials': [schema, {'_context_slot': first_slot, 'text': 'first page'}]},
        'total': 2,
    }, 'trace_id': 'first'}))
    second_payload = {'result': {'_context_slot': first_slot, 'text': 'second page'}, 'trace_id': 'second'}
    second = _tool_turn('second', str(second_payload))
    second[1][TOOL_OBSERVATION_KEY] = attachable_tool_observation({'ok': True, 'value': second_payload})
    latest = _tool_turn('latest', json.dumps({
        '_context_slot': {'name': 'review_batch', 'key': 'batch-2'}, 'text': 'new batch',
    }))
    current_batch = prefix + first + second

    prior, _ = _compact(current_batch, workspace=str(tmp_path), release_context_slots=True)
    assert prior == current_batch

    prior, _ = _compact(current_batch + latest, workspace=str(tmp_path), release_context_slots=True)
    assert prior[:2] == prefix and prior[-2:] == latest
    first_result = json.loads(prior[3]['content'])
    second_result = json.loads(prior[5]['content'])
    assert first_result['ok'] is True and first_result['trace_id'] == 'first'
    assert first_result['value']['total'] == 2
    assert second_result['trace_id'] == 'second'
    materials = first_result['value']['result']['materials']
    assert materials[0] == schema
    for record in (materials[1], second_result['result']):
        assert record['key'] == 'batch-1' and record['cleared'] is True
    assert json.loads(first[1]['content'])['value']['result']['materials'][1]['text'] == 'first page'
    assert second[1]['content'] == str(second_payload)


@pytest.mark.parametrize(('params', 'releases_slots'), [
    ({'workflow_id': 'paper-writing', 'step_id': 'peer_review'}, True),
    ({'workflow_ref': 'builtin:paper-writing', 'step_id': 'peer_review'}, True),
    ({'workflow_id': 'paper-writing', 'step_id': 'write_document'}, False),
    ({'workflow_id': 'ppt-workflow', 'step_id': 'generate_ppt'}, False),
    ({'workflow_id': 'another-workflow', 'step_id': 'peer_review'}, False),
])
def test_context_slot_release_is_scoped_to_paper_review(tmp_path, params, releases_slots):
    history = []
    for key in ('batch-1', 'batch-2'):
        history += _tool_turn(key, json.dumps({'_context_slot': {'name': 'review_batch', 'key': key}, 'text': key}))

    ctx = SubAgentContext(
        task_id='slot-release', conversation_id='conversation', agent_type='workflow_step',
        objective='process tool results', params=params, workspace_path=str(tmp_path),
        input_slots=[], output_slots=[], db=None, emit=lambda _: None,
    )
    plan = _build_subagent_plan(ctx, None, tools=[], tool_prompt_appendices={})
    prior, current = plan.execution_options.history_compactor(
        history[:-1], current_round_messages=history[-1:],
    )

    assert current == history[-1:]
    if releases_slots:
        assert json.loads(prior[1]['content'])['cleared'] is True
    else:
        assert prior == history[:-1]
