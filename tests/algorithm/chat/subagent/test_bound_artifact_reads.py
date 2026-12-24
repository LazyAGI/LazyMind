import json
from unittest.mock import Mock

import lazyllm
import pytest
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.subagent import tools
from lazymind.chat.engine.subagent.context import SubAgentContext


@pytest.fixture
def bound_context(tmp_path, monkeypatch):
    ctx = SubAgentContext('attempt', 'chat', 'workflow_step', 'revise', {}, str(tmp_path),
                          ['adaptive_source__notes'], ['notes'], Mock(), lambda event: None)
    ctx.params.update({
        'remote_inputs': {'adaptive_source__notes': {'pages': ['first', 'second', 'third']}},
        'remote_prior_outputs': {'adaptive_source__notes': 'notes'},
        'remote_input_types': {'adaptive_source__notes': 'json'},
        'remote_input_value_slots': ['adaptive_source__notes'],
    })
    monkeypatch.setattr(tools, 'require_context', lambda: ctx)
    monkeypatch.setattr(tools, '_public_workflow_artifacts', Mock(side_effect=AssertionError('unfrozen read')))
    previous = lazyllm.globals.get('agentic_config')
    try:
        lazyllm.globals['agentic_config'] = {'workflow_session_id': 'session'}
        yield ctx
    finally:
        if previous is None:
            lazyllm.globals.pop('agentic_config', None)
        else:
            lazyllm.globals['agentic_config'] = previous
    ctx.db.load_artifacts.assert_not_called()


def test_partial_edit_reads_frozen_source_by_original_name_and_preserves_other_entries(bound_context):
    text, content_type = tools._resolve_artifact_text(bound_context, 'notes')
    assert content_type == 'json'
    notes = json.loads(text)
    notes['pages'][1] = 'revised'
    bound_context.write_draft('notes', content_type, json.dumps(notes), pending_commit=False)
    assert json.loads(tools._resolve_artifact_text(bound_context, 'notes')[0]) == {
        'pages': ['first', 'revised', 'third'],
    }
    assert tools.get_artifact('adaptive_source__notes')['artifacts'][0]['value']['data'] == {
        'pages': ['first', 'second', 'third'],
    }


def test_explicit_current_binding_wins_over_checkpoint(bound_context):
    bound_context.params['remote_inputs']['notes'] = {'pages': ['current']}
    bound_context.params['remote_input_types']['notes'] = 'json'
    bound_context.params['remote_input_value_slots'].append('notes')
    assert json.loads(tools._resolve_artifact_text(bound_context, 'notes')[0])['pages'] == ['current']


def test_empty_bound_input_does_not_fall_back_to_stale_outputs(bound_context):
    bound_context.params['remote_inputs']['adaptive_source__notes'] = []
    assert tools._resolve_artifact_text(bound_context, 'notes') == (None, 'text')
    assert tools.get_artifact('notes')['status'] == 'empty'


def test_missing_checkpoint_and_ambiguous_mapping_fail_explicitly(bound_context):
    bound_context.params['remote_inputs'].clear()
    with pytest.raises(ToolExecutionError, match='unavailable'):
        tools._resolve_artifact_text(bound_context, 'notes')
    bound_context.params['remote_prior_outputs']['another_source'] = 'notes'
    with pytest.raises(ToolExecutionError, match='Ambiguous'):
        tools._resolve_artifact_text(bound_context, 'notes')


def test_checkpoint_cannot_be_patched(bound_context):
    with pytest.raises(ToolExecutionError, match='read-only'):
        tools.patch_artifact('adaptive_source__notes', {'pages': ['changed']}, 'json_merge')
    assert bound_context.read_draft('adaptive_source__notes') is None


def test_current_attempt_output_supersedes_its_checkpoint(bound_context):
    bound_context.record_local_artifact('notes', 'json', {'data': {'pages': ['published']}}, 1)
    assert json.loads(tools._resolve_artifact_text(bound_context, 'notes')[0])['pages'] == ['published']
    assert 'published' in json.dumps(tools.get_artifact('notes', start_line=1, end_line=20))
    assert tools.get_artifact('adaptive_source__notes')['artifacts'][0]['value']['data']['pages'][0] == 'first'


def test_unbound_output_still_respects_selected_human_revision(bound_context, monkeypatch):
    bound_context.params.clear()
    bound_context.record_local_artifact('notes', 'text', {'text': 'old local output'}, 1)
    monkeypatch.setattr(tools, '_public_workflow_artifacts', lambda session, key: [
        {'content_type': 'text', 'value': {'text': 'selected human revision'}},
    ])
    assert tools._resolve_artifact_text(bound_context, 'notes') == ('selected human revision', 'text')


@pytest.mark.parametrize('transport', ['value', 'path'])
def test_bound_text_and_list_order_are_shared_by_tool_and_internal_reader(bound_context, tmp_path, transport):
    values = ['第二项', '第一项']
    params = bound_context.params
    params['remote_input_types']['adaptive_source__notes'] = 'text'
    if transport == 'path':
        paths = []
        for index, text in enumerate(values):
            path = tmp_path / f'{index}.txt'
            path.write_text(text)
            paths.append(str(path))
        params['remote_inputs']['adaptive_source__notes'] = paths
        params['remote_input_value_slots'] = []
    else:
        params['remote_inputs']['adaptive_source__notes'] = values
    assert tools._resolve_artifact_text(bound_context, 'notes', 2) == ('第一项', 'text')
    result = tools.get_artifact('notes', sort_order=2)
    assert len(result['artifacts']) == 1
    assert tools._resolve_artifact_text(bound_context, 'notes', 3) == (None, 'text')


def test_unreadable_frozen_file_is_not_replaced_by_session_state(bound_context, tmp_path):
    bound_context.params['remote_inputs']['adaptive_source__notes'] = str(tmp_path / 'missing.json')
    bound_context.params['remote_input_value_slots'] = []
    with pytest.raises(ToolExecutionError, match='no readable text'):
        tools._resolve_artifact_text(bound_context, 'notes')
