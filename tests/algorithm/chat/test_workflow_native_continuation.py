"""Core-admitted continuation uses real session guards without model planning."""
from unittest.mock import MagicMock

import pytest

from lazymind.chat.workflow import workflow_manager as manager
from lazymind.chat.workflow.native_continuation import continue_workflow
from lazymind.workflow_sdk import WorkflowClientError


async def no_planning():
    raise AssertionError('An unambiguous continuation must not invoke the planner')
    yield  # pragma: no cover


def make_tools(monkeypatch, receipts, checkpoint=None):
    cfg = {'query': '继续', 'workflow_current_query': '继续'}
    monkeypatch.setattr(manager, '_agentic_config', lambda: cfg)
    toolkit = MagicMock()
    completed = []

    def frontier(_session):
        return {'state_version': 5 + len(completed), 'ready_steps': [f'step{len(completed)}']}

    def advance(_session, version, steps, **kwargs):
        assert version == 5 + len(completed)
        assert steps[0].user_input == '', 'Lifecycle text must not become content'
        assert kwargs['retry_origin'] == 'user', 'Manual resume must not consume the automatic retry budget'
        completed.append(steps[0].step_id)
        return receipts[len(completed) - 1]

    toolkit.get_ready_steps.side_effect = frontier
    toolkit.advance_step.side_effect = advance
    tools = manager._safe_session_tools(toolkit, 'session', user_input='', checkpoint=checkpoint, retry_origin='user')
    return toolkit, tools, completed


@pytest.mark.asyncio
async def test_resume_advances_serially_to_completion_without_planning(monkeypatch):
    toolkit, tools, completed = make_tools(monkeypatch, [
        {'outcome': 'step_succeeded'}, {'status': 'completed', 'outcome': 'workflow_completed'},
    ])
    events = [item async for item in continue_workflow(tools, no_planning)]
    assert completed == ['step0', 'step1']
    assert events[-1] == ('final', '工作流已完成，最终产物已生成。')
    assert [event[1]['tag'] for event in events[:-1]] == ['tool_calls', 'tool_results'] * 2
    from lazymind.chat.service.component.tool_rendering import _tool_call_frame_text
    rendered, _ = _tool_call_frame_text(events[0][1]['tool_calls'][0], 'zh')
    assert 'advance_step' in rendered and 'step0' in rendered
    assert '****' not in rendered


@pytest.mark.asyncio
@pytest.mark.parametrize('receipt,notice', [
    ({'outcome': 'step_succeeded', 'workflow_state': {'display': {'status': 'paused'}}}, '已暂停'),
    ({'outcome': 'step_succeeded', 'workflow_state': {'display': {
        'status': 'waiting', 'approval_step_id': 'step0'}}}, '审核'),
    ({'status': 'failed', 'outcome': 'step_failed'}, '执行已停止'),
])
async def test_continuation_stops_at_pause_approval_or_failure(monkeypatch, receipt, notice):
    toolkit, tools, completed = make_tools(monkeypatch, [receipt])
    events = [item async for item in continue_workflow(tools, no_planning)]
    assert completed == ['step0']
    assert notice in events[-1][1]
    toolkit.advance_step.assert_called_once()


@pytest.mark.asyncio
async def test_pause_race_is_enforced_by_existing_session_tool(monkeypatch):
    toolkit, tools, _ = make_tools(monkeypatch, [])
    toolkit.advance_step.side_effect = WorkflowClientError('WORKFLOW_PAUSED', 'paused after frontier read')
    events = [item async for item in continue_workflow(tools, no_planning)]
    assert '已暂停' in events[-1][1]
    toolkit.advance_step.assert_called_once()


@pytest.mark.asyncio
async def test_declared_input_checkpoint_prevents_execution(monkeypatch):
    checkpoint = MagicMock()
    checkpoint.guard.return_value = {'_agent_control': {'stop': True, 'final_text': '请补充必填信息'}}
    toolkit, tools, _ = make_tools(monkeypatch, [], checkpoint)
    events = [item async for item in continue_workflow(tools, no_planning)]
    assert events[-1] == ('final', '请补充必填信息')
    toolkit.advance_step.assert_not_called()


@pytest.mark.asyncio
async def test_ambiguous_frontier_requires_planning_not_guessed_branch(monkeypatch):
    toolkit, tools, _ = make_tools(monkeypatch, [])
    toolkit.get_ready_steps.side_effect = None
    toolkit.get_ready_steps.return_value = {'ready_steps': ['left', 'right']}

    async def planner():
        yield 'final', '需要选择正确分支'

    assert [item async for item in continue_workflow(tools, planner)] == [('final', '需要选择正确分支')]
    toolkit.advance_step.assert_not_called()


@pytest.mark.parametrize('control', [None, 'resume', 'approve'])
def test_only_admitted_lifecycle_control_assembles_host_continuation(monkeypatch, control):
    client = MagicMock()
    client.get_state.return_value = {'session_id': 'session', 'status': 'active', 'state_version': 5}
    monkeypatch.setattr(manager, '_client', lambda: client)
    contribution = manager.resolve_workflow_injection(
        {'session_id': 'session', 'workflow_id': 'writer-workflow', 'native_continuation': control},
        current_query='继续',
    )
    assert bool(contribution.continuation_tools) == (control in {'resume', 'approve'})
