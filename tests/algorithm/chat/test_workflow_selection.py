import asyncio
import inspect
import threading
import json
from unittest.mock import MagicMock, patch

import lazyllm
import pytest
from lazyllm.tools.agent.toolsManager import ModuleTool, ToolManager
from lazyllm.module.llms.onlinemodule.supplier.minimax import MinimaxChat

from lazymind.chat.workflow.workflow_manager import (
    _workflow_trigger_tools,
    enforce_startup_clarification_policy,
    resolve_workflow_injection,
    _merge_startup_clarification_context,
)
from lazymind.workflow_sdk import WorkflowClientError


@pytest.fixture(autouse=True)
def workflow_enabled():
    previous = lazyllm.globals.get('agentic_config')
    lazyllm.globals['agentic_config'] = {'enable_workflow': True}
    yield
    if previous is None:
        lazyllm.globals.pop('agentic_config', None)
    else:
        lazyllm.globals['agentic_config'] = previous


def _tool(contribution, name):
    pending = list(contribution.tools)
    while pending:
        tool = pending.pop(0)
        if isinstance(tool, dict):
            pending.extend(tool.get('tools') or [])
        elif tool.__name__ == name:
            return tool
    raise StopIteration(name)


def test_chat_workflow_client_binds_host_history_not_model_fields():
    from lazymind.chat.workflow.workflow_manager import _client

    lazyllm.globals['agentic_config'] = {
        'user_id': 'owner', '_workspace_execution': {'history_id': 'foreground-turn', 'run_id': 'run'},
    }
    with patch('lazymind.chat.workflow.workflow_manager.WorkflowClient') as client:
        _client()
    assert client.call_args.kwargs['trigger_history_id'] == 'foreground-turn'


def _tool_names(contribution):
    names = set()
    pending = list(contribution.tools)
    while pending:
        tool = pending.pop(0)
        if isinstance(tool, dict):
            names.add(str(tool.get('name') or ''))
            pending.extend(tool.get('tools') or [])
        else:
            names.add(tool.__name__)
    return names


@pytest.mark.parametrize('handoff', [False, True])
@pytest.mark.parametrize('user_input,should_resume', [
    ('继续，修订论文', False), ('重试', False), ('', False), ('只采用R1，其余暂缓', True),
])
def test_revision_waits_for_new_answer_instead_of_repeating_automatic_retry(handoff, user_input, should_resume):
    import hashlib
    from lazymind.chat.workflow import workflow_manager as workflows

    pending = {'question': '请确认修订范围',
               'request_sha256': hashlib.sha256('继续，修订论文'.encode()).hexdigest()}
    state = {'attempt_history': {'revise_document': [{
        'attempt': 1, 'status': 'canceled', 'validity': 'effective', 'input_required': pending,
    }]}, 'projection': {'retryable': ['revise_document']}}
    frontier = {'state_version': 7, 'retryable_steps': ['revise_document']}
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = frontier
    toolkit.get_workflow_state.return_value = state
    toolkit.advance_step.return_value = {'status': 'active'}
    with patch.object(workflows, '_client') as factory:
        client = factory.return_value
        client.get_ready_steps.return_value = frontier
        client.get_state.return_value = state
        client.advance.return_value.result = {'status': 'active'}
        tool = (workflows._handoff_tool('session-1', user_input=user_input) if handoff else
                next(tool for tool in workflows._safe_session_tools(toolkit, 'session-1', user_input=user_input)
                     if tool.__name__ == 'advance_step'))
        result = tool('revise_document' if handoff else ['revise_document'])
        advance = client.advance if handoff else toolkit.advance_step
        if should_resume:
            advance.assert_called_once()
        else:
            advance.assert_not_called()
            assert result['outcome'] == 'workflow_input_required'
            assert result['_agent_control']['stop'] is True
            assert result['user_notice'] == pending['question']


def test_obsolete_pause_does_not_block_newer_completed_attempt():
    from lazymind.chat.workflow.workflow_manager import _input_required_result
    pending = {'question': '旧问题', 'request_sha256': 'a' * 64}
    state = {'attempt_history': {'revise_document': [
        {'attempt': 1, 'status': 'canceled', 'input_required': pending},
        {'attempt': 2, 'status': 'succeeded'},
        {'attempt': 3, 'status': 'canceled', 'validity': 'stale', 'input_required': pending},
    ]}}
    assert _input_required_result(state) is None


@pytest.mark.parametrize('workflow_id', [
    'writer-workflow', 'image-workflow', 'ppt-workflow', 'product_solution_delivery',
])
def test_manager_never_injects_domain_navigation_tools(workflow_id):
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory:
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'status': 'active', 'state_version': 3,
        }
        contribution = resolve_workflow_injection({'session_id': 'session-1', 'workflow_id': workflow_id})
    product_tools = {'get_product_stage_options', 'read_product_project_artifact', 'relay_product_stage'}
    names = _tool_names(contribution)
    assert names & product_tools == set()


def test_mentioned_workflow_is_injected_as_authoritative_selection():
    catalog = [{
        'workflow_ref': 'builtin:image-workflow',
        'workflow_id': 'image-workflow',
        'revision_id': 'revision-1',
        'name': 'AI image generation',
    }]
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.httpx.get',
    ) as http_get:
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='run it now',
            workflow_catalog=catalog,
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
                'tool_description': "Load the exact 'AI image generation' Workflow",
                'prompt': 'Call the bound trigger; do not call list_workflows.',
            }],
        )
    client_factory.return_value.get_workflow.assert_called_once_with('image-workflow', 'revision-1')
    http_get.assert_not_called()

    assert 'builtin:image-workflow' in contribution.runtime_context
    assert 'revision-1' in contribution.runtime_context
    assert '"current_query": "run it now"' in contribution.runtime_context
    assert 'including retryable and rewindable targets' in contribution.runtime_context
    assert 'do not hand off early' in contribution.runtime_context
    assert 'explanation of the result in Chat' in contribution.runtime_context
    assert 'rewindable' in _tool(contribution, 'advance_step_and_hand_off').__doc__
    assert 'LAST step' in _tool(contribution, 'advance_step_and_hand_off').__doc__
    assert list(inspect.signature(
        _tool(contribution, 'trigger_image_workflow'),
    ).parameters) == ['request_context', 'clarification_extractions']
    assert 'prepare_workflow' not in _tool_names(contribution)
    assert 'list_workflow_attachments' not in _tool_names(contribution)
    assert 'bind_workflow_input' not in _tool_names(contribution)


@pytest.mark.parametrize('json_encoded', [False, True])
@pytest.mark.parametrize('material_type', ['', 'file', 'image'])
def test_dynamic_trigger_loads_pinned_remote_package_without_listing(json_encoded, material_type, tmp_path):
    attachment = tmp_path / ('report.png' if material_type == 'image' else 'report.pdf')
    mime_type = 'image/png' if material_type == 'image' else 'application/pdf'
    attachment.write_bytes(b'test attachment')
    lazyllm.globals['agentic_config']['files'] = [str(attachment)]
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1, 'ready_steps': ['prompt'],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.workflow_manager._resolve_workflow_attachment', return_value=(
        str(attachment), None,
    )), patch('lazymind.chat.workflow.file_adapter.WorkflowClient.import_input_resource') as import_resource:
        import_resource.return_value.result = {
            'resource_id': 'resource-1', 'revision': 1, 'content_hash': 'sha256:test',
            'name': attachment.name, 'mime_type': mime_type, 'size': 15,
        }
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
            **({'compiled_graph': {
                'material_types': {'source': material_type},
                'material_producers': {'source': {'kind': 'external'}},
            }} if material_type else {}),
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['prompt'], 'ready': ['prompt'], 'blocked': []},
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='original workflow request',
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
                'name': 'AI image generation',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
                'tool_description': 'Load selected workflow',
                'prompt': 'Call the bound trigger; do not call list_workflows.',
            }],
        )

        trigger = _tool(contribution, 'trigger_image_workflow')
        bindings = {'source': attachment.name}
        tool = ModuleTool(apply_func=trigger, schema_func=trigger)
        arguments = tool._validate_input({'input_bindings': json.dumps(bindings) if json_encoded else bindings})
        result = trigger(**arguments)

    client_factory.return_value.list_workflows.assert_not_called()
    client_factory.return_value.get_workflow.assert_called_once_with(
        'image-workflow', 'revision-1',
    )
    assert result['status'] == 'prepared'
    assert result['outcome'] == 'ready'
    assert result['request_context'].startswith('original workflow request')
    assert attachment.name in result['request_context']
    assert result['revision_id'] == 'revision-1'
    assert result['reachable_steps'] == ['prompt']
    assert result['ready_steps'] == ['prompt']
    import_resource.assert_called_once_with(attachment.name, mime_type, b'test attachment')
    toolkit.prepare_workflow.assert_called_once_with(
        'image-workflow', input_bindings={
            'source': {'resource_id': 'resource-1', 'revision': 1,
                       'content_hash': 'sha256:test'},
        }, request_context=result['request_context'], workflow_mode='dynamic',
    )
    toolkit.advance_step.assert_not_called()


@pytest.mark.parametrize('json_encoded', [False, True])
@pytest.mark.parametrize('material_type,value', [('text', '3000'), ('json', '{"target":3000}')])
def test_dynamic_trigger_imports_scalar_binding_without_conversation_attachments(json_encoded, material_type, value):
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1, 'ready_steps': ['draft'],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.file_adapter.WorkflowClient.import_input_resource') as import_resource:
        import_resource.return_value.result = {
            'resource_id': 'text-resource', 'revision': 1, 'content_hash': 'sha256:text',
            'name': 'target_length.txt', 'mime_type': 'text/plain; charset=utf-8', 'size': len(value),
        }
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'report', 'revision_id': 'revision-1',
            'compiled_graph': {
                'material_types': {'target_length': material_type},
                'material_producers': {'target_length': {'kind': 'external'}},
            },
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['draft'], 'ready': ['draft'], 'blocked': []},
        }
        contribution = resolve_workflow_injection(
            None, current_query='write about 3000 words',
            workflow_catalog=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report',
                'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:report'],
            workflow_activations=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report',
                'revision_id': 'revision-1', 'tool_name': 'trigger_report_workflow',
            }],
        )

        trigger = _tool(contribution, 'trigger_report_workflow')
        bindings = {'target_length': value}
        tool = ModuleTool(apply_func=trigger, schema_func=trigger)
        arguments = tool._validate_input({'input_bindings': json.dumps(bindings) if json_encoded else bindings})
        result = trigger(**arguments)

    import_resource.assert_called_once_with('target_length.txt', 'text/plain; charset=utf-8', value.encode('utf-8'))
    assert result['session_id'] == 'session-1'
    toolkit.prepare_workflow.assert_called_once_with(
        'report', input_bindings={
            'target_length': {
                'resource_id': 'text-resource', 'revision': 1,
                'content_hash': 'sha256:text',
            },
        }, request_context='write about 3000 words', workflow_mode='dynamic',
    )


@pytest.mark.parametrize('bindings', [
    '{bad json', '[]', 'null', '"text"', '{"target_length":300}',
    '{"target_length":{"data":"300"}}', '{"unexposed":"300"}',
])
def test_trigger_rejects_invalid_json_bindings_before_import_or_preparation(bindings):
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
    ) as toolkit, patch('lazymind.chat.workflow.workflow_manager._import_text_binding') as import_text:
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'report', 'revision_id': 'revision-1',
            'runtime': {'trigger_inputs': ['target_length']},
            'compiled_graph': {
                'material_types': {'target_length': 'text'},
                'material_producers': {'target_length': {'kind': 'external'}},
            },
        }
        contribution = resolve_workflow_injection(
            None, current_query='write about 300 words',
            workflow_catalog=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report', 'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:report'],
            workflow_activations=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report',
                'revision_id': 'revision-1', 'tool_name': 'trigger_report_workflow',
            }],
        )
        trigger = _tool(contribution, 'trigger_report_workflow')
        tool = ModuleTool(apply_func=trigger, schema_func=trigger)
        arguments = tool._validate_input({'input_bindings': bindings})

        with pytest.raises(WorkflowClientError):
            trigger(**arguments)

    import_text.assert_not_called()
    toolkit.return_value.prepare_workflow.assert_not_called()


@pytest.mark.parametrize('json_encoded', [False, True])
@pytest.mark.parametrize('has_required_input', [False, True])
def test_trigger_omits_blank_bindings_and_preserves_runtime_missing_inputs(json_encoded, has_required_input):
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = (
        {'session_id': 'session-1', 'ready_steps': ['draft']}
        if has_required_input else {'status': 'needs_input', 'missing_inputs': ['topic']}
    )
    bindings = {'topic': '社区自习室' if has_required_input else ' ',
                'target_length': '', 'source': '  ', 'reference': '\n', 'preferences': '\t'}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.workflow_manager._import_text_binding', return_value={
        'resource_id': 'topic-resource', 'revision': 1, 'content_hash': 'sha256:topic',
    }) as import_text, patch(
        'lazymind.chat.workflow.workflow_manager._resolve_workflow_attachment',
    ) as resolve_attachment:
        client = client_factory.return_value
        client.get_workflow.return_value.result = {
            'workflow_id': 'report', 'revision_id': 'revision-1',
            'runtime': {'trigger_inputs': list(bindings)},
            'compiled_graph': {
                'material_types': {'topic': 'text', 'target_length': 'text', 'source': 'file',
                                   'reference': 'image', 'preferences': 'json'},
                'material_producers': {key: {'kind': 'external'} for key in bindings},
            },
        }
        client.get_state.return_value = {
            'session_id': 'session-1', 'projection': {'ready': ['draft']},
        }
        contribution = resolve_workflow_injection(
            None, current_query='设计社区自习室预约产品，只做产品方向，使用默认结构',
            workflow_catalog=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report', 'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:report'],
            workflow_activations=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report',
                'revision_id': 'revision-1', 'tool_name': 'trigger_report_workflow',
            }],
        )
        trigger = _tool(contribution, 'trigger_report_workflow')
        tool = ModuleTool(apply_func=trigger, schema_func=trigger)
        arguments = tool._validate_input({'input_bindings': json.dumps(bindings) if json_encoded else bindings})

        result = trigger(**arguments)

    expected = {'topic': import_text.return_value} if has_required_input else {}
    assert toolkit.prepare_workflow.call_args.kwargs['input_bindings'] == expected
    resolve_attachment.assert_not_called()
    if has_required_input:
        import_text.assert_called_once_with('topic', '社区自习室')
        assert result['session_id'] == 'session-1'
        assert result['outcome'] == 'ready'
    else:
        import_text.assert_not_called()
        client.get_state.assert_not_called()
        assert result['outcome'] == 'waiting_for_input'
        assert result['missing_inputs'] == ['topic']
        assert 'session_id' not in result
    toolkit.advance_step.assert_not_called()


def test_selected_workflow_declares_missing_only_startup_clarification():
    runtime = {
        'clarification_fields': [
            {'id': 'topic', 'label': '主题', 'question': '主题是什么？', 'type': 'text'},
            {'id': 'slide_count', 'label': '页数', 'question': '生成多少页？',
             'type': 'single', 'choices': ['3 页', '5 页'], 'allow_other': False},
        ],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.httpx.get',
    ) as http_get:
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'ppt-workflow', 'revision_id': 'revision-1', 'runtime': runtime,
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='给协和医院做一份科技风 PPT',
            workflow_catalog=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'runtime': runtime,
            }],
            allowed_workflow_refs=['builtin:ppt-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_ppt_workflow',
            }],
        )
    client_factory.return_value.get_workflow.assert_called_once_with('ppt-workflow', 'revision-1')
    http_get.assert_not_called()

    assert contribution.runtime_policy == runtime
    assert 'startup_clarification_fields' in contribution.runtime_context
    assert '主题是什么？' in contribution.runtime_context
    assert '生成多少页？' in contribution.runtime_context
    assert '"allow_other": false' in contribution.runtime_context


def test_active_workflow_retains_missing_preference_clarification():
    runtime = {'clarification_fields': [{
        'id': 'experiment_execution', 'question': '是否允许运行实验？',
        'type': 'single', 'choices': ['不允许', '允许'], 'choice_policy': 'fixed',
    }]}
    with patch('lazymind.chat.workflow.workflow_manager._client') as factory:
        factory.return_value.get_state.return_value = {'session_id': 'session', 'status': 'active'}
        contribution = resolve_workflow_injection({
            'session_id': 'session', 'workflow_id': 'paper-writing', 'runtime': runtime,
        }, current_query='进入实验')
    assert contribution.runtime_policy == runtime
    assert 'default input binding is not a user answer' in contribution.runtime_context
    assert 'experiment_execution' in contribution.runtime_context


def test_active_workflow_keeps_pinned_stage_guidance_on_continue():
    guidance = 'Missing experiment data requires ask_user. Draft only from the confirmed outline.'
    with patch('lazymind.chat.workflow.workflow_manager._client') as factory:
        factory.return_value.get_state.return_value = {'session_id': 'session', 'status': 'active'}
        factory.return_value.get_workflow.return_value.result = {'when_to_use': guidance}
        contribution = resolve_workflow_injection(
            {'session_id': 'session', 'workflow_id': 'paper-writing', 'revision_id': 'pinned'},
            current_query='继续',
            workflow_catalog=[{'workflow_id': 'paper-writing', 'workflow_ref': 'builtin:paper-writing',
                               'revision_id': 'new-head', 'when_to_use': 'Different latest workflow rules.'}],
        )
    factory.return_value.get_workflow.assert_called_once_with('paper-writing', 'pinned')
    assert guidance in contribution.runtime_context
    assert 'Different latest workflow rules.' not in contribution.runtime_context
    assert 'advance_step' in _tool_names(contribution)


def test_fixed_startup_choice_policy_overrides_model_other_option():
    runtime = {
        'clarification_fields': [{
            'id': 'generate_background_images',
            'question': '是否为每一页启用 AI 生成底图？',
            'type': 'single',
            'choice_policy': 'fixed',
            'choices': ['启用｜为每页生成独立 AI 底图', '不启用｜使用纯色、渐变和矢量装饰'],
        }],
    }

    questions = enforce_startup_clarification_policy([{
        'id': 'generate_background_images',
        'text': '是否为这份 PPT 启用 AI 底图？',
        'type': 'single',
        'choices': ['启用', '不启用', '其他'],
    }], runtime)

    assert questions == [{
        'id': 'generate_background_images',
        'text': '是否为这份 PPT 启用 AI 底图？',
        'type': 'single',
        'choices': ['启用｜为每页生成独立 AI 底图', '不启用｜使用纯色、渐变和矢量装饰'],
        'choice_policy': 'fixed',
        'allow_other': False,
    }]


def test_seed_startup_choice_policy_remains_open_ended():
    questions = [{
        'id': 'slide_count',
        'text': '希望生成多少页？',
        'type': 'single',
        'choices': ['3 页', '5 页'],
    }]
    runtime = {
        'clarification_fields': [{
            **questions[0],
            'choice_policy': 'seed',
        }],
    }

    assert enforce_startup_clarification_policy(questions, runtime) == questions


def test_default_trigger_merges_startup_clarification_context():
    runtime = {
        'clarification_fields': [
            {'id': 'topic', 'question': '主题是什么？', 'type': 'text'},
            {'id': 'target_customer', 'question': '面向哪类客户？', 'type': 'text'},
        ],
    }
    history = [
        {'role': 'user', 'content': '根据知识库生成两页企业招标准则 PPT'},
        {
            'role': 'assistant',
            'content': '',
            'tool_calls': [{
                'id': 'ask-1',
                'type': 'function',
                'function': {
                    'name': 'ask_user',
                    'arguments': '{"questions":[{"id":"target_customer",'
                                 '"text":"面向哪类客户？","type":"single",'
                                 '"choices":["公司负责人","采购部门"]}]}',
                },
            }],
        },
        {'role': 'tool', 'name': 'ask_user', 'tool_call_id': 'ask-1',
         'content': 'The user submitted the form.'},
    ]
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_requirements'],
    }
    toolkit.get_ready_steps.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_requirements'],
        'retryable_steps': [], 'rewindable_steps': [],
    }
    toolkit.advance_step.return_value = {'status': 'succeeded'}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'ppt-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'ready': ['analyze_requirements']},
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='面向哪类客户？: 公司负责人',
            conversation_history=history,
            workflow_catalog=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'runtime': runtime,
            }],
            allowed_workflow_refs=['builtin:ppt-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_ppt_workflow',
            }],
        )
        # Even if the model supplies only this turn's answer, Host preserves
        # the original request and all of its already-known fields.
        result = _tool(contribution, 'trigger_ppt_workflow')(
            request_context='面向哪类客户？: 公司负责人',
        )
        _tool(contribution, 'advance_step')(['analyze_requirements'])

    assert '根据知识库生成两页企业招标准则 PPT' in result['request_context']
    assert '面向哪类客户？: 公司负责人' in result['request_context']
    toolkit.prepare_workflow.assert_called_once_with(
        'ppt-workflow', input_bindings={}, request_context=result['request_context'],
        workflow_mode='dynamic',
    )
    command = toolkit.advance_step.call_args.args[2][0]
    assert command.user_input == result['request_context']


def test_completed_historical_clarification_does_not_block_a_new_workflow_request():
    runtime = {'clarification_fields': [{
        'id': 'topic', 'question': '这份 PPT 的主题是什么？', 'type': 'text',
    }]}
    history = [
        {'role': 'user', 'content': '做一个 PPT'},
        {
            'role': 'assistant',
            'tool_calls': [{
                'id': 'ask-old',
                'type': 'function',
                'function': {
                    'name': 'ask_user',
                    'arguments': json.dumps({'questions': [{
                        'id': 'topic', 'text': '这份 PPT 的主题是什么？', 'type': 'text',
                    }]}, ensure_ascii=False),
                },
            }],
        },
        {'role': 'tool', 'name': 'ask_user', 'tool_call_id': 'ask-old', 'content': '产品介绍'},
        {'role': 'assistant', 'content': 'PPT 已生成完成。'},
        {'role': 'user', 'content': '再做一份 PPT'},
    ]

    assert _merge_startup_clarification_context('再做一份 PPT', history, runtime) == '再做一份 PPT'


def test_interrupted_historical_clarification_does_not_block_a_new_request():
    runtime = {'clarification_fields': [{
        'id': 'generate_background_images',
        'question': '是否启用 AI 底图？',
        'type': 'single',
        'choices': ['启用', '不启用'],
    }]}
    history = [
        {'role': 'user', 'content': '做一个春节 PPT'},
        {
            'role': 'assistant',
            'tool_calls': [{
                'id': 'ask-interrupted',
                'type': 'function',
                'function': {
                    'name': 'ask_user',
                    'arguments': json.dumps({'questions': [{
                        'id': 'generate_background_images',
                        'text': '是否启用 AI 底图？',
                        'type': 'single',
                        'choices': ['启用', '不启用'],
                    }]}, ensure_ascii=False),
                },
            }],
        },
        {'role': 'tool', 'name': 'ask_user', 'tool_call_id': 'ask-interrupted',
         'content': 'The user submitted the form.'},
        {'role': 'user', 'content': '不启用'},
        # The workflow crashed here, before an assistant completion was saved.
    ]

    assert _merge_startup_clarification_context('重新做一个春节 PPT', history, runtime) == '重新做一个春节 PPT'
    merged = _merge_startup_clarification_context('不启用', history, runtime)
    assert '做一个春节 PPT' in merged
    assert 'Clarification answers:\n不启用' in merged


def test_clarification_answer_turn_can_pass_merged_request_context_to_trigger():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_requirements'],
    }
    merged = (
        '原始需求：制作医院智算应用技术方案。'
        '补充：8页；客户是协和医院；科技未来风格。'
    )
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'ppt-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'ready': ['analyze_requirements']},
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='8页，协和医院，科技未来风格',
            workflow_catalog=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:ppt-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_ppt_workflow',
            }],
        )

        result = _tool(contribution, 'trigger_ppt_workflow')(request_context=merged)

    assert result['request_context'] == merged
    toolkit.prepare_workflow.assert_called_once_with(
        'ppt-workflow', input_bindings={}, request_context=merged, workflow_mode='dynamic',
    )


def test_dynamic_trigger_activates_advance_step_in_the_same_agent_turn():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1, 'ready_steps': ['prompt'],
    }
    toolkit.get_ready_steps.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['prompt'], 'retryable_steps': [], 'rewindable_steps': [],
    }
    toolkit.advance_step.return_value = {'status': 'succeeded'}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['prompt'], 'ready': ['prompt']},
        }
        contribution = resolve_workflow_injection(
            {'workflow_mode': 'dynamic'},
            current_query='run it', conversation_id='conversation-1',
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
            }],
        )

        assert 'advance_step' in _tool_names(contribution)
        assert 'advance_step_and_hand_off' in _tool_names(contribution)
        assert contribution.stop_tools == []
        _tool(contribution, 'trigger_image_workflow')()
        result = _tool(contribution, 'advance_step')(['prompt'])

    assert result == {'status': 'succeeded'}
    assert toolkit.advance_step.call_args.args[0] == 'session-1'
    assert toolkit.advance_step.call_args.args[1] == 1


def test_selected_workflow_queries_do_not_auto_initialize_without_attachments():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_requirements'],
    }
    toolkit.get_ready_steps.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_requirements'],
        'retryable_steps': [], 'rewindable_steps': [],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'ppt-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {
                'reachable': ['analyze_requirements'],
                'ready': ['analyze_requirements'],
            },
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='生成三页关于加减法数学题的PPT',
            conversation_id='conversation-1',
            workflow_catalog=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:ppt-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:ppt-workflow',
                'workflow_id': 'ppt-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_ppt_workflow',
            }],
        )

        for name in ('get_ready_steps', 'get_workflow_state', 'list_workflow_inputs', 'list_artifacts'):
            with pytest.raises(WorkflowClientError, match='Call the selected trigger'):
                _tool(contribution, name)()
        toolkit.prepare_workflow.assert_not_called()
        _tool(contribution, 'trigger_ppt_workflow')()
        result = _tool(contribution, 'get_ready_steps')()
        repeated_trigger = _tool(contribution, 'trigger_ppt_workflow')()

    assert result['ready_steps'] == ['analyze_requirements']
    assert repeated_trigger['outcome'] == 'already_initialized'
    assert repeated_trigger['session_id'] == 'session-1'
    toolkit.prepare_workflow.assert_called_once_with(
        'ppt-workflow', input_bindings={},
        request_context='生成三页关于加减法数学题的PPT',
        workflow_mode='dynamic',
    )


def test_startup_validation_and_input_binding_are_atomic():
    """Replay wrong arguments and early inspection without consuming the launch."""
    from pydantic import ValidationError
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {'session_id': 'session-1', 'state_version': 1}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.workflow_manager._import_text_binding', return_value={
        'resource_id': 'resource-1', 'revision': 1, 'content_hash': 'sha256:test',
    }) as import_text:
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'report', 'runtime': {'trigger_inputs': ['source']},
            'compiled_graph': {
                'material_types': {'source': 'text'},
                'material_producers': {'source': {'kind': 'external'}},
            },
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1, 'projection': {'ready': ['review']},
        }
        contribution = resolve_workflow_injection(
            None, current_query='review the supplied text', conversation_id='conversation-1',
            allowed_workflow_refs=['builtin:report'],
            workflow_activations=[{
                'workflow_ref': 'builtin:report', 'workflow_id': 'report',
                'tool_name': 'trigger_report_workflow',
            }],
        )
        manager = ToolManager(contribution.tools)
        trigger = _tool(contribution, 'trigger_report_workflow')
        with pytest.raises(ValidationError):
            manager.tools_info['trigger_report_workflow']._validate_input({'input': 'text'})
        with pytest.raises(WorkflowClientError, match='Call the selected trigger'):
            _tool(contribution, 'list_workflow_inputs')()
        toolkit.prepare_workflow.assert_not_called()
        trigger(input_bindings={'source': 'manuscript'})
        import_text.assert_called_once_with('source', 'manuscript')
        assert toolkit.prepare_workflow.call_args.kwargs['input_bindings']['source']['resource_id'] == 'resource-1'
        with pytest.raises(WorkflowClientError, match='different inputs'):
            trigger(input_bindings={'source': 'different manuscript'})
        assert import_text.call_count == 1
        assert toolkit.prepare_workflow.call_count == 1


def test_dynamic_trigger_exposes_handoff_after_session_is_created_in_same_turn():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1, 'ready_steps': ['prompt'],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client = client_factory.return_value
        client.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        client.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['prompt'], 'ready': ['prompt']},
        }
        client.get_ready_steps.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'ready_steps': ['review'], 'retryable_steps': [], 'rewindable_steps': [],
        }
        client.advance.return_value.result = {'status': 'queued'}
        contribution = resolve_workflow_injection(
            {'workflow_mode': 'dynamic'},
            current_query='run it', conversation_id='conversation-1',
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
            }],
        )

        _tool(contribution, 'trigger_image_workflow')()
        result = _tool(contribution, 'advance_step_and_hand_off')('review')

    assert result == '{"status": "queued"}'
    request = client.advance.call_args.args[0]
    assert request.session_id == 'session-1'
    assert request.handoff is True
    assert request.steps[0].step_id == 'review'
    assert request.steps[0].user_input == 'run it'


def test_active_workflow_forwards_current_edit_request_and_focus_to_step():
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = {
        'session_id': 'session-1', 'state_version': 7,
        'ready_steps': [], 'retryable_steps': [], 'rewindable_steps': ['generate_ppt'],
    }
    toolkit.advance_step.return_value = {'status': 'succeeded'}
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'completed', 'state_version': 7,
            'projection': {
                'completed': True,
                'rewindable': ['generate_ppt'],
            },
        }
        contribution = resolve_workflow_injection(
            {
                'session_id': 'session-1',
                'workflow_id': 'deck-workflow',
                'focused_tab': 'composite_preview',
                'focused_sort_order': 2,
            },
            conversation_id='conversation-1',
            current_query='把这一页标题改成期末练习',
            workflow_catalog=[
                {
                    'workflow_ref': 'builtin:writer-workflow',
                    'workflow_id': 'writer-workflow',
                    'runtime': {'completed_edit_step': 'draft'},
                },
                {
                    'workflow_ref': 'builtin:deck-workflow',
                    'workflow_id': 'deck-workflow',
                    'runtime': {
                        'completed_edit_step': 'generate_ppt',
                        'completed_edit_routing': (
                            'For whole-slide insertions, rewind to build_outline.'
                        ),
                    },
                },
            ],
            allowed_workflow_refs=[
                'builtin:writer-workflow', 'builtin:deck-workflow',
            ],
        )
        # resolve_workflow_injection's patch is applied to agentic_config by ChatService.
        assert 'including retryable and rewindable targets' in contribution.runtime_context
        assert 'do not hand off early' in contribution.runtime_context
        assert 'explanation of the result in Chat' in contribution.runtime_context
        lazyllm.globals['agentic_config'].update(contribution.agentic_config_patch)
        lazyllm.globals['agentic_config']['workflow_current_query'] = '过期的原始深色生成要求'
        result = _tool(contribution, 'advance_step')(['generate_ppt'])

    assert result == {'status': 'succeeded'}
    command = toolkit.advance_step.call_args.args[2][0]
    assert command.user_input == '把这一页标题改成期末练习'
    assert 'sort order 2' in command.runtime_instruction


def _ppt_completed_action_policy():
    from pathlib import Path
    import yaml
    return yaml.safe_load(Path('workflows/ppt-workflow/workflow.yaml').read_text(encoding='utf-8'))['runtime']


def test_completed_native_deck_exposes_scoped_editor_despite_old_rerun_policy():
    toolkit = MagicMock()
    toolkit.list_artifacts.return_value = {'artifacts': [
        {'slot': 'native_pptx', 'selected': True, 'validity': 'effective'},
    ]}
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory, patch(
        'lazymind.chat.engine.tools.subagent_chat_tools.create_subagent',
        return_value={'status': 'ok'},
    ) as edit:
        client_factory.return_value.get_state.return_value = {
            'status': 'completed', 'projection': {'completed': True},
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'deck-workflow'},
            conversation_id='conversation-1', current_query='修改日期并写每页讲稿',
            workflow_catalog=[{'workflow_ref': 'builtin:deck-workflow',
                               'workflow_id': 'deck-workflow',
                               'runtime': _ppt_completed_action_policy()}],
        )
        # This is in workflow_tools, which survive ChatService's bound isolation.
        editor = _tool(contribution, 'edit_current_pptx')
        assert 'edit_current_pptx' in contribution.stop_tools
        editor('修改日期并写每页讲稿，保持其他内容不变')
        args = edit.call_args.kwargs
        assert args['agent_type'] == 'pptx_edit'
        assert args['objective'] == '修改日期并写每页讲稿，保持其他内容不变'
        assert args['params']['_pptx_edit_session_id'] == 'session-1'
        assert args['params']['tools_only'] is True
        assert args['params']['terminal_tools'] == ['publish_pptx_edit']
        assert args['output_slots'] == ['pptx_edit_receipt']
        toolkit.advance_step.assert_not_called()
        assert 'Do NOT call' in contribution.runtime_context
        assert 'Only an explicit user request to regenerate/restructure' in contribution.runtime_context
        assert 'authorized exception' in contribution.runtime_context
        with pytest.raises(ValueError):
            editor('')


def test_native_editor_rejects_stale_or_ambiguous_selection():
    from lazymind.chat.workflow.completed_actions import load_completed_actions
    toolkit = MagicMock()
    for rows in ([], [{'slot': 'native_pptx', 'validity': 'stale'}],
                 [{'slot': 'native_pptx', 'selected': False}],
                 [{'slot': 'native_pptx'}, {'slot': 'native_pptx'}]):
        toolkit.list_artifacts.return_value = {'artifacts': rows}
        assert load_completed_actions(toolkit, 'session-1', _ppt_completed_action_policy(),
                                      register=lambda f: f) == []


def test_async_workflow_initialization_allows_core_callback_and_preserves_session():
    from lazymind.chat.workflow.workflow_manager import resolve_workflow_injection_async

    async def scenario():
        loop = asyncio.get_running_loop()
        event_loop_thread = threading.get_ident()
        expected_sid = lazyllm.globals._sid
        expected_local_sid = lazyllm.locals._sid
        callbacks = []

        async def inspect_document():
            callbacks.append('inspected')
            return {'artifacts': [{'slot': 'native_pptx', 'selected': True,
                                   'validity': 'effective'}]}

        def list_artifacts(_session_id):
            assert threading.get_ident() != event_loop_thread
            assert lazyllm.globals._sid == expected_sid
            assert lazyllm.locals._sid == expected_local_sid
            # Reproduce Core waiting for a callback served by the Chat event loop.
            return asyncio.run_coroutine_threadsafe(inspect_document(), loop).result(timeout=2)

        toolkit = MagicMock()
        toolkit.list_artifacts.side_effect = list_artifacts
        with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
                   return_value=toolkit), patch(
            'lazymind.chat.workflow.workflow_manager._client',
        ) as client_factory:
            client_factory.return_value.get_state.return_value = {
                'status': 'completed', 'projection': {'completed': True},
            }
            contribution = await asyncio.wait_for(resolve_workflow_injection_async(
                {'session_id': 'session-1', 'workflow_id': 'deck-workflow'},
                conversation_id='conversation-1', current_query='修改日期',
                workflow_catalog=[{'workflow_ref': 'builtin:deck-workflow',
                                   'workflow_id': 'deck-workflow',
                                   'runtime': _ppt_completed_action_policy()}],
            ), timeout=3)
            assert _tool(contribution, 'edit_current_pptx')
            assert callbacks == ['inspected']

    asyncio.run(scenario())
    # The production ASGI path must use the nonblocking adapter too.
    from pathlib import Path
    source = Path('algorithm/lazymind/chat/service/chat_service.py').read_text(encoding='utf-8')
    assert 'workflow_contribution = await resolve_workflow_injection_async(' in source


def test_manager_preserves_continue_for_all_workflows():
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = {
        'session_id': 'session-1', 'state_version': 7,
        'ready_steps': ['analyze_requirements'],
        'retryable_steps': [], 'rewindable_steps': [], 'continue_steps': [],
    }
    toolkit.advance_step.return_value = {'status': 'succeeded'}
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'waiting', 'state_version': 7,
            'projection': {'ready': ['analyze_requirements']},
        }
        ppt = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'ppt-workflow'},
            conversation_id='conversation-1', current_query='继续',
        )
        lazyllm.globals['agentic_config'].update(ppt.agentic_config_patch)
        _tool(ppt, 'advance_step')(['analyze_requirements'])

        writer = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer'},
            conversation_id='conversation-1', current_query='继续',
        )
        lazyllm.globals['agentic_config'].update(writer.agentic_config_patch)
        _tool(writer, 'advance_step')(['analyze_requirements'])

    assert toolkit.advance_step.call_args_list[0].args[2][0].user_input == '继续'
    assert toolkit.advance_step.call_args_list[1].args[2][0].user_input == '继续'


def test_dynamic_trigger_defaults_request_context_to_current_query():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1, 'ready_steps': ['prompt'],
    }
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['prompt'], 'ready': ['prompt']},
        }
        contribution = resolve_workflow_injection(
            None,
            current_query='run the selected workflow',
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
            }],
        )

        result = _tool(contribution, 'trigger_image_workflow')()

    assert result['request_context'] == 'run the selected workflow'
    toolkit.advance_step.assert_not_called()


def test_dynamic_trigger_preserves_exact_query_instead_of_model_paraphrase():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {
        'session_id': 'session-1', 'state_version': 1,
        'ready_steps': ['analyze_subject'],
    }
    original = '搜索一张哈兰德的照片，然后给他球衣画上必胜两个字'
    paraphrase = '生成一张哈兰德在球场上的写实照片，球衣印有必胜'
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 1,
            'projection': {'reachable': ['analyze_subject'], 'ready': ['analyze_subject']},
        }
        contribution = resolve_workflow_injection(
            None,
            current_query=original,
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow',
                'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
            }],
        )

        result = _tool(contribution, 'trigger_image_workflow')(
            request_context=paraphrase,
        )

    assert result['request_context'] == original
    toolkit.prepare_workflow.assert_called_once_with(
        'image-workflow', input_bindings={}, request_context=original,
        workflow_mode='dynamic',
    )


def test_dynamic_trigger_returns_waiting_without_advancing_when_no_step_is_ready():
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {'status': 'missing_inputs'}
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client_factory.return_value.get_workflow.return_value.result = {
            'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
        }
        contribution = resolve_workflow_injection(
            None, current_query='run it', conversation_id='conversation-1',
            workflow_catalog=[{'workflow_ref': 'builtin:image-workflow',
                               'workflow_id': 'image-workflow', 'revision_id': 'revision-1'}],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{'workflow_ref': 'builtin:image-workflow',
                                   'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
                                   'tool_name': 'trigger_image_workflow'}],
        )

        result = _tool(contribution, 'trigger_image_workflow')()

    assert result['status'] == 'waiting'
    assert result['outcome'] == 'waiting_for_input'
    toolkit.advance_step.assert_not_called()


def test_enabled_workflow_without_catalog_exposes_only_lazy_authoring_group():
    contribution = resolve_workflow_injection(None, workflow_catalog=[])

    assert contribution.runtime_context == ''
    assert _tool_names(contribution) >= {'workflow_authoring', 'create_workflow_draft'}
    assert 'get_workflow' not in _tool_names(contribution)


def test_model_tool_projection_hides_controller_lifecycle_tools_without_session():
    contribution = resolve_workflow_injection(None, workflow_catalog=[])

    names = _tool_names(contribution)
    assert 'prepare_workflow' not in names
    assert 'start_workflow' not in names
    assert 'stop_workflow' not in names
    assert 'resume_workflow' not in names


@pytest.mark.parametrize('status', ['active', 'waiting', 'failed', 'completed', 'stopped'])
def test_existing_session_hides_controller_lifecycle_tools(status):
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory:
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'status': status, 'state_version': 3,
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'image-workflow'},
            conversation_id='conversation-1',
            workflow_catalog=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
            }],
            allowed_workflow_refs=['builtin:image-workflow'],
            workflow_activations=[{
                'workflow_ref': 'builtin:image-workflow',
                'workflow_id': 'image-workflow', 'revision_id': 'revision-1',
                'tool_name': 'trigger_image_workflow',
                'tool_description': 'Load selected workflow',
            }],
        )

    names = _tool_names(contribution)
    assert 'trigger_image_workflow' not in names
    assert 'prepare_workflow' not in names
    assert 'start_workflow' not in names
    assert 'stop_workflow' not in names
    assert 'resume_workflow' not in names


def test_existing_session_tools_inject_protocol_and_concurrency_fields():
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = {
        'state_version': 7, 'ready_steps': ['draft'],
        'retryable_steps': [], 'rewindable_steps': [],
    }
    toolkit.advance_step.return_value = {'status': 'succeeded'}
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'active', 'state_version': 7,
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer'},
            conversation_id='conversation-1',
        )

    advance = _tool(contribution, 'advance_step')
    assert list(inspect.signature(advance).parameters) == ['step_ids', 'request_quote', 'repair_evidence', 'partial_indices']
    assert list(inspect.signature(_tool(contribution, 'get_workflow_state')).parameters) == []
    assert advance(['draft']) == {'status': 'succeeded'}
    args = toolkit.advance_step.call_args.args
    assert args[0] == 'session-1'
    assert args[1] == 7
    assert args[2][0].step_id == 'draft'
    assert args[2][0].objective == ''
    assert args[2][0].task_id == ''


def test_advance_step_refreshes_state_version_once_on_conflict():
    toolkit = MagicMock()
    toolkit.get_ready_steps.side_effect = [
        {'state_version': 7, 'ready_steps': ['draft']},
        {'state_version': 8, 'ready_steps': ['draft']},
    ]
    toolkit.advance_step.side_effect = [
        WorkflowClientError('STATE_VERSION_CONFLICT', 'stale'),
        {'status': 'succeeded'},
    ]
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'active', 'state_version': 7,
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer'},
            conversation_id='conversation-1',
        )

    result = _tool(contribution, 'advance_step')(['draft'])

    assert result['status'] == 'succeeded'
    assert result['state_version_refreshed'] is True
    assert [call.args[1] for call in toolkit.advance_step.call_args_list] == [7, 8]


def test_handoff_stop_is_controlled_by_result_not_static_tool_name():
    toolkit = MagicMock()
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'active', 'state_version': 7,
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer'},
            conversation_id='conversation-1',
        )

    # PR #79 stops only on accepted handoff results; a rejected call must not end the turn.
    assert contribution.stop_tools == []


def test_advance_step_returns_user_notice_when_target_changes_after_conflict():
    toolkit = MagicMock()
    toolkit.get_ready_steps.side_effect = [
        {'state_version': 7, 'ready_steps': ['draft']},
        {'state_version': 8, 'ready_steps': ['review']},
    ]
    toolkit.advance_step.side_effect = WorkflowClientError(
        'STATE_VERSION_CONFLICT', 'stale',
    )
    with patch('lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit',
               return_value=toolkit), patch(
        'lazymind.chat.workflow.workflow_manager._client',
    ) as client_factory:
        client_factory.return_value.get_state.return_value = {
            'status': 'active', 'state_version': 7,
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer'},
            conversation_id='conversation-1',
        )

    result = _tool(contribution, 'advance_step')(['draft'])

    assert result['outcome'] == 'workflow_state_changed'
    assert result['ready_steps'] == ['review']
    assert toolkit.advance_step.call_count == 1


def test_model_frontier_omits_package_prompts_but_preserves_routing_and_approval():
    from lazymind.chat.workflow.workflow_manager import _compact_model_frontier
    projection = {'ready': ['review'], 'edges': [{'when': 'user requested images'}],
                  'nodes': {'review': {'requires_approval': True}}}
    state = {'graph': {'prompt': 'large package prompt' * 5000}, 'projection': projection,
             'state_version': 7, 'status': 'active'}
    payload = {'projection': projection, 'workflow_state': state,
               'ready_steps': ['review'], 'retryable_steps': ['draft'],
               'ready_step_details': [{'step_id': 'review', 'requires_approval': True}]}
    result = _compact_model_frontier(payload)
    assert 'graph' not in result['workflow_state']
    assert 'graph' in payload['workflow_state']
    assert result['projection'] == projection
    assert result['ready_step_details'] == payload['ready_step_details']
    assert result['retryable_steps'] == ['draft']
    frontier = _compact_model_frontier({'projection': state, 'ready_steps': ['review']})
    assert frontier['projection']['projection'] == projection
    assert 'graph' not in frontier['projection']


def test_adjusted_receipt_keeps_action_and_control_without_duplicate_projections():
    from copy import deepcopy
    from lazymind.chat.workflow.workflow_manager import _compact_model_frontier

    state = {'state_version': 12, 'status': 'active',
             'display': {'status': 'waiting', 'approval_step_id': 'review'},
             'adaptive_run': {'result': 'running', 'acceptance': 'unknown'},
             'projection': {'nodes': {'old': {'prompt': 'large' * 10000}}}}
    receipt = {'outcome': 'workflow_adjusted', 'status': 'active', 'state_version': 9,
               'workflow_state': state, 'projection': state['projection'],
               'ready_steps': ['review'], 'ready_step_details': [
                   {'step_id': 'review', 'mode': 'human', 'requires_approval': True}],
               'superseded_attempts': ['old-attempt'],
               'next_action': {'tool': 'advance_step_and_hand_off'},
               'command_id': 'command'}
    before = deepcopy(receipt)
    result = _compact_model_frontier(receipt)
    assert receipt == before
    assert result['outcome'] == 'workflow_adjusted'
    assert result['ready_steps'] == ['review']
    assert result['ready_step_details'] == receipt['ready_step_details']
    assert result['next_action'] == receipt['next_action']
    assert result['workflow_state']['state_version'] == 12
    assert result['workflow_state']['display'] == state['display']
    assert result['workflow_state']['adaptive_run'] == state['adaptive_run']
    assert result['superseded_attempts'] == ['old-attempt']
    assert result['command_id'] == 'command'
    assert len(str(result)) < 1500


@pytest.mark.parametrize('status,source,query,expected', [
    ('completed', None, '把结果表增加一列负责人', 'session-1'),
    ('active', None, '把结果表增加一列负责人', ''),
    ('stopped', None, '把结果表增加一列负责人', ''),
    ('failed', None, '把结果表增加一列负责人', ''),
    ('completed', 'driver', '继续处理', ''),
    ('completed', 'adaptive_answer', '继续处理', ''),
    ('completed', None, '', ''),
])
def test_new_revision_origin_uses_host_turn_start_boundary(status, source, query, expected):
    with patch('lazymind.chat.workflow.workflow_manager._client') as factory:
        factory.return_value.get_state.return_value = {'status': status, 'projection': {}}
        result = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'generic-report', 'synthetic_source': source},
            current_query=query,
        )
    assert result.agentic_config_patch['workflow_completed_user_turn'] == expected


@pytest.mark.parametrize('handoff', [False, True])
@pytest.mark.parametrize('bound_session', ['session-1', 'other-session'])
def test_completed_user_revision_is_one_shot_and_preserves_content(handoff, bound_session):
    from lazymind.chat.workflow import workflow_manager as workflows

    query = '把结果表增加一列负责人，其余内容不变'
    cfg = lazyllm.globals['agentic_config']
    cfg['workflow_completed_user_turn'] = bound_session
    frontier = {'state_version': 7, 'ready_steps': [], 'rewindable_steps': ['render']}
    receipt = {'accepted': True, 'status': 'completed', 'outcome': 'workflow_completed'}
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = frontier
    toolkit.advance_step.return_value = receipt
    with patch.object(workflows, '_client') as factory:
        client = factory.return_value
        client.get_ready_steps.return_value = frontier
        client.advance.return_value.result = receipt
        tool = (workflows._handoff_tool('session-1', user_input=query) if handoff else next(
            t for t in workflows._safe_session_tools(toolkit, 'session-1', user_input=query)
            if t.__name__ == 'advance_step'))
        origins = []
        for _ in range(2):
            tool('render' if handoff else ['render'], partial_indices={'pages': [3], 'notes': [3]})
            if handoff:
                command = client.advance.call_args.args[0]
                origins.append(command.retry_origin)
                assert command.steps[0].user_input == query
                assert command.steps[0].partial_indices == {'pages': [3], 'notes': [3]}
            else:
                origins.append(toolkit.advance_step.call_args.kwargs['retry_origin'])
                assert toolkit.advance_step.call_args.args[2][0].user_input == query
                assert toolkit.advance_step.call_args.args[2][0].partial_indices == {'pages': [3], 'notes': [3]}
    assert origins == (['user', 'automatic'] if bound_session == 'session-1' else ['automatic', 'automatic'])


@pytest.mark.parametrize('query', [
    '请重新执行步骤 outline',
    'Please re-run step outline',
    '把第一章缩短到 500 字',
])
@pytest.mark.parametrize('handoff', [False, True])
def test_rerun_turn_preserves_session_intent_for_downstream_steps(query, handoff):
    from lazymind.chat.workflow import workflow_manager as workflows

    lazyllm.globals['agentic_config'].update({
        'workflow_current_query': query,
        'query': query,
        'focused_tab': 'result',
    })
    frontier = {
        'session_id': 'session-1', 'state_version': 7,
        'ready_steps': ['write_document'], 'retryable_steps': [],
        'rewindable_steps': ['outline'],
    }
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = frontier
    toolkit.advance_step.return_value = {'status': 'active'}
    with patch.object(workflows, '_client') as client_factory:
        client = client_factory.return_value
        client.get_ready_steps.return_value = frontier
        client.advance.return_value.result = {'status': 'active'}
        if handoff:
            tool = workflows._handoff_tool('session-1')
        else:
            tool = next(tool for tool in workflows._safe_session_tools(toolkit, 'session-1')
                        if tool.__name__ == 'advance_step')
        for step_id in ['outline', 'write_document']:
            tool(step_id if handoff else [step_id])
            command = (client.advance.call_args.args[0].steps[0] if handoff
                       else toolkit.advance_step.call_args.args[2][0])
            is_rerun = query != '把第一章缩短到 500 字'
            assert command.user_input == ('' if is_rerun else query)
            assert 'result' in command.runtime_instruction
            if is_rerun:
                assert query not in command.runtime_instruction


def test_completed_actions_are_opt_in_and_domain_neutral():
    from lazymind.chat.workflow.completed_actions import load_completed_actions
    toolkit = MagicMock()
    assert load_completed_actions(toolkit, 'session-1', {}, register=lambda f: f) == []
    toolkit.list_artifacts.assert_not_called()
    toolkit.list_artifacts.return_value = {'artifacts': [
        {'slot': 'invoice', 'selected': True, 'validity': 'effective'},
    ]}
    policy = {'completed_actions': [{
        'name': 'correct_invoice', 'requires_slot': 'invoice',
        'description': 'Correct the selected invoice.', 'agent_type': 'invoice_edit',
        'title': 'Invoice edit', 'routing': 'Use correct_invoice to correct an invoice.',
        'session_params': ['source_session'], 'params': {'tools_only': True},
        'tools': ['inspect_invoice', 'publish_invoice'], 'output_slots': ['receipt'],
    }]}
    actions = load_completed_actions(toolkit, 'session-1', policy, register=lambda f: f)
    assert len(actions) == 1
    assert actions[0].tool.__name__ == 'correct_invoice'
    with patch('lazymind.chat.engine.tools.subagent_chat_tools.create_subagent') as create:
        actions[0].tool('Correct the billing address')
        assert create.call_args.kwargs['params']['source_session'] == 'session-1'
        assert create.call_args.kwargs['tools'] == ['inspect_invoice', 'publish_invoice']
    assert 'source_session' not in policy['completed_actions'][0]['params']
    rows = toolkit.list_artifacts.return_value['artifacts']
    rows.append(dict(rows[0]))
    assert load_completed_actions(toolkit, 'session-1', policy, register=lambda f: f) == []
    rows[0]['list_index'], rows[1]['list_index'] = 1, 3
    assert len(load_completed_actions(toolkit, 'session-1', policy, register=lambda f: f)) == 1


@pytest.mark.parametrize('content_type', ['text', 'file'])
def test_local_markdown_patch_preserves_other_sections_and_draft_version(content_type):
    from lazymind.chat.workflow.workflow_manager import _safe_session_tools
    toolkit = MagicMock()
    original = '## 第一节\n原内容\n\n## 第二节\n保持原样\n'
    toolkit.list_artifacts.return_value = {'artifacts': [
        {'artifact_id': 'outline-7', 'slot': 'deck_outline', 'revision': 7, 'content_type': content_type},
    ]}
    toolkit.read_artifact.return_value = {
        'revision': 7, 'draft_version': 3, 'content_type': content_type,
        'value': {'text': original, 'meta': {'title': 'Outline'}},
    }
    toolkit.patch_artifact.return_value = {'revision': 8}
    tool = next(tool for tool in _safe_session_tools(toolkit, 'session')
                if tool.__name__ == 'patch_artifact_text')
    tool('deck_outline', '## 第一节\n原内容', '## 1. 第一节\n新内容')
    toolkit.patch_artifact.assert_called_once_with(
        'outline-7', 7, {'text': original.replace('原内容', '新内容'), 'meta': {'title': 'Outline'}},
        content_type, '', base_draft_version=3,
    )
    toolkit.advance_step.assert_not_called()
    toolkit.patch_artifact.reset_mock()
    replacement = original.replace('原内容', '新内容').replace('## 第一节', '## 1.1. 第一节')
    tool('deck_outline', original, replacement)
    toolkit.patch_artifact.assert_called_once_with(
        'outline-7', 7, {'text': original.replace('原内容', '新内容'), 'meta': {'title': 'Outline'}},
        content_type, '', base_draft_version=3,
    )


@pytest.mark.parametrize('excerpt', ['', 'missing', 'repeat'])
def test_local_text_patch_rejects_non_unique_matches(excerpt):
    from lazymind.chat.workflow.workflow_manager import _safe_session_tools
    toolkit = MagicMock()
    toolkit.list_artifacts.return_value = {'artifacts': [
        {'artifact_id': 'brief-7', 'slot': 'brief', 'list_index': 8, 'revision': 7},
    ]}
    toolkit.read_artifact.return_value = {
        'revision': 7, 'content_type': 'text', 'value': {'text': 'repeat repeat'},
    }
    tool = next(tool for tool in _safe_session_tools(toolkit, 'session')
                if tool.__name__ == 'patch_artifact_text')
    with pytest.raises(ValueError):
        tool('brief[8]', excerpt, 'new')
    toolkit.patch_artifact.assert_not_called()


@pytest.mark.parametrize('selected', [False, True])
def test_trigger_routes_ppt_clarification_answers_to_analysis_context(selected):
    from pathlib import Path
    import yaml
    workflow_path = Path(__file__).parents[3] / 'workflows/ppt-workflow/workflow.yaml'
    runtime = yaml.safe_load(workflow_path.read_text(encoding='utf-8'))['runtime']
    # This fixture exposes an extra external topic input; declare it alongside
    # the package's real hidden paper/attachment inputs.
    runtime = {**runtime, 'trigger_inputs': [*runtime['trigger_inputs'], 'topic']}
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {'session_id': 'session-1', 'ready_steps': ['analyze_requirements']}
    with patch('lazymind.chat.workflow.workflow_manager._client') as factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.workflow_manager._import_text_binding') as importer:
        factory.return_value.get_workflow.return_value.result = {
            'runtime': runtime,
            'compiled_graph': {'material_types': {'topic': 'text'},
                               'material_producers': {'topic': {'kind': 'external'}}},
        }
        importer.return_value = {'resource_id': 'r1', 'revision': 1, 'content_hash': 'sha256:test'}
        factory.return_value.get_state.return_value = {'projection': {'ready': ['analyze_requirements']}}
        contribution = resolve_workflow_injection(
            None, current_query='制作13页中国新年PPT，面向小孩子，风格喜庆，不生成AI底图，直接输出原生 PPTX',
            allowed_workflow_refs=['builtin:ppt'] if selected else None,
            workflow_catalog=[{'workflow_ref': 'builtin:ppt', 'workflow_id': 'ppt', 'revision_id': 'r1'}],
            workflow_activations=[{'workflow_ref': 'builtin:ppt', 'workflow_id': 'ppt', 'revision_id': 'r1',
                                   'tool_name': 'trigger_ppt_workflow', 'runtime': runtime}],
        )
        with pytest.raises(WorkflowClientError) as error:
            _tool(contribution, 'trigger_ppt_workflow')(input_bindings={'undeclared': 'value'})
        assert error.value.code == 'WORKFLOW_INPUT_NOT_EXPOSED'
        result = _tool(contribution, 'trigger_ppt_workflow')(
            input_bindings={'topic': '中国新年', 'target_customer': '小孩子', 'visual_style': '喜庆',
                            'generate_background_images': 'disabled', 'presentation_output_format': 'native_pptx'},
            clarification_extractions={'slide_count': [{'value': '13', 'evidence': '制作13页中国新年PPT'}]},
        )
        assert result['session_id'] == 'session-1'
        importer.assert_called_once_with('topic', '中国新年')
        submitted = toolkit.prepare_workflow.call_args.kwargs
        assert submitted['input_bindings'] == {'topic': importer.return_value}
        assert submitted['clarification_values']['slide_count'] == '13'
        assert submitted['clarification_values']['presentation_output_format'] == 'native_pptx'
        assert submitted['clarification_values']['generate_background_images'] == 'disabled'
        assert '制作13页中国新年PPT' in submitted['request_context']
        assert '小孩子' in submitted['request_context']
        assert '喜庆' in submitted['request_context']


def test_parallel_workflow_triggers_keep_conversation_sessions_separate():
    from concurrent.futures import ThreadPoolExecutor
    barrier = threading.Barrier(2)

    def toolkit_for_conversation(*args, **kwargs):
        toolkit = MagicMock()
        session = 'session-' + kwargs['origin_ref']

        def prepare(*args, **kwargs):
            barrier.wait(timeout=5)
            return {'session_id': session, 'ready_steps': ['analyze']}

        toolkit.prepare_workflow.side_effect = prepare
        return toolkit

    def run(conversation):
        with lazyllm.new_session('isolation-test-' + conversation):
            lazyllm.globals['agentic_config'] = {'enable_workflow': True, 'conversation_id': conversation}
            contribution = resolve_workflow_injection(
                None, current_query=conversation, conversation_id=conversation,
                workflow_catalog=[{'workflow_ref': 'builtin:image', 'workflow_id': 'image', 'revision_id': 'r1'}],
                workflow_activations=[{'workflow_ref': 'builtin:image', 'workflow_id': 'image', 'revision_id': 'r1',
                                       'tool_name': 'trigger_image_workflow'}],
            )
            trigger = _tool(contribution, 'trigger_image_workflow')
            first = trigger()
            second = trigger()
            return first['session_id'], second['session_id'], lazyllm.globals['agentic_config']['conversation_id']

    with patch('lazymind.chat.workflow.workflow_manager._client') as factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', side_effect=toolkit_for_conversation,
    ):
        factory.return_value.get_workflow.return_value.result = {'compiled_graph': {
            'material_types': {}, 'material_producers': {},
        }}
        factory.return_value.get_state.side_effect = lambda session: {
            'session_id': session, 'projection': {'ready': ['analyze']},
        }
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(run, ['chat-a', 'chat-b']))
    assert results == [('session-chat-a', 'session-chat-a', 'chat-a'),
                       ('session-chat-b', 'session-chat-b', 'chat-b')]


@pytest.mark.parametrize('policy', [None, '', 'invalid', [], 42])
def test_startup_guidance_accepts_absent_or_invalid_policy(policy):
    from lazymind.chat.workflow.workflow_manager import _startup_clarification_guidance
    assert _startup_clarification_guidance(policy) == ''


@pytest.mark.parametrize('paper_count', [1, 2])
def test_direct_chat_papers_and_description_launch_without_library_handoff(tmp_path, paper_count):
    runtime = {
        'trigger_inputs': [],
        'clarification_fields': [{'id': 'academic_materials', 'question': '请上传论文', 'type': 'single',
                                  'choices': ['上传论文'], 'choice_policy': 'fixed',
                                  'attachment': {'accept': ['.pdf'], 'material_id': 'uploaded_materials',
                                                 'when_choice': '上传论文', 'max_files': -1}}],
    }
    files = []
    for index in range(paper_count):
        path = tmp_path / f'paper-{index}.pdf'
        path.write_text(f'paper {index}')
        files.append(str(path))
    lazyllm.globals['agentic_config'] = {
        'enable_workflow': True, 'files': files, 'history_files_per_turn': {'1': files},
    }
    toolkit = MagicMock()
    toolkit.prepare_workflow.return_value = {'session_id': 's', 'ready_steps': ['analyze_requirements']}
    request = '请把附件做成8页学生组会汇报，比较方法与实验局限'
    with patch('lazymind.chat.workflow.workflow_manager._client') as factory, patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ):
        client = factory.return_value
        client.transport.request.return_value.status_code = 404
        client.get_workflow.return_value.result = {
            'workflow_id': 'ppt-workflow', 'runtime': runtime,
            'compiled_graph': {'material_types': {}, 'material_producers': {}},
        }
        client.get_state.return_value = {'session_id': 's', 'projection': {'ready': ['analyze_requirements']}}
        contribution = resolve_workflow_injection(
            None, conversation_id='direct-upload-chat', current_query=request,
            workflow_catalog=[{'workflow_ref': 'builtin:ppt-workflow', 'workflow_id': 'ppt-workflow',
                               'runtime': runtime}],
            allowed_workflow_refs=['builtin:ppt-workflow'],
            workflow_activations=[{'workflow_ref': 'builtin:ppt-workflow', 'workflow_id': 'ppt-workflow',
                                   'tool_name': 'trigger_ppt_workflow'}],
        )
        assert contribution.runtime_policy['_host_satisfied_fields'] == ['academic_materials']
        question = {'id': 'academic_materials', 'text': '请上传论文', 'choices': ['上传论文']}
        other = {'id': 'slide_count', 'text': '多少页？'}
        assert enforce_startup_clarification_policy([question, other], contribution.runtime_policy) == [other]
        with pytest.raises(WorkflowClientError, match='advertised'):
            _tool(contribution, 'trigger_ppt_workflow')(input_bindings={'task_context': 'invented IDs'})
        result = _tool(contribution, 'trigger_ppt_workflow')()
        assert result['input_bindings'] == {}
        assert request in result['request_context']
        for index in range(paper_count):
            assert f'paper-{index}.pdf' in result['request_context']
        assert '"turn": 1' in result['request_context']
        client.transport.request.assert_not_called()


def test_paper_budget_ask_keeps_concrete_counts_and_merges_user_override():
    from lazymind.chat.workflow.workflow_manager import (
        enforce_startup_clarification_policy, _merge_startup_clarification_context,
    )
    runtime = _ppt_completed_action_policy()
    questions = [{
        'id': 'academic_page_budget', 'type': 'single',
        'text': '选了 3 篇论文，建议 9 页；你要求 5 页，是否调整？',
        'choices': ['采用建议的 9 页', '保留 5 页，压缩内容'],
    }]
    assert enforce_startup_clarification_policy(questions, runtime) == questions
    history = [
        {'role': 'user', 'content': '请把这三篇论文做成 5 页 PPT'},
        {'role': 'assistant', 'content': '', 'tool_calls': [{
            'id': 'budget-ask', 'type': 'function',
            'function': {'name': 'ask_user', 'arguments': json.dumps({'questions': questions}, ensure_ascii=False)},
        }]},
    ]
    merged = _merge_startup_clarification_context('保留 5 页，压缩内容', history, runtime)
    assert '三篇论文' in merged
    assert '保留 5 页，压缩内容' in merged


@pytest.fixture
def workflow_input_runtime():
    client, toolkit = MagicMock(), MagicMock()
    client.get_workflow.return_value.result = {
        'workflow_id': 'paper-writing', 'revision_id': 'pinned',
        'compiled_graph': {
            'material_types': {'paper_input': 'json'},
            'material_producers': {'paper_input': {'kind': 'external'}},
        },
    }
    client.get_state.return_value = {
        'session_id': 'session', 'state_version': 1,
        'projection': {'ready': ['write_document']},
    }
    toolkit.prepare_workflow.return_value = {'session_id': 'session'}
    toolkit.list_workflow_inputs.return_value = {'inputs': []}
    holder = {}
    resource = {'resource_id': 'resource', 'revision': 1, 'content_hash': 'sha256:materials'}
    with patch('lazymind.chat.workflow.workflow_manager._client', return_value=client), patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch('lazymind.chat.workflow.workflow_manager._import_text_binding', return_value=resource) as importer:
        trigger = _workflow_trigger_tools([{
            'workflow_id': 'paper-writing', 'workflow_ref': 'builtin:paper-writing',
            'revision_id': 'pinned', 'tool_name': 'trigger_paper_writing_workflow',
        }], {'builtin:paper-writing'}, 'Write from the attachment', 'conversation', holder)[0]
        yield trigger, toolkit, holder, importer, resource


@pytest.fixture
def paper_research_launch(tmp_path):
    filenames = ['previous.md', 'bert.md', 'roberta.md']
    paths = [tmp_path / name for name in filenames]
    for path in paths:
        path.write_text(path.stem)
    lazyllm.globals['agentic_config'].update({
        'files': [str(path) for path in paths],
        'current_turn_seq': 2,
        'history_files_per_turn': {'1': [str(paths[0])], '2': [str(path) for path in paths[1:]]},
    })
    client, toolkit = MagicMock(), MagicMock()
    client.get_workflow.return_value.result = {
        'workflow_id': 'paper-writing', 'revision_id': 'pinned',
        'compiled_graph': {
            'material_types': {'research_materials': 'file'},
            'material_producers': {'research_materials': {'kind': 'external'}},
            'material_cardinalities': {'research_materials': 'list'},
        },
    }
    toolkit.prepare_workflow.return_value = {'session_id': 'session'}
    client.get_state.return_value = {'session_id': 'session', 'projection': {'ready': ['literature_review']}}
    resources = {str(path): {'resource_id': path.stem, 'revision': 1, 'content_hash': f'sha256:{path.stem}'}
                 for path in paths}

    def trigger_for(request, holder=None):
        return _workflow_trigger_tools([{
            'workflow_id': 'paper-writing', 'workflow_ref': 'builtin:paper-writing',
            'revision_id': 'pinned', 'tool_name': 'trigger_paper_writing_workflow',
        }], {'builtin:paper-writing'}, request, 'conversation', holder if holder is not None else {})[0]

    with patch('lazymind.chat.workflow.workflow_manager._client', return_value=client), patch(
        'lazymind.chat.workflow.workflow_manager.HostWorkflowToolkit', return_value=toolkit,
    ), patch(
        'lazymind.chat.workflow.workflow_manager._import_attachment', side_effect=resources.__getitem__,
    ) as importer:
        yield trigger_for, toolkit, importer, resources


@pytest.mark.parametrize('request_text,bindings', [
    ('Compare roberta.md and bert.md.', {'research_materials': '["roberta.md", "bert.md"]'}),
    ('Compare the papers. research_materials=["roberta.md", "bert.md"]', {}),
    ('Compare the papers. research_materials=["roberta.md", "bert.md"]', {'research_materials': 'bert.md'}),
])
def test_paper_launch_keeps_order_of_current_research_files(paper_research_launch, tmp_path, request_text, bindings):
    trigger_for, toolkit, importer, resources = paper_research_launch
    result = trigger_for(request_text)(input_bindings=bindings)
    paths = [str(tmp_path / 'roberta.md'), str(tmp_path / 'bert.md')]
    assert [call.args[0] for call in importer.call_args_list] == paths
    expected = {'research_materials': [resources[path] for path in paths]}
    assert toolkit.prepare_workflow.call_args.kwargs['input_bindings'] == expected
    assert result['input_bindings'] == expected


def test_paper_launch_preserves_single_research_filename_binding(paper_research_launch, tmp_path):
    trigger_for, toolkit, importer, resources = paper_research_launch
    trigger_for('Write an outline using bert.md.')(input_bindings={'research_materials': 'bert.md'})
    path = str(tmp_path / 'bert.md')
    importer.assert_called_once_with(path)
    assert toolkit.prepare_workflow.call_args.kwargs['input_bindings'] == {'research_materials': resources[path]}


@pytest.mark.parametrize('names', [
    ['bert.md', 'previous.md'], ['bert.md', 'unknown.md'], ['bert.md', 'robert'],
    [], ['bert.md', 42], ['bert.md', ' bert.md '],
])
def test_paper_launch_rejects_invalid_research_list_before_import(paper_research_launch, names):
    trigger_for, toolkit, importer, _ = paper_research_launch
    encoded = json.dumps(names)
    trigger = trigger_for(f'Compare these papers. research_materials={encoded}')
    with pytest.raises(WorkflowClientError):
        trigger(input_bindings={'research_materials': encoded})
    importer.assert_not_called()
    toolkit.prepare_workflow.assert_not_called()


def test_paper_research_rebind_preserves_order_and_resumes_a_partial_recovery(paper_research_launch, tmp_path):
    trigger_for, toolkit, _, resources = paper_research_launch
    trigger = trigger_for('Use research_materials=["bert.md","roberta.md"]', {'session_id': 'session'})
    first = {'MaterialID': 'research_materials', 'ContentHash': 'sha256:bert',
             'CreatedByCommandID': 'paper-research:0'}
    second = {'MaterialID': 'research_materials', 'ContentHash': 'sha256:roberta',
              'CreatedByCommandID': 'paper-research:1'}
    toolkit.list_workflow_inputs.return_value = {'inputs': [first]}
    trigger()
    toolkit.bind_workflow_input.assert_called_once_with(
        'session', 'research_materials', resources[str(tmp_path / 'roberta.md')], command_id='paper-research:1',
    )
    toolkit.list_workflow_inputs.return_value = {'inputs': [first, second]}
    trigger()
    assert toolkit.bind_workflow_input.call_count == 1
    toolkit.list_workflow_inputs.return_value = {'inputs': [second, first]}
    with pytest.raises(WorkflowClientError, match='different content'):
        trigger()
    assert toolkit.bind_workflow_input.call_count == 1
    toolkit.prepare_workflow.assert_not_called()


def test_minimax_wire_schema_and_correction_preserve_input(workflow_input_runtime):
    trigger, toolkit, holder, importer, resource = workflow_input_runtime
    manager = ToolManager(tools=[trigger])
    captured = {}

    class Captured(Exception):
        pass

    def capture(self, data, **kwargs):
        captured.update(data)
        raise Captured()

    with patch.object(MinimaxChat, '_forward_with_retry', capture), pytest.raises(Captured):
        MinimaxChat(api_key='no-network', model='MiniMax-M3').forward(
            'Write the paper', tools=manager.tools_description,
        )
    schema = captured['tools'][0]['function']['parameters']
    assert set(schema['properties']) == {'input_bindings', 'request_context', 'clarification_extractions'}
    assert schema['additionalProperties'] is False
    bindings = {'paper_input': json.dumps({'topic': 'Synthetic', 'request': 'Write', 'charts': []})}
    _, failure = manager._validate_tool(trigger.__name__, {'inputBindings': bindings})
    assert failure is not None
    assert holder == {}
    toolkit.prepare_workflow.assert_not_called()
    arguments, failure = manager._validate_tool(trigger.__name__, {'input_bindings': bindings})
    assert failure is None
    trigger(**arguments)
    importer.assert_called_once_with('paper_input', bindings['paper_input'])
    assert toolkit.prepare_workflow.call_args.kwargs['input_bindings'] == {'paper_input': resource}


def test_paper_reference_explanation_does_not_change_runtime_binding(workflow_input_runtime):
    trigger, toolkit, holder, importer, resource = workflow_input_runtime
    source = '/uploads/materials.json'
    with patch('lazymind.document_tools.paper.analysis.attachments.workflow_input_bindings',
               return_value={'paper_input': source}):
        result = trigger({'paper_input': 'materials.json'})
    importer.assert_called_once_with('paper_input', source)
    assert toolkit.prepare_workflow.call_args.kwargs['input_bindings'] == {'paper_input': resource}
    described = result['input_bindings']['paper_input']
    assert described['binding_kind'] == 'conversation_attachment_reference'
    assert described['source_filename'] == 'materials.json'
    assert described['validation_status'] == 'pending_step_execution'
    assert 'binding_kind' not in resource


def test_existing_empty_session_accepts_inputs_and_repeated_input_is_idempotent(workflow_input_runtime):
    trigger, toolkit, holder, _, resource = workflow_input_runtime
    holder['session_id'] = 'session'
    bindings = {'paper_input': '{"topic":"Synthetic","request":"Write"}'}
    trigger(bindings)
    toolkit.prepare_workflow.assert_not_called()
    toolkit.bind_workflow_input.assert_called_once_with('session', 'paper_input', resource)
    # The public API currently serializes ORM binding fields using Go names.
    toolkit.list_workflow_inputs.return_value = {'inputs': [
        {'MaterialID': 'paper_input', 'ContentHash': resource['content_hash']},
    ]}
    trigger(bindings)
    assert toolkit.bind_workflow_input.call_count == 1
    toolkit.list_workflow_inputs.return_value['inputs'][0]['ContentHash'] = 'sha256:other'
    with pytest.raises(WorkflowClientError, match='different content'):
        trigger(bindings)
    assert toolkit.bind_workflow_input.call_count == 1


def test_later_chat_turn_can_supply_inputs_to_pinned_session(workflow_input_runtime):
    from lazymind.chat.workflow.workflow_manager import resolve_workflow_injection
    _, toolkit, _, importer, resource = workflow_input_runtime
    contribution = resolve_workflow_injection(
        {'session_id': 'session', 'workflow_id': 'paper-writing', 'revision_id': 'pinned'},
        conversation_id='conversation', current_query='Retry from the attachment',
    )
    repair = next(tool for tool in contribution.tools if getattr(tool, '__name__', '') == 'supply_workflow_inputs')
    repair({'paper_input': '{"topic":"Synthetic","request":"Write"}'})
    toolkit.bind_workflow_input.assert_called_once_with('session', 'paper_input', resource)
    toolkit.prepare_workflow.assert_not_called()


@pytest.mark.parametrize('outcome', ['workflow_approval_required', 'workflow_input_required'])
def test_workflow_waiting_notice_is_visible_in_the_rendered_preview(outcome):
    import re
    from lazymind.chat.service.component.tool_rendering import _tool_result_frame_text

    notice = 'Review the current stage before continuing.'
    frame = _tool_result_frame_text({
        'id': 'workflow-notice', 'name': 'trigger_writer_workflow',
        'result': {'ok': True, 'value': {'outcome': outcome, 'user_notice': notice}},
    }, 'en')
    preview = re.search(r'<trp id="workflow-notice">(.*?)</trp>', frame, re.S).group(1)
    assert notice in preview


@pytest.mark.parametrize('status', ['paused', 'running', 'waiting', 'failed'])
def test_rerun_recovery_is_only_exposed_on_turn_start_pause(status):
    with patch('lazymind.chat.workflow.workflow_manager._client') as client_factory:
        client_factory.return_value.get_state.return_value = {
            'session_id': 'session-1', 'state_version': 7, 'display': {'status': status},
            'projection': {'rewindable': ['analysis'], 'retryable': ['draft']},
        }
        contribution = resolve_workflow_injection(
            {'session_id': 'session-1', 'workflow_id': 'writer-workflow'}, current_query='重跑分析步骤',
        )
        assert ('resume_and_rerun_step' in _tool_names(contribution)) == (status == 'paused')
        if status == 'paused':
            # The real ToolManager must be able to expose the new function schema.
            manager = ToolManager([_tool(contribution, 'resume_and_rerun_step')])
            assert set(manager._tool_call['resume_and_rerun_step'].args) == {'step_id', 'request_quote', 'handoff'}
