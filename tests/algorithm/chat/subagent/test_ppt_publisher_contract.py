from __future__ import annotations

from lazymind.chat.engine.subagent.context import SubAgentContext
from lazymind.chat.engine.subagent.runner import _build_subagent_tools, _publisher_owns_outputs


def _ctx(*, workflow_id: str, output_slots: list[str]) -> SubAgentContext:
    return SubAgentContext(
        task_id='task-1',
        conversation_id='conversation-1',
        agent_type='workflow_step',
        objective='生成 PPT 页面',
        params={
            'workflow_id': workflow_id,
            'workflow_runtime': {
                'publisher_owned_slots': ['slide_outline', 'preview_html', 'preview_notes'],
            },
        },
        workspace_path='',
        input_slots=[],
        output_slots=output_slots,
        db=None,
        emit=lambda _event: None,
    )


def _tool_names(tools: list[object]) -> set[str]:
    return {str(getattr(tool, '__name__', '')) for tool in tools}


def test_ppt_publisher_outputs_disable_generic_artifact_writes() -> None:
    ctx = _ctx(workflow_id='builtin:ppt-workflow', output_slots=['preview_html', 'preview_notes'])

    assert _publisher_owns_outputs(ctx)
    tools = _build_subagent_tools([], include_artifact_writes=False)
    names = _tool_names(tools)
    assert 'save_artifacts' not in names
    assert 'patch_artifact' not in names
    assert 'discard_draft' not in names
    assert 'get_artifact' in names


def test_non_ppt_step_keeps_generic_artifact_write_contract() -> None:
    ctx = _ctx(workflow_id='report-workflow', output_slots=['report'])
    ctx.params['workflow_runtime'] = {}

    assert not _publisher_owns_outputs(ctx)
    tools = _build_subagent_tools([], include_artifact_writes=True)
    assert 'save_artifacts' in _tool_names(tools)


def test_publisher_owned_edit_uses_editor_contract_without_separate_publish_tool(tmp_path):
    from lazymind.chat.engine.subagent import runner as runner_mod

    def edit_document(text: str):
        """Edit existing content and automatically publish the complete document.

        Args:
            text (str): Corrected text.
        """
        return {'published': True}

    ctx = SubAgentContext(
        task_id='local-edit', conversation_id='conversation', agent_type='workflow_step',
        objective='Correct the number and preserve unaffected content.',
        params={'tools_only': True, 'workflow_runtime': {'publisher_owned_slots': ['document']}},
        workspace_path=str(tmp_path), input_slots=[], output_slots=['document'], db=None,
        emit=lambda _event: None,
    )
    tools = runner_mod._build_subagent_tools([edit_document], tools_only=True, include_artifact_writes=False)
    plan = runner_mod._build_subagent_plan(ctx, None, tools=tools, tool_prompt_appendices={})
    assert plan.tools == [edit_document]
    assert plan.execution_options.preload_all_tools
    contract = next(s.content for s in plan.prompt.sections if s.section_id == 'subagent_output_contract')
    assert 'such an editor is also a publisher' in contract
    assert 'Complete every required output' in contract
    assert 'Exact save_artifacts call shape' not in contract
