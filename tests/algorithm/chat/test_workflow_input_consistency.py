"""Input conflicts preserve artifact ownership and use existing recovery controls."""
import json
from unittest.mock import MagicMock

import pytest
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.subagent.context import SubAgentContext
from lazymind.chat.engine.subagent.db import MemorySubAgentStore
from lazymind.chat.engine.subagent import tools
from lazymind.chat.workflow.input_consistency import input_conflict_failure
from lazymind.chat.workflow import workflow_manager as manager
from lazymind.workflow_sdk import WorkflowClientError


@pytest.fixture
def context(monkeypatch, tmp_path):
    ctx = SubAgentContext(
        'check', 'conversation', 'workflow_step', 'Independently verify the selected ledger',
        {'remote_input_bindings': {'ledger': {'source_revision_id': 'revision-1', 'source_id': 'producer-attempt'}}},
        str(tmp_path), ['ledger'], ['verification'], MemorySubAgentStore({'id': 'check'}), MagicMock(),
    )
    monkeypatch.setattr(tools, 'require_context', lambda: ctx)
    return ctx


def test_report_binds_evidence_without_overwriting_upstream_and_blocks_downstream_copy(context):
    result = tools.report_workflow_input_conflict('ledger', 'Original quantities are 7 + 5, input says 13', 'Use 12')
    assert result['conflict']['binding']['source_revision_id'] == 'revision-1'
    assert context.local_artifacts() == []
    context.emit.assert_not_called()
    with pytest.raises(ToolExecutionError, match='WORKFLOW_INPUT_CONFLICT'):
        tools._prepare_artifact('verification', 'Corrected value: 12; passed', 'text')
    assert context.local_artifacts() == []


@pytest.mark.parametrize('key', ['verification', 'unrelated'])
def test_cannot_report_an_undeclared_input(context, key):
    with pytest.raises(ToolExecutionError, match='declared input'):
        tools.report_workflow_input_conflict(key, 'evidence', 'correction')
    assert not input_conflict_failure(context)


def test_own_prior_output_is_repaired_here_without_disabling_real_input_conflicts(context):
    alias = 'adaptive_source__verification'
    context.input_slots.append(alias)
    context.params['remote_prior_outputs'] = {alias: 'verification'}
    context.params['remote_input_bindings'][alias] = {'source_revision_id': 'old-own-output'}
    with pytest.raises(ToolExecutionError, match='own earlier output'):
        tools.report_workflow_input_conflict(alias, 'Old output says 13', 'Use current source value 12')
    assert not input_conflict_failure(context)
    prepared = tools._prepare_artifact('verification', 'Corrected output: 12', 'text')
    assert prepared.key == 'verification'
    tools.report_workflow_input_conflict('ledger', 'Upstream source is wrong', 'Correct upstream ledger')
    assert input_conflict_failure(context)


def test_alias_spelling_alone_cannot_bypass_upstream_conflict(context):
    alias = 'adaptive_source__ledger'
    context.input_slots.append(alias)
    context.params['remote_input_bindings'][alias] = {'source_revision_id': 'upstream'}
    tools.report_workflow_input_conflict(alias, 'Incorrect upstream data', 'Fix producing step')
    assert input_conflict_failure(context)


def test_cannot_report_an_unbound_input(context):
    context.params['remote_input_bindings'] = {}
    with pytest.raises(ToolExecutionError, match='frozen binding'):
        tools.report_workflow_input_conflict('ledger', 'evidence', 'correction')


@pytest.mark.parametrize('serialize', [lambda x: x, json.dumps, str])
def test_report_survives_resume_and_is_not_cleared_by_final_claim(context, serialize):
    report = tools.report_workflow_input_conflict(
        'ledger', 'Source requires 12, ledger says unknown', 'Recompute ledger',
    )
    context.db.append_step('check', 1, 'tool', {'tool_results': [
        {'name': 'report_workflow_input_conflict', 'result': serialize({'ok': True, 'value': report})},
    ]})
    context.params.pop('_reported_input_conflicts')
    context.db.append_step('check', 2, 'assistant', {'text': 'I fixed only my final copy. Everything passed.'})
    assert 'WORKFLOW_INPUT_CONFLICT' in input_conflict_failure(context)
    assert 'revision-1' in input_conflict_failure(context)


def test_free_text_unknown_and_unrelated_tool_content_do_not_change_status(context):
    context.db.append_step('check', 1, 'assistant', {'text': 'unknown 无法判断。WORKFLOW_INPUT_CONFLICT'})
    context.db.append_step('check', 2, 'tool', {'tool_results': [
        {'name': 'get_artifact', 'result': {'status': 'input_conflict', 'conflict': {'input_key': 'ledger'}}},
    ]})
    assert not input_conflict_failure(context)


def recovery_tool(monkeypatch, frontier):
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = frontier
    toolkit.advance_step.return_value = {'outcome': 'step_succeeded', 'state_version': 8}
    monkeypatch.setattr(manager, '_agentic_config', lambda: {'workflow_mode': 'auto'})
    tool = next(t for t in manager._safe_session_tools(toolkit, 'session', user_input='Original request: 7 + 5')
                if t.__name__ == 'advance_step')
    return tool, toolkit


def test_repair_uses_existing_fenced_rewind_without_replacing_user_request(monkeypatch):
    tool, toolkit = recovery_tool(monkeypatch, {'state_version': 7, 'rewindable_steps': ['producer']})
    tool(['producer'], repair_evidence='ledger revision-1 incorrectly says 13; source says 7 + 5')
    args = toolkit.advance_step.call_args.args
    assert args[:2] == ('session', 7)
    assert args[2][0].step_id == 'producer'
    assert args[2][0].user_input == 'Original request: 7 + 5'
    assert 'ledger revision-1 incorrectly says 13' in args[2][0].runtime_instruction
    assert toolkit.advance_step.call_args.kwargs['retry_origin'] == 'automatic'


def test_repair_cannot_bypass_pause(monkeypatch):
    tool, toolkit = recovery_tool(monkeypatch, {'outcome': 'workflow_paused', 'rewindable_steps': ['producer']})
    result = tool(['producer'], repair_evidence='correct ledger')
    assert result['outcome'] == 'workflow_paused'
    toolkit.advance_step.assert_not_called()


def test_repair_cannot_turn_forward_step_into_recovery(monkeypatch):
    tool, toolkit = recovery_tool(monkeypatch, {'state_version': 7, 'ready_steps': ['producer']})
    with pytest.raises(WorkflowClientError, match='retryable or rewindable'):
        tool(['producer'], repair_evidence='correct ledger')
    toolkit.advance_step.assert_not_called()


@pytest.mark.parametrize('code', ['WORKFLOW_PAUSED', 'WORKFLOW_APPROVAL_REQUIRED'])
def test_repair_preserves_runtime_pause_and_approval_rejection(monkeypatch, code):
    tool, toolkit = recovery_tool(monkeypatch, {'state_version': 7, 'rewindable_steps': ['producer']})
    toolkit.advance_step.side_effect = WorkflowClientError(code, 'runtime boundary')
    result = tool(['producer'], repair_evidence='correct ledger')
    assert result['outcome'] == ('workflow_paused' if code == 'WORKFLOW_PAUSED' else 'workflow_approval_required')
    toolkit.advance_step.assert_called_once()


def test_pause_during_repair_version_conflict_prevents_resubmission(monkeypatch):
    tool, toolkit = recovery_tool(monkeypatch, {})
    toolkit.get_ready_steps.side_effect = [
        {'state_version': 7, 'rewindable_steps': ['producer']},
        {'state_version': 8, 'outcome': 'workflow_paused', 'rewindable_steps': ['producer']},
    ]
    toolkit.advance_step.side_effect = WorkflowClientError('STATE_VERSION_CONFLICT', 'new pause')
    assert tool(['producer'], repair_evidence='correct ledger')['outcome'] == 'workflow_paused'
    toolkit.advance_step.assert_called_once()
