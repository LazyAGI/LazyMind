"""User retries continue through the real agent loop until a workflow boundary."""
import json
import uuid
from unittest.mock import MagicMock

import lazyllm
import pytest
from lazyllm.tools import ReactAgent

from lazymind.chat.workflow import workflow_manager as manager
from lazymind.workflow_sdk import WorkflowClientError


def run_agent(tool, steps, tmp_path):
    class Model:
        def __init__(self):
            self._module_id = uuid.uuid4().hex
            self.calls = 0

        def share(self, **kwargs):
            return self

        def used_by(self, module_id):
            return self

        def __call__(self, *args, **kwargs):
            assert self.calls < len(steps), 'Agent continued beyond the workflow boundary'
            step = steps[self.calls]
            self.calls += 1
            return {'content': '', 'tool_calls': [{
                'id': f'advance-{self.calls}', 'type': 'function',
                'function': {'name': tool.__name__, 'arguments': json.dumps(
                    {'step_ids': [step]} if tool.__name__ == 'advance_step' else {},
                )},
            }]}

    with lazyllm.locals._scope():
        model = Model()
        agent = ReactAgent(model, [tool], workspace=str(tmp_path), force_summarize=True,
                           enable_builtin_tools=False, sandbox=None)
        result = agent('重试并继续执行')
    assert model.calls == len(steps)
    return result


@pytest.fixture
def retry_tool(monkeypatch):
    cfg = {'user_authorized_workflow_retry': True}
    monkeypatch.setattr(manager, '_agentic_config', lambda: cfg)
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = {
        'state_version': 7, 'retryable_steps': ['generate_backgrounds'], 'ready_steps': ['build_outline'],
    }
    toolkit.get_workflow_state.return_value = {}

    def create(workflow_id='ppt-workflow', checkpoint=None):
        return next(tool for tool in manager._safe_session_tools(
            toolkit, 'session', '重试', checkpoint=checkpoint, workflow_context={'workflow_id': workflow_id},
        ) if tool.__name__ == 'advance_step')

    return toolkit, cfg, create


@pytest.mark.parametrize('workflow_id', ['ppt-workflow', 'writer-workflow', 'paper-writing'])
@pytest.mark.parametrize('conflict', [False, True])
def test_successful_retry_continues_except_for_paper(retry_tool, tmp_path, workflow_id, conflict):
    toolkit, cfg, create = retry_tool
    responses = [WorkflowClientError('STATE_VERSION_CONFLICT', 'stale')] if conflict else []
    toolkit.advance_step.side_effect = responses + [
        {'status': 'active', 'outcome': 'step_succeeded', 'ready_steps': ['build_outline']},
        {'status': 'completed', 'outcome': 'workflow_completed'},
    ]
    steps = ['generate_backgrounds'] + ([] if workflow_id == 'paper-writing' else ['build_outline'])
    run_agent(create(workflow_id), steps, tmp_path)
    calls = toolkit.advance_step.call_args_list
    assert [call.args[2][0].step_id for call in calls] == (['generate_backgrounds'] if conflict else []) + steps
    assert [call.kwargs['retry_origin'] for call in calls] == (
        (['user'] if conflict else []) + ['user'] + ['automatic'] * (len(steps) - 1)
    )
    assert not cfg.get('user_authorized_workflow_retry')


@pytest.mark.parametrize('receipt', [
    {'status': 'failed', 'outcome': 'step_failed', 'retryable_steps': ['generate_backgrounds']},
    {'status': 'active', 'outcome': 'step_succeeded', 'workflow_state': {'display': {'status': 'paused'}}},
    {'status': 'active', 'outcome': 'step_succeeded', 'workflow_state': {'display': {
        'status': 'waiting', 'approval_step_id': 'generate_backgrounds',
    }}},
    {'status': 'active', 'workflow_state': {'attempt_history': {'generate_backgrounds': [{
        'attempt': 2, 'status': 'cancelled', 'input_required': {'question': '请选择需要生成的底图风格'},
    }]}}},
])
def test_retry_respects_failure_pause_approval_and_question(retry_tool, tmp_path, receipt):
    toolkit, cfg, create = retry_tool
    toolkit.advance_step.return_value = receipt
    run_agent(create(), ['generate_backgrounds'], tmp_path)
    toolkit.advance_step.assert_called_once()
    assert not cfg.get('user_authorized_workflow_retry')


def adaptive_question_state():
    return {'status': 'active', 'display': {
        'status': 'waiting_input', 'input_step_id': 'generate_backgrounds',
        'input_request': {'adaptive': True, 'artifact_id': 'version-1',
                          'questions': [{'id': 'adaptive-help', 'text': '请选择地点'}]},
    }}


def test_adaptive_help_stops_agent_after_step_without_another_model_turn(retry_tool, tmp_path):
    toolkit, cfg, create = retry_tool
    toolkit.advance_step.return_value = {
        'outcome': 'workflow_adjusted', 'workflow_state': adaptive_question_state(),
        'ready_steps': ['generate_backgrounds'],
    }
    result = run_agent(create(), ['generate_backgrounds'], tmp_path)
    assert '工作流面板' in result
    toolkit.advance_step.assert_called_once()


@pytest.mark.parametrize('tool_name', ['get_workflow_state', 'get_ready_steps', 'advance_step'])
def test_pending_adaptive_help_blocks_queries_and_execution_until_panel_answer(retry_tool, tmp_path, tool_name):
    toolkit, cfg, _ = retry_tool
    toolkit.get_workflow_state.return_value = adaptive_question_state()
    frontier = toolkit.get_ready_steps.return_value
    toolkit.get_ready_steps.return_value = {**frontier, 'projection': adaptive_question_state()}
    checkpoint = MagicMock()
    checkpoint.guard.return_value = None
    tool = next(tool for tool in manager._safe_session_tools(
        toolkit, 'session', '东馆', checkpoint=checkpoint,
    ) if tool.__name__ == tool_name)
    # A different Chat message does not acknowledge the panel-owned question.
    run_agent(tool, ['generate_backgrounds'], tmp_path)
    toolkit.advance_step.assert_not_called()
    checkpoint.guard.assert_not_called()
    # The authoritative display clears the question after the panel answer.
    toolkit.get_workflow_state.return_value = {'status': 'active', 'display': {'status': 'running'}}
    toolkit.get_ready_steps.return_value = frontier
    toolkit.advance_step.return_value = {'status': 'completed', 'outcome': 'workflow_completed'}
    result = tool(['generate_backgrounds']) if tool_name == 'advance_step' else tool()
    if tool_name == 'advance_step':
        toolkit.advance_step.assert_called_once()
    else:
        assert '_agent_control' not in result


@pytest.mark.parametrize('display', [
    {'status': 'waiting_input', 'input_request': {'questions': [{'text': '普通澄清'}]}},
    {'status': 'waiting_input'},
    {'status': 'running', 'input_request': {'adaptive': True}},
])
def test_nonadaptive_questions_keep_existing_chat_ownership(display):
    state = {'status': 'active', 'display': display}
    assert manager._adaptive_input_required_result(state) is None
    assert manager._with_terminal_agent_control({'workflow_state': state}) == {'workflow_state': state}


def test_handoff_cannot_duplicate_pending_adaptive_question(monkeypatch):
    client, checkpoint = MagicMock(), MagicMock()
    client.get_ready_steps.return_value = {'projection': adaptive_question_state(), 'ready_steps': ['write']}
    monkeypatch.setattr(manager, '_client', lambda: client)
    result = manager._handoff_tool('session', checkpoint=checkpoint)('write')
    assert result['_agent_control']['reason'] == 'workflow_input_required'
    client.advance.assert_not_called()
    checkpoint.guard.assert_not_called()


def test_post_retry_checkpoint_consumes_authorization(retry_tool, tmp_path):
    toolkit, cfg, create = retry_tool
    checkpoint = MagicMock()
    checkpoint.guard.side_effect = [None, {
        'status': 'waiting', 'outcome': 'workflow_input_required',
        '_agent_control': {'stop': True, 'reason': 'workflow_input_required', 'final_text': '请确认后继续。'},
    }]
    toolkit.advance_step.return_value = {'status': 'active', 'outcome': 'step_succeeded'}
    run_agent(create(checkpoint=checkpoint), ['generate_backgrounds'], tmp_path)
    checkpoint.guard.assert_called_with('session', completed_step='generate_backgrounds')
    assert not cfg.get('user_authorized_workflow_retry')


def test_paused_frontier_blocks_retry_and_can_resume(retry_tool, tmp_path):
    toolkit, cfg, create = retry_tool
    frontier = toolkit.get_ready_steps.return_value
    toolkit.get_ready_steps.return_value = {**frontier, 'display': {'status': 'paused'}}
    tool = create()
    run_agent(tool, ['generate_backgrounds'], tmp_path)
    toolkit.advance_step.assert_not_called()
    assert cfg['user_authorized_workflow_retry'] is True
    # The runtime clears pause on the user's resume; the same tool can proceed.
    toolkit.get_ready_steps.return_value = frontier
    toolkit.advance_step.side_effect = [
        {'status': 'active', 'outcome': 'step_succeeded', 'ready_steps': ['build_outline']},
        {'status': 'completed', 'outcome': 'workflow_completed'},
    ]
    run_agent(tool, ['generate_backgrounds', 'build_outline'], tmp_path)
    assert [call.kwargs['retry_origin'] for call in toolkit.advance_step.call_args_list] == ['user', 'automatic']


def test_retry_continues_after_adaptive_replacement(retry_tool, tmp_path):
    toolkit, cfg, create = retry_tool
    toolkit.advance_step.side_effect = [
        {'status': 'active', 'outcome': 'workflow_adjusted', 'ready_steps': ['build_outline']},
        {'status': 'completed', 'outcome': 'workflow_completed'},
    ]
    run_agent(create(), ['generate_backgrounds', 'build_outline'], tmp_path)
    assert [call.kwargs['retry_origin'] for call in toolkit.advance_step.call_args_list] == ['user', 'automatic']


def test_final_acceptance_failure_stops_without_claiming_completion(retry_tool, tmp_path):
    from lazymind.chat.service.component.history import _compact_workflow_history_payload
    toolkit, cfg, create = retry_tool
    receipt = {'status': 'failed', 'outcome': 'workflow_acceptance_failed', 'projection': {'completed': True}}
    toolkit.advance_step.return_value = receipt
    run_agent(create(), ['generate_backgrounds'], tmp_path)
    controlled = manager._with_terminal_agent_control(receipt, 'ppt-workflow', user_retry=True)
    assert controlled['_agent_control']['reason'] == 'workflow_acceptance_failed'
    assert manager._compact_transition_result(controlled)['status'] == 'failed'
    assert _compact_workflow_history_payload(controlled)['status'] == 'failed'
