import base64
import json
import subprocess
from pathlib import Path
from unittest.mock import MagicMock

import pytest

from lazymind.workflow_toolkit import (
    HostWorkflowToolkit,
    WORKFLOW_SKILL_NAME,
    load_workflow_package_tools,
    materialize_workflow_package,
    workflow_skills_dir,
)
from lazymind.workflow_sdk import WorkflowClientError


@pytest.mark.parametrize('matching', [True, False])
def test_pinned_package_runs_only_matching_installed_dependencies(monkeypatch, tmp_path, matching):
    monkeypatch.setattr('tempfile.gettempdir', lambda: str(tmp_path / 'cache'))
    runtime = tmp_path / 'runtime'
    monkeypatch.setenv('LAZYMIND_RUNTIME_ROOT', str(runtime))
    bundle = runtime / 'deps' / 'generic-tool'
    module = bundle / 'node_modules' / 'test-dependency'
    module.mkdir(parents=True)
    (module / 'package.json').write_text('{"name":"test-dependency","version":"1.0.0","main":"index.js"}')
    (module / 'index.js').write_text('module.exports = "original";')
    manifest = b'{"dependencies":{"test-dependency":"1.0.0"}}'
    lock = b'{"packages":{"node_modules/test-dependency":{"version":"1.0.0"}}}'
    (bundle / 'package.json').write_bytes(manifest)
    (bundle / 'package-lock.json').write_bytes(lock if matching else b'{}')
    files = {'runtime/package.json': manifest, 'runtime/package-lock.json': lock,
             'runtime/main.cjs': b'console.log(require("test-dependency"));'}
    root = materialize_workflow_package('generic', 'rev', 'tree', files)
    if not matching:
        assert not (root / 'runtime/node_modules').exists()
        return
    (module / 'index.js').write_text('module.exports = "upgraded";')
    assert subprocess.check_output(['node', str(root / 'runtime/main.cjs')], text=True).strip() == 'original'
    monkeypatch.setenv('LAZYMIND_RUNTIME_ROOT', str(tmp_path / 'other-runtime'))
    other = materialize_workflow_package('generic', 'rev', 'tree', files)
    assert other != root and not (other / 'runtime/node_modules').exists()


def test_installed_dependency_version_is_verified(monkeypatch, tmp_path):
    monkeypatch.setattr('tempfile.gettempdir', lambda: str(tmp_path / 'cache'))
    monkeypatch.setenv('LAZYMIND_RUNTIME_ROOT', str(tmp_path))
    bundle = tmp_path / 'deps' / 'tool'
    module = bundle / 'node_modules' / 'dep'
    module.mkdir(parents=True)
    (module / 'package.json').write_text('{"version":"2.0.0"}')
    files = {'package.json': json.dumps({'dependencies': {'dep': '1.0.0'}}).encode(),
             'package-lock.json': json.dumps({'packages': {'node_modules/dep': {'version': '1.0.0'}}}).encode()}
    for name, body in files.items():
        (bundle / name).write_bytes(body)
    with pytest.raises(RuntimeError, match='does not match'):
        materialize_workflow_package('generic', 'rev', 'tree', files)


def test_common_toolkit_exposes_complete_skill_capabilities():
    names = {tool.__name__ for tool in HostWorkflowToolkit(MagicMock()).tools()}
    assert {
        'workflow_connection_status', 'list_workflows', 'get_workflow', 'list_skills',
        'get_skill_conversion_context', 'create_workflow_draft',
        'validate_workflow_draft', 'publish_workflow',
        'prepare_workflow', 'start_workflow', 'get_workflow_state',
        'get_ready_steps', 'advance_step', 'stop_workflow', 'resume_workflow',
        'import_input_resource', 'read_input_resource', 'bind_workflow_input',
        'list_artifacts', 'read_artifact', 'patch_artifact', 'delete_artifact',
    } <= names


def test_package_tool_loader_skips_published_test_modules():
    package = {'files': {
        'scripts/tests/test_tool.py': base64.b64encode(
            b'raise RuntimeError("tests must not execute at runtime")',
        ).decode(),
        'scripts/tools.py': base64.b64encode(
            b'def selected_tool():\n    return "ok"\n',
        ).decode(),
    }}

    loaded = load_workflow_package_tools(
        package, ['selected_tool'], 'test-workflow', 'revision-1',
    )

    assert loaded['selected_tool']() == 'ok'


def test_materialized_package_uses_short_distinct_cache_keys(monkeypatch, tmp_path):
    from pathlib import PureWindowsPath

    monkeypatch.setattr('tempfile.gettempdir', lambda: str(tmp_path))
    relative = 'runtime/scripts/export_pptx/tests/font-resources-browser.test.mjs'
    files = {relative: b'first revision'}
    workflow = 'w' * 36
    revision = 'r' * 36
    root = materialize_workflow_package(workflow, revision, 'a' * 64, files)
    assert materialize_workflow_package(workflow, revision, 'a' * 64, files) == root
    assert (root / relative).read_bytes() == b'first revision'
    windows_path = PureWindowsPath(r'C:\Users\long-windows-profile-name\AppData\Local\Temp',
                                   (root / relative).relative_to(tmp_path).as_posix())
    assert len(str(windows_path)) < 260

    revised = materialize_workflow_package(workflow, revision, 'b' * 64, {relative: b'new revision'})
    assert revised != root
    assert (revised / relative).read_bytes() == b'new revision'
    assert (root / relative).read_bytes() == b'first revision'


def test_advance_step_exposes_strict_step_command_schema_and_accepts_it():
    from lazyllm.tools.agent import ToolManager
    from lazymind.workflow_toolkit import StepCommandInput

    client = MagicMock()
    client.advance.return_value.result = {'accepted': True}
    toolkit = HostWorkflowToolkit(lambda: client)
    manager = ToolManager([toolkit.advance_step])
    schema = manager.tools_description[0]['function']['parameters']
    step_schema = schema['$defs']['StepCommandInput']
    assert set(step_schema['properties']) == {
        'step_id', 'task_id', 'objective', 'user_input',
        'runtime_instruction', 'partial_indices',
    }
    assert step_schema['additionalProperties'] is False
    assert step_schema['required'] == ['step_id']

    toolkit.advance_step('session-1', 1, [StepCommandInput(step_id='prompt')], 'command-1')
    request = client.advance.call_args.args[0]
    assert request.command_id == 'command-1'
    assert request.steps[0].step_id == 'prompt'


def test_generated_command_id_is_returned_for_later_reconciliation():
    client = MagicMock()
    client.stop_workflow.return_value.result = {'status': 'waiting'}
    toolkit = HostWorkflowToolkit(lambda: client)

    result = toolkit.stop_workflow('session-1')

    assert result['status'] == 'waiting'
    assert result['command_id']
    client.stop_workflow.assert_called_once_with('session-1', result['command_id'])


def test_prepare_workflow_binds_host_origin_reference():
    client = MagicMock()
    client.prepare_workflow.return_value.result = {'status': 'missing_inputs'}
    toolkit = HostWorkflowToolkit(lambda: client, origin_ref='conversation-1')
    assert toolkit.prepare_workflow('writer') == {'status': 'missing_inputs'}
    assert client.prepare_workflow.call_args.kwargs['fields'] == {
        'origin_ref': 'conversation-1',
    }


def test_prepare_workflow_persists_request_context_for_session_defaults():
    client = MagicMock()
    client.prepare_workflow.return_value.result = {'status': 'missing_inputs'}
    toolkit = HostWorkflowToolkit(lambda: client, origin_ref='conversation-1')

    toolkit.prepare_workflow(
        'writer', request_context='run this workflow', workflow_mode='auto',
    )

    assert client.prepare_workflow.call_args.kwargs['fields'] == {
        'origin_ref': 'conversation-1',
        'request_context': 'run this workflow',
        'workflow_mode': 'auto',
    }


@pytest.mark.parametrize('status', ['failed', 'canceled', 'interrupted'])
def test_advance_step_returns_failure_for_chat_agent_retry_decision(status):
    client = MagicMock()
    client.advance.return_value.result = {
        'accepted': True,
        'attempt_statuses': {'task-1': status},
        'attempt_results': [{
            'task_id': 'task-1', 'step_id': 'prompt', 'attempt': 1,
            'failure_reason': 'image_generator: provider returned no image files',
        }],
        'step_id': 'prompt', 'attempt': 1, 'max_attempts': 3, 'retry_remaining': 2,
        'projection': {'retryable': ['prompt']},
    }
    toolkit = HostWorkflowToolkit(lambda: client)

    result = toolkit.advance_step('session-1', 1, [{'step_id': 'prompt'}])

    assert result['outcome'] == 'step_failed'
    assert result['status'] == 'failed'
    assert result['failed_attempts'] == {'task-1': status}
    assert result['retryable_steps'] == ['prompt']
    assert result['retry_remaining'] == 2
    assert result['failure_reasons'] == {
        'task-1': 'image_generator: provider returned no image files',
    }
    assert result['next_action']['decision_owner'] == 'ChatAgent'


@pytest.mark.parametrize('status', ['canceled', 'interrupted', 'succeeded'])
def test_confirmed_pause_returns_a_user_boundary_not_a_failure_or_next_step(status):
    client = MagicMock()
    client.advance.return_value.result = {
        'attempt_statuses': {'task-1': status},
        'workflow_state': {'status': 'waiting', 'display': {'status': 'paused', 'reason': 'user_stopped'}},
        'projection': {'ready': ['next'], 'retryable': ['prompt']},
    }
    result = HostWorkflowToolkit(lambda: client).advance_step('session', 1, [{'step_id': 'prompt'}])
    assert result['status'] == 'paused'
    assert result['outcome'] == 'workflow_paused'
    assert result['ready_steps'] == result['retryable_steps'] == []
    assert result['next_action']['tool'] is None
    assert 'failed_attempts' not in result


def test_abnormal_interruption_remains_a_failure():
    client = MagicMock()
    client.advance.return_value.result = {
        'attempt_statuses': {'task-1': 'interrupted'},
        'attempt_results': [{'task_id': 'task-1', 'failure_reason': 'executor lost'}],
        'workflow_state': {'display': {'status': 'failed'}},
        'projection': {'retryable': ['prompt']},
    }
    result = HostWorkflowToolkit(lambda: client).advance_step('session', 1, [{'step_id': 'prompt'}])
    assert result['outcome'] == 'step_failed'
    assert result['failure_reasons'] == {'task-1': 'executor lost'}


@pytest.mark.parametrize('status,reason', [('running', 'preparing'), ('waiting', 'next_step_required')])
@pytest.mark.parametrize('language,notice', [('zh', '步骤已完成。'), ('en', 'Step completed.')])
def test_successful_step_between_dispatches_renders_success(status, reason, language, notice):
    from lazymind.chat.service.component.tool_rendering import _tool_result_preview
    from lazymind.chat.workflow.workflow_manager import _with_terminal_agent_control

    receipt = {
        'attempt_status': 'succeeded', 'attempt_statuses': {'retry-task': 'succeeded'},
        'projection': {'ready': ['finish']},
        'workflow_state': {
            'status': 'waiting', 'display': {'status': status, 'reason': reason},
            'attempt_history': {'choose': [
                {'attempt': 1, 'status': 'canceled', 'validity': 'stale',
                 'input_required': {'question': '请选择通知配色'}},
                {'attempt': 2, 'status': 'succeeded', 'validity': 'effective'},
            ]},
        },
    }
    result = _with_terminal_agent_control(HostWorkflowToolkit.execution_result(receipt))

    assert result['outcome'] == 'step_succeeded'
    assert result['ready_steps'] == ['finish']
    assert '_agent_control' not in result
    assert _tool_result_preview('advance_step', {'ok': True, 'value': result}, language=language).strip() == notice


def test_advance_step_does_not_retry_missing_media_configuration():
    client = MagicMock()
    toolkit = HostWorkflowToolkit(lambda: client)
    reason = (
        'MEDIA_CAPABILITY_DEPENDENCY_MISSING '
        '{"status":"blocked","missing":[{"id":"video_generator"}]}'
    )
    client.advance.return_value.result = {
        'accepted': True,
        'attempt_statuses': {'task-capability': 'failed'},
        'attempt_results': [{
            'task_id': 'task-capability', 'step_id': 'analyze_subject', 'attempt': 1,
            'failure_reason': reason,
        }],
        'projection': {'retryable': ['analyze_subject']},
    }

    result = toolkit.advance_step('session-1', 1, [{'step_id': 'analyze_subject'}])

    assert result['failure_kind'] == 'media_capability_dependency_missing'
    assert result['retryable_steps'] == []
    assert result['failure_reasons']['task-capability'] == reason


def test_advance_step_success_directs_same_turn_continuation():
    client = MagicMock()
    client.advance.return_value.result = {
        'accepted': True,
        'attempt_statuses': {'task-1': 'succeeded'},
        'projection': {'ready': ['script'], 'completed': False},
    }
    toolkit = HostWorkflowToolkit(lambda: client)

    result = toolkit.advance_step('session-1', 1, [{'step_id': 'prompt'}])

    assert result['outcome'] == 'step_succeeded'
    assert result['ready_steps'] == ['script']
    assert result['next_action']['tool'] == 'advance_step'


def test_advance_step_completion_stops_continuation():
    client = MagicMock()
    client.advance.return_value.result = {
        'accepted': True,
        'attempt_statuses': {'task-1': 'succeeded'},
        'projection': {'ready': [], 'completed': True},
    }
    toolkit = HostWorkflowToolkit(lambda: client)

    result = toolkit.advance_step('session-1', 1, [{'step_id': 'verify'}])

    assert result['outcome'] == 'workflow_completed'
    assert result['next_action']['tool'] is None


def test_chat_prepare_starts_session_and_returns_authoritative_ready_frontier():
    client = MagicMock()
    client.prepare_workflow.return_value.result = {
        'id': 'preparation-1', 'status': 'ready', 'workflow_id': 'writer',
    }
    client.start_workflow.return_value.result = {
        'session_id': 'server-session', 'status': 'active', 'state_version': 1,
    }
    client.get_ready_steps.return_value = {
        'session_id': 'server-session', 'state_version': 1, 'ready_steps': ['prompt'],
    }
    toolkit = HostWorkflowToolkit(lambda: client, origin_ref='conversation-1')

    result = toolkit.prepare_workflow('writer')

    assert result['session_id'] == 'server-session'
    assert result['ready_steps'] == ['prompt']
    assert result['next_action']['tool'] == 'advance_step'
    client.start_workflow.assert_called_once_with(
        'preparation-1', '', command_id='',
    )
    client.advance.assert_not_called()


def test_non_chat_host_can_supply_session_id_without_auto_dispatch():
    client = MagicMock()
    client.start_workflow.return_value.result = {'session_id': 'host-session', 'status': 'active'}
    toolkit = HostWorkflowToolkit(lambda: client)

    assert toolkit.start_workflow('preparation-1', 'host-session')['session_id'] == 'host-session'
    client.start_workflow.assert_called_once_with(
        'preparation-1', 'host-session', command_id='',
    )
    client.get_ready_steps.assert_not_called()
    client.advance.assert_not_called()


def test_chat_toolset_hides_low_level_start_workflow():
    names = {tool.__name__ for tool in HostWorkflowToolkit(
        MagicMock(), origin_ref='conversation-1',
    ).tools()}
    assert 'prepare_workflow' in names
    assert 'advance_step' in names
    assert 'start_workflow' not in names


def test_explicit_workflow_selection_filters_discovery_and_guards_reads_and_prepare():
    client = MagicMock()
    client.list_workflows.return_value.result = {'workflows': [
        {'workflow_id': 'selected', 'workflow_ref': 'builtin:selected'},
        {'workflow_id': 'other', 'workflow_ref': 'builtin:other'},
    ]}
    toolkit = HostWorkflowToolkit(lambda: client, allowed_workflow_ids=['selected'])

    assert toolkit.list_workflows() == {'workflows': [
        {'workflow_id': 'selected', 'workflow_ref': 'builtin:selected'},
    ]}
    with pytest.raises(WorkflowClientError, match='not selected') as read_error:
        toolkit.get_workflow('other')
    assert read_error.value.code == 'WORKFLOW_NOT_SELECTED'
    with pytest.raises(WorkflowClientError, match='not selected'):
        toolkit.prepare_workflow('other')
    client.get_workflow.assert_not_called()
    client.prepare_workflow.assert_not_called()


def test_shared_skill_is_discoverable_by_in_process_hosts():
    root = Path(workflow_skills_dir())
    assert (root / WORKFLOW_SKILL_NAME / 'SKILL.md').is_file()


def test_lazyllm_skill_manager_discovers_shared_workflow_skill():
    from lazyllm.tools.agent.skill_manager import SkillManager
    prompt = SkillManager(
        dir=workflow_skills_dir(), skills=[WORKFLOW_SKILL_NAME],
    ).build_prompt()
    assert 'workflow-agent-kit:' in prompt


@pytest.mark.parametrize('path', [
    'scripts/tests/test_tool.py', 'scripts/nested/tests/helper.py',
    'scripts/nested/__tests__/helper.py', 'scripts/test_tool.py',
    'scripts/a_test.py', 'scripts/conftest.py',
])
def test_legacy_package_loader_excludes_test_code_without_manifest(path):
    package = {'files': {
        'scripts/__init__.py': None,
        path: b'raise AssertionError("test code executed")',
        'scripts/z_tools.py': b'def selected_tool():\n    return "ok"\n',
    }}
    assert load_workflow_package_tools(
        package, ['selected_tool'], 'renamed-workflow', 'revision-1',
    )['selected_tool']() == 'ok'


def test_reorder_pages_maps_visual_positions_and_commits_linked_lists_once():
    client = MagicMock()
    states = {'briefs': [8, 2, 5], 'slides': [3, 9, 6], 'optional': []}
    client.get_slot_order.side_effect = lambda session, slot: MagicMock(
        result={'order_list': states[slot], 'order_version': 4})
    client.reorder_slot_orders.return_value.result = {'order_version': 5}
    toolkit = HostWorkflowToolkit(lambda: client)
    result = toolkit.reorder_artifact_pages('session', ['slides', 'briefs', 'optional'], [3, 2, 1])
    assert result['reordered_slots'] == ['briefs', 'slides']
    client.reorder_slot_orders.assert_called_once_with('session', [
        {'slot_id': 'briefs', 'order': [5, 2, 8], 'version': 4},
        {'slot_id': 'slides', 'order': [6, 9, 3], 'version': 4},
    ])
    client.advance.assert_not_called()


@pytest.mark.parametrize('order', [[1, 1], [0, 1], [True], [], [1, 2, 3]])
def test_reorder_pages_rejects_bad_permutations_or_misaligned_lists(order):
    client = MagicMock()
    client.get_slot_order.return_value.result = {'order_list': [8, 2], 'order_version': 4}
    with pytest.raises(ValueError):
        HostWorkflowToolkit(lambda: client).reorder_artifact_pages('session', ['slides'], order)
    client.reorder_slot_orders.assert_not_called()


def test_ppt_preparation_starts_background_libraries_only_for_ppt(monkeypatch):
    from unittest.mock import Mock
    from lazymind import presentation_resources
    prefetch = Mock()
    monkeypatch.setattr(presentation_resources, 'prefetch', prefetch)
    client = MagicMock()
    client.prepare_workflow.return_value.result = {'status': 'missing_inputs'}
    toolkit = HostWorkflowToolkit(lambda: client)
    toolkit.prepare_workflow('writer')
    prefetch.assert_not_called()
    assert toolkit.prepare_workflow('ppt-workflow') == {'status': 'missing_inputs'}
    prefetch.assert_called_once_with()


@pytest.mark.parametrize('run', [
    {'result': 'partial', 'acceptance': 'needs_improvement'},
    {'result': 'failed', 'acceptance': 'unknown'},
    {'result': 'running', 'acceptance': 'unknown'},
])
def test_graph_end_cannot_override_final_acceptance(run):
    result = HostWorkflowToolkit.execution_result({
        'attempt_statuses': {'last': 'succeeded'},
        'projection': {'completed': True},
        'workflow_state': {'adaptive_run': run},
    })
    assert result['status'] == 'failed'
    assert result['outcome'] == 'workflow_acceptance_failed'
    assert result['next_action']['tool'] is None


@pytest.mark.parametrize('status', ['failed', 'canceled'])
def test_adaptive_replacement_continues_past_superseded_failure(status):
    result = HostWorkflowToolkit.execution_result({
        'attempt_statuses': {'old': status},
        'attempt_results': [{'task_id': 'old', 'status': status, 'validity': 'stale'}],
        'projection': {'completed': False, 'ready': ['replacement']},
        'workflow_state': {'adaptive_run': {'result': 'running', 'acceptance': 'unknown'}},
    })
    assert result['status'] == 'active'
    assert result['outcome'] == 'workflow_adjusted'
    assert result['ready_steps'] == ['replacement']
    assert result['superseded_attempts'] == ['old']
