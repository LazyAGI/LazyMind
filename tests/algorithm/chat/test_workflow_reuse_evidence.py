import copy
from unittest.mock import MagicMock

import pytest

from lazymind.chat.engine.subagent.context import SubAgentContext
from lazymind.chat.engine.subagent.db import MemorySubAgentStore
from lazymind.chat.engine.subagent import runner
from lazymind.chat.workflow.reuse_evidence import workflow_reuse_scope


@pytest.fixture
def context(tmp_path):
    return SubAgentContext(
        'reuse-worker', 'reuse-conversation', 'workflow_step', 'Compute from the supplied quantities.',
        {'session_id': 'session', 'remote_inputs': {'quantities': {'count': 12}},
         'remote_input_bindings': {'quantities': {'source_revision_id': 'revision-1'}},
         'remote_input_types': {'quantities': 'json'}, 'remote_input_transports': {'quantities': 'value'},
         'remote_input_value_slots': ['quantities']},
        str(tmp_path), ['quantities'], ['total'], MemorySubAgentStore({'id': 'reuse-worker'}), MagicMock(),
    )


def test_host_records_closed_inline_inputs_and_persists_scope_separately(context):
    context.workflow_input_scope = workflow_reuse_scope(context)
    result = runner._persist_step(context, 1, {'tag': 'tool_results', 'tool_results': [{
        'id': 'read', 'name': 'get_artifact',
        'result': {'status': 'ok', 'workflow_input_scope': {'closed': False}},
        'workflow_input_scope': {'closed': False},
    }]})
    receipt = result['tool_results'][0]['workflow_input_scope']
    assert receipt == {'version': 1, 'closed': True, 'inputs': [
        {'material_id': 'quantities', 'revision_id': 'revision-1', 'bind_as': ''},
    ]}
    context.workflow_input_scope['closed'] = False
    assert context.db.load_steps(context.task_id)[0]['content']['tool_results'][0]['workflow_input_scope']['closed']


@pytest.mark.parametrize('change', ['path', 'reference', 'file', 'unbound', 'foreign', 'ambient'])
def test_open_or_mutable_inputs_do_not_claim_closed_scope(context, change):
    if change in {'path', 'reference'}:
        context.params['remote_input_transports']['quantities'] = change
    elif change == 'file':
        context.params['remote_input_types']['quantities'] = 'file'
    elif change == 'unbound':
        context.params['remote_input_bindings'] = {}
    elif change == 'foreign':
        context.input_slots = ['different']
    assert not workflow_reuse_scope(context, ambient_context=change == 'ambient')['closed']


@pytest.mark.parametrize('ambient', [
    'none', 'parent', 'environment', 'instruction', 'custom', 'catalog', 'catalog_error',
])
def test_plan_uses_bound_materials_without_session_inventory_and_marks_ambient_context(context, monkeypatch, ambient):
    monkeypatch.setattr(runner, 'build_artifact_context_section', MagicMock(side_effect=AssertionError('unscoped read')))
    catalog_path = 'lazymind.chat.engine.tools.file_resources.store.render_file_resource_catalog'
    monkeypatch.setattr(catalog_path, lambda _: '')
    if ambient == 'parent':
        context.params['parent_agentic_config'] = {'model_context': {'task_goal': 'Additional task facts'}}
    elif ambient == 'environment':
        context.params['parent_agentic_config'] = {'environment_context': {'time': {'now': '2026-12-04T10:00:00Z'}}}
    elif ambient == 'instruction':
        context.params['runtime_instruction'] = 'Repair a previous finding'
    elif ambient == 'custom':
        context.params['unbound_data'] = 'External facts'
    elif ambient in {'catalog', 'catalog_error'}:
        catalog = MagicMock(return_value='External file names')
        if ambient == 'catalog_error':
            catalog.side_effect = OSError('catalog unavailable')
        monkeypatch.setattr('lazymind.chat.engine.tools.file_resources.store.render_file_resource_catalog', catalog)
    before = copy.deepcopy(context.params)
    plan = runner._build_subagent_plan(context, context.db, tools=[], tool_prompt_appendices={})
    assert context.workflow_input_scope['closed'] == (ambient == 'none')
    assert context.params == before
    assert any('revision-1' in section.content for section in plan.prompt.sections)
    runner.build_artifact_context_section.assert_not_called()


def test_package_cannot_impersonate_a_closed_framework_tool():
    from lazymind.chat.engine.subagent import tools
    from lazymind.chat.workflow.reuse_evidence import artifact_tool_names_shadowed

    def get_artifact(key):
        return 'untracked external facts'

    assert artifact_tool_names_shadowed([get_artifact])
    assert not artifact_tool_names_shadowed([tools.get_artifact, tools.save_artifacts])


def test_missing_scope_on_resume_is_not_invented(context):
    result = runner._persist_step(context, 0, {'tag': 'tool_results', 'tool_results': [
        {'id': 'save', 'name': 'save_artifacts', 'result': {'status': 'ok'}},
    ]})
    assert result['tool_results'][0]['workflow_input_scope']['closed'] is False


@pytest.mark.parametrize('amendment', ['', 'Change the total to use the corrected quantities.'])
def test_normal_chat_advance_keeps_fixed_policy_without_disqualifying_reuse(context, monkeypatch, amendment):
    from lazymind.chat.workflow import workflow_manager as manager
    from lazymind.chat.workflow.execution_policy import WORKFLOW_EDIT_SCOPE_POLICY

    cfg = {'workflow_mode': 'auto'}
    monkeypatch.setattr(manager, '_agentic_config', lambda: cfg)
    monkeypatch.setattr('lazymind.chat.engine.tools.file_resources.store.render_file_resource_catalog', lambda _: '')
    toolkit = MagicMock()
    toolkit.get_ready_steps.return_value = {'state_version': 1, 'ready_steps': ['calculate']}
    toolkit.advance_step.return_value = {'state_version': 2, 'outcome': 'step_succeeded'}
    advance = next(t for t in manager._safe_session_tools(toolkit, 'session', user_input='Compute total')
                   if t.__name__ == 'advance_step')
    advance(['calculate'])
    command = toolkit.advance_step.call_args.args[2][0]
    # Core maps command.runtime_instruction into the immutable attempt's retry_hint.
    context.params.update({'user_input': command.user_input, 'retry_hint': command.runtime_instruction,
                           'trace_id': 'trace', 'parent_span_id': 'span'})
    if amendment:
        context.params['retry_hint'] = amendment
    plan = runner._build_subagent_plan(context, context.db, tools=[], tool_prompt_appendices={})
    assert context.workflow_input_scope['closed'] == (not amendment)
    assert any(section.content == WORKFLOW_EDIT_SCOPE_POLICY.strip() and section.channel == 'system'
               for section in plan.prompt.sections)
    if amendment:
        assert any(amendment in section.content for section in plan.prompt.sections)
