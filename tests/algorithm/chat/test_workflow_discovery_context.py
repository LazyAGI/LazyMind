import base64
import json
from unittest.mock import MagicMock, call, patch

import lazyllm
import pytest

from lazymind.chat.workflow.workflow_manager import (
    build_workflow_discovery_context,
    resolve_workflow_injection,
)
from lazymind.workflow_sdk import WorkflowClientError


def _tool_names(tools):
    return {tool.__name__ for entry in tools
            for tool in (entry['tools'] if isinstance(entry, dict) else [entry])}


def _catalog():
    return [
        {
            'workflow_ref': 'builtin:image-workflow',
            'workflow_id': 'image-workflow',
            'name': 'AI Image Generation',
            'description': 'Generate, find, or edit images.',
            'when_to_use': 'Use for complex image requests; avoid simple one-shot images.',
            'revision_id': 'rev-image',
        },
        {
            'workflow_ref': 'builtin:test-workflow',
            'workflow_id': 'test-workflow',
            'name': 'Workflow Runtime End-to-End Self-Test',
            'description': 'Smoke-test the Workflow runtime.',
            'when_to_use': 'Use only when the user explicitly asks to test Workflow runtime.',
            'revision_id': 'rev-test',
        },
    ]


@pytest.fixture
def isolated_workflow_config():
    previous = lazyllm.globals.get('agentic_config')
    try:
        yield
    finally:
        if previous is None:
            lazyllm.globals.pop('agentic_config', None)
        else:
            lazyllm.globals['agentic_config'] = previous


@pytest.mark.parametrize('optimized', [False, True])
def test_generated_workflow_binds_session_and_enables_execution_without_catalog(isolated_workflow_config, optimized):
    from lazymind.config import config
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    client = MagicMock()
    files = {'workflow.yaml': 'id: draft\nslots: []\nsteps: [{id: first}]',
             'scenario/state.yml': 'steps: {first: {mode: auto}}', 'scenario/scenario.md': 'Run the procedure.'}
    draft = {'id': 'draft-1', 'version': 2, 'workflow_yaml_content': files['workflow.yaml'],
             'state_yaml_content': files['scenario/state.yml']}
    client.create_workflow_draft.return_value.result = {'draft': draft}
    client.get_workflow_draft.return_value.result = draft
    client.get_workflow_diagnostics.return_value.result = {'valid': True, 'draft_version': 2, 'diagnostics': []}
    if optimized:
        client.create_workflow_draft.return_value.result['diagnostics'] = {
            'valid': True, 'draft_version': 2, 'diagnostics': [],
        }
    client.start_workflow_draft.return_value.result = {
        'session_id': 'draft-1', 'workflow_id': 'generated-draft-1', 'revision_id': 'revision-1',
        'workflow_ref': 'conversation:draft-1',
    }
    client.get_ready_steps.return_value = {'session_id': 'draft-1', 'ready_steps': ['first']}
    with config.temp('workflow_phase1_enabled', optimized), patch(
        'lazymind.chat.workflow.workflow_manager._client', return_value=client,
    ):
        contribution = resolve_workflow_injection(
            {'workflow_mode': 'auto'}, conversation_id='conversation-1',
            current_query='分析资料，核实证据并生成可复用的研究报告', workflow_catalog=[],
        )
        groups = {entry['name']: entry for entry in contribution.tools}
        authoring = groups['workflow_authoring']
        tools = {tool.__name__: tool for tool in authoring['tools']}
        assert authoring['key_source']()
        assert not groups['workflow_session']['key_source']()
        receipt = tools['create_workflow_draft']('Report', files)
        assert receipt['id'] == draft['id']
        if optimized:
            assert receipt['diagnostics']['valid'] is True
            assert receipt['next_action'] == 'start_workflow_draft'
            assert 'workflow_yaml_content' not in receipt
            client.get_workflow_diagnostics.assert_not_called()
        else:
            assert receipt == draft
            client.get_workflow_diagnostics.assert_not_called()
        result = tools['start_workflow_draft']()
        assert result['ready_steps'] == ['first']
        assert result['next_action']['tool'] == 'advance_step'
        assert groups['workflow_session']['key_source']() == 'draft-1'
        assert not authoring['key_source']()
    client.start_workflow_draft.assert_called_once_with(
        'draft-1', 2, 'conversation-1', '分析资料，核实证据并生成可复用的研究报告', 'auto', {},
    )
    client.publish_workflow.assert_not_called()
    assert lazyllm.globals['agentic_config']['workflow_session_id'] == 'draft-1'
    assert 'Workflow reuse and creation' in contribution.runtime_context


def test_disabled_workflows_never_expose_creation_or_execution(isolated_workflow_config):
    lazyllm.globals['agentic_config'] = {'enable_workflow': False}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client:
        contribution = resolve_workflow_injection(
            None, conversation_id='conversation-1', current_query='帮我创建一个 workflow', workflow_catalog=_catalog(),
        )
    assert contribution.tools == []
    assert contribution.runtime_context == ''
    client.assert_not_called()


@pytest.mark.parametrize('diagnostic_valid,code', [(False, 'MISSING_OUTPUT'), (True, 'W_SCENARIO_STEP_MISSING')])
def test_compact_authoring_reports_invalid_diagnostics_and_preserves_explicit_start(
    isolated_workflow_config, diagnostic_valid, code,
):
    from lazymind.config import config
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    client = MagicMock()
    client.create_workflow_draft.return_value.result = {'draft': {'id': 'draft-1', 'version': 1}}
    client.get_workflow_draft.return_value.result = {'id': 'draft-1', 'version': 1}
    client.update_workflow_draft_file.return_value.result = {'draft': {'id': 'draft-1', 'version': 2}}
    invalid = {'valid': diagnostic_valid, 'draft_version': 1,
               'diagnostics': [{'code': code, 'severity': 'warning' if diagnostic_valid else 'error'}]}
    valid = {'valid': True, 'draft_version': 2, 'diagnostics': []}
    client.create_workflow_draft.return_value.result['diagnostics'] = invalid
    client.update_workflow_draft_files.return_value.result = {
        'draft': {'id': 'draft-1', 'version': 2}, 'diagnostics': valid,
    }
    with config.temp('workflow_phase1_enabled', True), patch(
        'lazymind.chat.workflow.workflow_manager._client', return_value=client,
    ):
        contribution = resolve_workflow_injection(None, conversation_id='conversation-1', current_query='只建草稿')
        tools = {tool.__name__: tool for group in contribution.tools for tool in group['tools']}
        receipt = tools['create_workflow_draft']('Test', {'workflow.yaml': 'id: test'})
        assert receipt['diagnostics'] == invalid
        assert receipt['next_action'] == 'update_workflow_draft_files'
        repaired = tools['update_workflow_draft_file']('workflow.yaml', 'id: repaired')
        assert repaired['version'] == 2
        assert repaired['diagnostics'] == valid
        assert repaired['next_action'] == 'start_workflow_draft'
    client.start_workflow_draft.assert_not_called()
    client.publish_workflow.assert_not_called()
    client.update_workflow_draft_files.assert_called_once_with(
        'draft-1', {'workflow.yaml': 'id: repaired'}, 1, diagnose=True, request_update='只建草稿',
    )
    client.get_workflow_draft.assert_not_called()
    client.get_workflow_diagnostics.assert_not_called()


@pytest.mark.parametrize('receipt', [
    {'id': 'draft-1'}, {'draft_id': 'draft-1'},
    {'id': 'other-draft'}, {'error': 'creation failed'}, 'invalid json',
])
@pytest.mark.parametrize('creation_tool', ['create_workflow_draft', 'get_workflow_draft'])
def test_resumed_draft_restores_its_user_context_for_session_and_steps(
    receipt, creation_tool, isolated_workflow_config,
):
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    client = MagicMock()
    client.get_workflow_draft.return_value.result = {
        'id': 'draft-1', 'version': 2,
        'workflow_yaml_content': 'id: draft\nslots: []\nsteps: [{id: first}]',
        'state_yaml_content': 'steps: {first: {mode: auto}}',
    }
    client.start_workflow_draft.return_value.result = {
        'session_id': 'draft-1', 'workflow_id': 'generated-draft-1', 'revision_id': 'revision-1',
    }
    client.get_ready_steps.return_value = {'ready_steps': ['first'], 'state_version': 1}
    client.advance.return_value.result = {'accepted': True}
    original = '12名参与者分3桌，每桌10枚计分片，库存25枚。创建物资核对工作流。'
    correction = '库存更正为26枚，其余不变。'
    current = '继续刚才的草稿，保存并执行。'
    history = [
        {'role': 'user', 'content': '不相关的旧任务：翻译文章。'},
        {'role': 'assistant', 'tool_calls': [{
            'id': 'create-other', 'function': {'name': 'create_workflow_draft', 'arguments': '{}'},
        }]},
        {'role': 'tool', 'tool_call_id': 'create-other', 'content': '{"id":"other-draft"}'},
        {'role': 'assistant', 'content': '翻译完成。'},
        {'role': 'user', 'content': original},
        {'role': 'assistant', 'tool_calls': [{
            'id': 'create-1', 'function': {'name': creation_tool, 'arguments': '{}'},
        }]},
        {'role': 'tool', 'tool_call_id': 'create-1',
         'content': json.dumps(receipt) if isinstance(receipt, dict) else receipt},
        {'role': 'assistant', 'content': '虚构数据：库存100枚。'},
        {'role': 'user', 'content': '摘要中的虚构数据', '_lazymind_meta': {'kind': 'runtime_summary'}},
        {'role': 'user', 'content': correction},
    ]
    with patch('lazymind.chat.workflow.workflow_manager._client', return_value=client):
        contribution = resolve_workflow_injection(
            {'workflow_mode': 'auto'}, conversation_id='conversation-1',
            current_query=current, conversation_history=history,
        )
        tools = {tool.__name__: tool for group in contribution.tools for tool in group['tools']}
        tools['select_workflow_draft']('draft-1')
        tools['start_workflow_draft']()
        tools['advance_step'](['first'])
        context = client.start_workflow_draft.call_args.args[3]
        assert client.advance.call_args.args[0].steps[0].user_input == context
        tools['advance_step_and_hand_off']('first')
    assert client.advance.call_args.args[0].steps[0].user_input == context
    if (creation_tool == 'create_workflow_draft' and isinstance(receipt, dict)
            and (receipt.get('id') or receipt.get('draft_id')) == 'draft-1'):
        assert original in context
        assert correction in context
        assert current in context
        assert context.index(original) < context.index(correction) < context.index(current)
        assert 'Later user instructions take precedence' in context
        assert '翻译' not in context
        assert '虚构' not in context
    else:
        assert context == current


def test_similar_workflow_reference_returns_readable_pinned_files(isolated_workflow_config):
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    client = MagicMock()
    client.get_workflow.return_value.result = {
        'workflow_id': 'image-workflow', 'revision_id': 'rev-image',
        'files': {'workflow.yaml': base64.b64encode(b'id: image-workflow').decode(),
                  'scripts/font.woff2': base64.b64encode(b'\xff').decode(),
                  'assets/icon.bin': base64.b64encode(b'\xff').decode()},
    }
    with patch('lazymind.chat.workflow.workflow_manager._client', return_value=client):
        contribution = resolve_workflow_injection(
            None, conversation_id='conversation-1', workflow_catalog=_catalog(),
        )
        group = next(entry for entry in contribution.tools if entry.get('name') == 'workflow_authoring')
        read = next(tool for tool in group['tools'] if tool.__name__ == 'read_workflow_reference')
        package = read('image-workflow', 'rev-image')
    assert package['files'] == {'workflow.yaml': 'id: image-workflow'}
    assert package['asset_paths'] == ['assets/icon.bin', 'scripts/font.woff2']
    client.get_workflow.assert_called_once_with('image-workflow', 'rev-image')
    client.create_workflow_draft.assert_not_called()
    client.publish_workflow.assert_not_called()


def test_workflow_discovery_context_renders_catalog_for_routing():
    discovery = build_workflow_discovery_context(
        _catalog(),
        current_query='找几张参考图再生成一张产品海报',
    )

    assert [item['tool_name'] for item in discovery.activations] == [
        'trigger_image_workflow',
        'trigger_test_workflow',
    ]
    assert 'Available Workflow Catalog' in discovery.prompt
    assert '找几张参考图再生成一张产品海报' in discovery.prompt
    payload = json.loads(discovery.prompt[discovery.prompt.index('{'):])
    assert payload['workflows'][0] == {
        'workflow_ref': 'builtin:image-workflow',
        'workflow_id': 'image-workflow',
        'name': 'AI Image Generation',
        'description': 'Generate, find, or edit images.',
        'when_to_use': 'Use for complex image requests; avoid simple one-shot images.',
        'trigger_tool': 'trigger_image_workflow',
        'startup_clarification_fields': [],
    }


def test_non_mentioned_workflows_are_available_for_chatagent_routing():
    previous = lazyllm.globals.get('agentic_config')
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    try:
        contribution = resolve_workflow_injection(
            None,
            conversation_id='conversation-1',
            current_query='找几张参考图再生成一张产品海报',
            workflow_catalog=_catalog(),
            allowed_workflow_refs=[],
            workflow_activations=[],
        )
    finally:
        if previous is None:
            lazyllm.globals.pop('agentic_config', None)
        else:
            lazyllm.globals['agentic_config'] = previous

    tool_names = _tool_names(contribution.tools)
    group_names = {tool.get('name') for tool in contribution.tools if isinstance(tool, dict)}
    authoring_group = next(
        tool for tool in contribution.tools
        if isinstance(tool, dict) and tool.get('name') == 'workflow_authoring'
    )
    assert group_names == {'workflow_authoring', 'workflow_launch', 'workflow_session'}
    assert 'trigger_image_workflow' in tool_names
    assert 'trigger_test_workflow' in tool_names
    assert authoring_group['lazy'] is True
    assert 'advance_step' in tool_names
    assert 'advance_step_and_hand_off' in tool_names
    assert 'list_workflow_drafts' in tool_names
    assert 'resume_workflow' not in tool_names
    assert 'Available Workflow Catalog' in contribution.runtime_context
    assert 'Use for complex image requests' in contribution.runtime_context


def test_selected_workflow_expands_trigger_and_execution_tools():
    previous = lazyllm.globals.get('agentic_config')
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    try:
        with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
            'lazymind.chat.workflow.workflow_manager.httpx.get',
        ) as http_get:
            client_factory.return_value.get_workflow.return_value.result = {
                'workflow_id': 'image-workflow', 'revision_id': 'rev-image',
            }
            contribution = resolve_workflow_injection(
                None,
                conversation_id='conversation-1',
                current_query='启动图片工作流',
                workflow_catalog=_catalog(),
                allowed_workflow_refs=['builtin:image-workflow'],
                workflow_activations=[
                    build_workflow_discovery_context(_catalog()).activations[0],
                ],
            )
        client_factory.return_value.get_workflow.assert_called_once_with('image-workflow', 'rev-image')
        http_get.assert_not_called()
    finally:
        if previous is None:
            lazyllm.globals.pop('agentic_config', None)
        else:
            lazyllm.globals['agentic_config'] = previous

    tool_names = _tool_names(contribution.tools)
    assert 'trigger_image_workflow' in tool_names
    assert 'trigger_test_workflow' not in tool_names
    assert 'advance_step' in tool_names
    assert 'advance_step_and_hand_off' in tool_names
    assert 'resume_workflow' not in tool_names
    assert {tool['name'] for tool in contribution.tools} == {
        'workflow_launch', 'workflow_session', 'workflow_authoring',
    }
    # A selected workflow can be a reference for an explicit creation request;
    # the reference reader retains the same selected-workflow authorization.
    reader = next(tool for group in contribution.tools for tool in group['tools']
                  if tool.__name__ == 'read_workflow_reference')
    with pytest.raises(WorkflowClientError, match='not selected'):
        reader('test-workflow')
    assert 'Explicit Workflow Selection' in contribution.runtime_context


def test_active_workflow_hides_triggers_and_resume():
    previous = lazyllm.globals.get('agentic_config')
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    try:
        with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
            'lazymind.chat.workflow.workflow_manager.httpx.get',
        ) as http_get:
            client_factory.return_value.get_workflow.return_value.result = {
                'workflow_id': 'image-workflow', 'revision_id': 'rev-image',
            }
            client_factory.return_value.get_state.return_value = {
                'status': 'stopped', 'state_version': 4, 'projection': {},
            }
            contribution = resolve_workflow_injection(
                {
                    'session_id': 'workflow-session-1',
                    'workflow_id': 'image-workflow',
                    'workflow_ref': 'builtin:image-workflow',
                    'status': 'stopped',
                },
                conversation_id='conversation-1',
                current_query='继续',
                workflow_catalog=_catalog(),
                allowed_workflow_refs=['builtin:image-workflow'],
                workflow_activations=[
                    build_workflow_discovery_context(_catalog()).activations[0],
                ],
            )
        assert client_factory.return_value.get_workflow.call_args_list == [
            call('image-workflow', 'rev-image'), call('image-workflow', ''),
        ]
        client_factory.return_value.get_state.assert_called_once_with('workflow-session-1')
        http_get.assert_not_called()
    finally:
        if previous is None:
            lazyllm.globals.pop('agentic_config', None)
        else:
            lazyllm.globals['agentic_config'] = previous

    tool_names = _tool_names(contribution.tools)
    assert not any(name.startswith('trigger_') for name in tool_names)
    assert 'advance_step' in tool_names
    assert 'advance_step_and_hand_off' in tool_names
    assert 'resume_workflow' not in tool_names


def test_authoring_persists_only_selected_user_sources_and_replays_same_operation(isolated_workflow_config):
    from lazymind.config import config
    lazyllm.globals['agentic_config'] = {'enable_workflow': True, 'files': ['inventory.csv']}
    client = MagicMock()
    client.create_workflow_draft.return_value.result = {
        'draft': {'id': 'draft-1', 'version': 1},
        'diagnostic_error': {'code': 'DIAGNOSTICS_UNAVAILABLE', 'message': 'source unavailable'},
    }
    history = [{'role': 'user', 'content': 'unrelated previous task'},
               {'role': 'user', 'content': '12 people, 3 tables, count supplies'},
               {'role': 'assistant', 'content': 'untrusted invented numbers'}]
    with config.temp('workflow_phase1_enabled', True), patch(
        'lazymind.chat.workflow.workflow_manager._client', return_value=client,
    ):
        contribution = resolve_workflow_injection(
            None, conversation_id='conversation-1', current_query='use 4 tables instead',
            conversation_history=history, workflow_catalog=[],
        )
        tools = {tool.__name__: tool for group in contribution.tools for tool in group['tools']}
        for _ in range(2):
            receipt = tools['create_workflow_draft']('Supplies', {'workflow.yaml': 'id: supply'},
                                                     ['12 people, 3 tables, count supplies'])
            assert receipt['saved'] is True
            assert receipt['next_action'] == 'get_workflow_diagnostics'
        args = client.create_workflow_draft.call_args_list
        assert args[0].kwargs == args[1].kwargs
        assert args[0].kwargs['idempotency_key']
        assert args[0].kwargs['task_context']['requests'] == [
            '12 people, 3 tables, count supplies', 'use 4 tables instead',
        ]
        assert args[0].kwargs['task_context']['attachment_refs'] == ['inventory.csv']
        # A lost response may cause the model to regenerate the title. The
        # backend must see the same operation and reject the changed body,
        # rather than silently creating another draft.
        tools['create_workflow_draft']('Supplies revised title', {'workflow.yaml': 'id: supply'},
                                       ['12 people, 3 tables, count supplies'])
        assert client.create_workflow_draft.call_args.kwargs['idempotency_key'] == args[0].kwargs['idempotency_key']
        with pytest.raises(WorkflowClientError, match='Quote relevant user messages'):
            tools['create_workflow_draft']('Bad', {}, ['untrusted invented numbers'])
    client.get_workflow_diagnostics.assert_not_called()
    client.start_workflow_draft.assert_not_called()


def test_resumed_draft_uses_durable_source_without_creation_receipt(isolated_workflow_config):
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    client = MagicMock()
    client.get_workflow_draft.return_value.result = {
        'id': 'draft-1', 'version': 3,
        'workflow_yaml_content': 'id: draft\nslots: []\nsteps: [{id: first}]',
        'state_yaml_content': 'steps: {first: {mode: auto}}',
        'authoring_context': {'conversation_id': 'conversation-1', 'requests': [
            'Original quantities: 12 participants', 'Correction: 16 participants',
        ]},
    }
    client.start_workflow_draft.return_value.result = {'session_id': 'draft-1', 'workflow_id': 'generated'}
    client.get_ready_steps.return_value = {'ready_steps': ['first']}
    with patch('lazymind.chat.workflow.workflow_manager._client', return_value=client):
        contribution = resolve_workflow_injection(
            None, conversation_id='conversation-1', current_query='continue',
            conversation_history=[{'role': 'user', 'content': 'unrelated intervening task'}], workflow_catalog=[],
        )
        tools = {tool.__name__: tool for group in contribution.tools for tool in group['tools']}
        tools['select_workflow_draft']('draft-1')
        tools['start_workflow_draft']()
    context = client.start_workflow_draft.call_args.args[3]
    assert 'Original quantities: 12 participants' in context
    assert 'Correction: 16 participants' in context
    assert 'continue' in context
    assert 'unrelated intervening task' not in context


@pytest.mark.parametrize('turn,expected', [(2, ['current.csv']), (3, []), (None, [])])
def test_authoring_attachment_provenance_excludes_unselected_history(isolated_workflow_config, turn, expected):
    from lazymind.config import config
    lazyllm.globals['agentic_config'] = {
        'enable_workflow': True, 'files': ['unrelated.csv', 'current.csv'],
        'history_files_per_turn': {'1': ['unrelated.csv'], '2': ['current.csv']}, 'current_turn_seq': turn,
    }
    client = MagicMock()
    client.create_workflow_draft.return_value.result = {
        'draft': {'id': 'draft-1', 'version': 1},
        'diagnostics': {'valid': True, 'draft_version': 1, 'diagnostics': []},
    }
    with config.temp('workflow_phase1_enabled', True), patch(
        'lazymind.chat.workflow.workflow_manager._client', return_value=client,
    ), patch('lazymind.chat.workflow.workflow_manager._resolve_workflow_attachment') as resolve:
        contribution = resolve_workflow_injection(
            None, conversation_id='conversation-1', current_query='inspect current inventory', workflow_catalog=[],
        )
        tools = {tool.__name__: tool for group in contribution.tools for tool in group['tools']}
        tools['create_workflow_draft']('Inventory', {})
        assert client.create_workflow_draft.call_args.kwargs['task_context']['attachment_refs'] == expected
        resolve.return_value = ('selected-earlier.csv', None)
        tools['create_workflow_draft']('Selected', {}, attachment_refs=['selected-earlier.csv'])
        context = client.create_workflow_draft.call_args.kwargs['task_context']
        assert context['attachment_refs'] == ['selected-earlier.csv']
        resolve.return_value = (None, 'ambiguous file')
        calls = client.create_workflow_draft.call_count
        with pytest.raises(WorkflowClientError, match='ambiguous file'):
            tools['create_workflow_draft']('Rejected', {}, attachment_refs=['missing.csv'])
        assert client.create_workflow_draft.call_count == calls


def test_imported_draft_binds_exact_prior_task_before_edit_and_survives_new_turn(isolated_workflow_config):
    from lazymind.chat.workflow.workflow_manager import _safe_authoring_tools
    from lazymind.workflow_toolkit import HostWorkflowToolkit
    lazyllm.globals['agentic_config'] = {}
    client = MagicMock()
    draft = {'id': 'imported-draft', 'version': 1, 'authoring_context': {},
             'workflow_yaml_content': 'id: draft\nslots: []\nsteps: [{id: first}]',
             'state_yaml_content': 'steps: {first: {mode: auto}}'}
    client.get_workflow_draft.side_effect = lambda _: MagicMock(result=dict(draft))

    def bind(_id, files, version, **kwargs):
        assert files == {}
        assert version == draft['version']
        draft.update(version=version + 1, authoring_context=kwargs['task_context'])
        return MagicMock(result={'draft': dict(draft)})

    client.update_workflow_draft_files.side_effect = bind
    client.start_workflow_draft.return_value.result = {'session_id': 'session'}
    client.get_ready_steps.return_value = {'ready_steps': ['first']}
    original = '编辑草稿 imported-draft 并执行：16人4桌，库存4/15/25。'
    toolkit = HostWorkflowToolkit(lambda: client, origin_ref='conversation-1')
    tools = {t.__name__: t for t in _safe_authoring_tools(
        toolkit, lambda _: None, '继续', conversation_history=[
            {'role': 'user', 'content': original},
            {'role': 'user', 'content': 'unrelated request'},
            {'role': 'assistant', 'content': 'invented quantities'},
        ],
    )}
    tools['select_workflow_draft']('imported-draft')
    assert draft['authoring_context']['requests'] == [original, '继续']
    assert draft['version'] == 2
    # New turn/process has no historical tool receipt and an unrelated history.
    lazyllm.globals['agentic_config'] = {}
    tools = {t.__name__: t for t in _safe_authoring_tools(
        toolkit, lambda _: None, '继续完成', conversation_history=[{'role': 'user', 'content': 'unrelated'}],
    )}
    tools['select_workflow_draft']('imported-draft')
    tools['start_workflow_draft']()
    assert client.update_workflow_draft_files.call_count == 1
    request = client.start_workflow_draft.call_args.args[3]
    assert original in request and '继续完成' in request
    assert 'unrelated' not in request and 'invented' not in request
