"""Bounded orchestration uses existing execution and control boundaries."""
from unittest.mock import MagicMock

import pytest

from lazymind.chat.workflow import workflow_manager as manager
from lazymind.workflow_sdk import WorkflowClientError


def frontier(version, ready=('one',), **extra):
    return {'state_version': version, 'ready_steps': list(ready),
            'ready_step_details': [{'step_id': s, 'mode': 'auto', 'requires_approval': False} for s in ready],
            **extra}


@pytest.fixture
def serial(monkeypatch):
    toolkit = MagicMock()
    monkeypatch.setattr(manager, '_agentic_config', lambda: {'workflow_mode': 'auto'})
    cancel = MagicMock(return_value=False)
    monkeypatch.setattr('lazymind.chat.engine.agent_runtime.cancellation.make_cancel_stop_condition', lambda: cancel)
    tool = next(t for t in manager._safe_session_tools(toolkit, 'session', user_input='original quantities')
                if t.__name__ == 'advance_ready_steps')
    return tool, toolkit, cancel


def test_serial_scope_runs_three_steps_through_existing_execution(serial):
    tool, toolkit, _ = serial
    toolkit.get_ready_steps.side_effect = [frontier(1), frontier(2, ['two']), frontier(3, ['verify'])]
    toolkit.advance_step.side_effect = [
        {'state_version': 1, 'workflow_state': {'state_version': 2}, 'outcome': 'step_succeeded'},
        {'state_version': 2, 'workflow_state': {'state_version': 3}, 'outcome': 'step_succeeded'},
        {'state_version': 4, 'status': 'completed', 'outcome': 'workflow_completed'},
    ]
    result = tool(['one', 'two', 'verify'])
    assert result['status'] == 'completed'
    assert result['advanced_steps'] == ['one', 'two', 'verify']
    assert [c.args[1] for c in toolkit.advance_step.call_args_list] == [1, 2, 3]
    assert [c.args[2][0].step_id for c in toolkit.advance_step.call_args_list] == ['one', 'two', 'verify']
    assert all(c.args[2][0].user_input == 'original quantities' for c in toolkit.advance_step.call_args_list)


@pytest.mark.parametrize('synthetic_source', ['driver', 'adaptive_answer', None])
def test_controller_guidance_is_not_forwarded_as_a_step_edit(monkeypatch, synthetic_source):
    cfg = {'enable_workflow': True}
    monkeypatch.setattr(manager, '_agentic_config', lambda: cfg)
    client = MagicMock()
    monkeypatch.setattr(manager, '_client', lambda: client)
    query = '读取当前版本与版本比较记录后继续。'
    contribution = manager.resolve_workflow_injection(
        {'session_id': 'session', 'workflow_id': 'ppt-workflow',
         'workflow_mode': 'auto', 'synthetic_source': synthetic_source},
        current_query=query,
    )
    cfg.update(contribution.agentic_config_patch)
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = frontier(1)
    toolkit.advance_step.return_value = {'state_version': 2, 'outcome': 'workflow_completed'}
    tool = next(t for t in manager._safe_session_tools(toolkit, 'session', user_input=query)
                if t.__name__ == 'advance_step')
    tool(['one'])
    command = toolkit.advance_step.call_args.args[2][0]
    assert command.user_input == ('' if synthetic_source else query)
    # A trusted continuation for one session cannot erase another task's input.
    assert manager._step_request_input('修改第2页标题', 'other-session') == '修改第2页标题'


@pytest.mark.parametrize('next_frontier', [
    frontier(2, ['outside']), frontier(2, ['two', 'branch']), frontier(2, ['one']),
    frontier(2, ['two'], retryable_steps=['broken']),
    frontier(2, ['two'], continue_steps=['review']),
    frontier(2, ['two'], ready_step_details=[{'step_id': 'two', 'mode': 'human', 'requires_approval': True}]),
    frontier(2, ['two'], ready_step_details=[]),
    frontier(2, ['two'], outcome='workflow_paused'),
    frontier(3, ['two']),
])
def test_serial_stops_without_submitting_past_a_boundary(serial, next_frontier):
    tool, toolkit, _ = serial
    toolkit.get_ready_steps.side_effect = [frontier(1), next_frontier]
    toolkit.advance_step.return_value = {
        'state_version': 1, 'workflow_state': {'state_version': 2}, 'outcome': 'step_succeeded',
    }
    tool(['one', 'two'])
    assert toolkit.advance_step.call_count == 1


@pytest.mark.parametrize('receipt', [
    {'status': 'failed', 'outcome': 'step_failed'},
    {'status': 'failed', 'outcome': 'workflow_acceptance_failed'},
    {'outcome': 'workflow_paused'},
    {'outcome': 'workflow_adjusted'},
    {'outcome': 'step_succeeded', 'workflow_state': {'display': {'status': 'waiting', 'approval_step_id': 'one'}}},
])
def test_serial_preserves_existing_receipt_boundaries(serial, receipt):
    tool, toolkit, _ = serial
    toolkit.get_ready_steps.return_value = frontier(1)
    toolkit.advance_step.return_value = {**receipt, 'state_version': 2}
    result = tool(['one', 'two'])
    assert toolkit.advance_step.call_count == 1
    if receipt['outcome'] == 'workflow_acceptance_failed':
        assert result['_agent_control']['reason'] == 'workflow_acceptance_failed'


def test_serial_state_race_returns_control_without_retry(serial):
    tool, toolkit, _ = serial
    toolkit.get_ready_steps.side_effect = [frontier(1), frontier(2)]
    toolkit.advance_step.side_effect = WorkflowClientError('STATE_VERSION_CONFLICT', 'edited concurrently')
    result = tool(['one', 'two'])
    assert result['outcome'] == 'workflow_state_changed'
    assert toolkit.advance_step.call_count == 1


def test_serial_checks_existing_chat_cancellation_between_steps(serial):
    from lazymind.chat.engine.agent_runtime.cancellation import UserCancelledError
    tool, toolkit, cancel = serial
    cancel.side_effect = [False, False, UserCancelledError('stopped')]
    toolkit.get_ready_steps.return_value = frontier(1)
    toolkit.advance_step.return_value = {
        'state_version': 1, 'workflow_state': {'state_version': 2}, 'outcome': 'step_succeeded',
    }
    with pytest.raises(UserCancelledError):
        tool(['one', 'two'])
    assert toolkit.advance_step.call_count == 1


def test_serial_respects_existing_input_checkpoint(monkeypatch):
    monkeypatch.setattr(manager, '_agentic_config', lambda: {})
    checkpoint, toolkit = MagicMock(), MagicMock()
    waiting = {'status': 'waiting', 'outcome': 'workflow_input_required'}
    checkpoint.guard.return_value = waiting
    toolkit.get_ready_steps.return_value = frontier(1)
    tool = next(t for t in manager._safe_session_tools(toolkit, 'session', checkpoint=checkpoint)
                if t.__name__ == 'advance_ready_steps')
    assert tool(['one', 'two'])['outcome'] == 'workflow_input_required'
    toolkit.advance_step.assert_not_called()


def test_serial_yields_to_existing_steering_inbox_without_consuming_it(serial, monkeypatch):
    tool, toolkit, _ = serial
    pending = MagicMock(side_effect=[False, False, True])
    monkeypatch.setattr('lazymind.chat.engine.agent_runtime.steering.steering_registry.has_pending_for_session', pending)
    toolkit.get_ready_steps.side_effect = [frontier(1), frontier(2, ['two'])]
    toolkit.advance_step.return_value = {
        'state_version': 1, 'workflow_state': {'state_version': 2}, 'outcome': 'step_succeeded',
    }
    result = tool(['one', 'two'])
    assert result['serial_control_boundary'] == 'user_guidance'
    assert result['advanced_steps'] == ['one']
    assert toolkit.advance_step.call_count == 1
