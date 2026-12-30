"""Host-owned SubAgent extensions; the runner consumes only this generic contract."""
from dataclasses import dataclass, field
from typing import Any, Callable


@dataclass(frozen=True)
class RuntimeExtension:
    tools: Callable[[], list[Any]] | None = None
    output_instruction: str = ''
    publisher_owned_outputs: bool = False
    inherit_skills: bool = True
    include_reasoning: bool = True
    release_context_slots: bool = False
    tool_failure_limits: dict[str, int] = field(default_factory=dict)
    tool_call_limits: dict[str, int] = field(default_factory=dict)
    disabled_tools: tuple[str, ...] = ()
    on_tool_results: Callable[[dict, dict], None] | None = None
    # This hook also receives saved tool steps when an attempt resumes.
    on_tool_step: Callable[[dict, dict], None] | None = None
    completion_failure: Callable[[dict], tuple[str, str] | None] | None = None


def resolve_runtime_extension(agent_type: str = '', params: dict | None = None) -> RuntimeExtension:
    # Resolve only host-owned implementations, never import paths from task input.
    # Preserve selection for persisted tasks carrying the original session binding.
    params = params or {}
    if agent_type == 'pptx_edit' or params.get('_pptx_edit_session_id'):
        from .pptx_edit import runtime_extension
        return runtime_extension()
    if agent_type == 'ppt_html_color_edit':
        from .ppt_html_edit import runtime_extension
        return runtime_extension()
    if agent_type == 'workflow_step':
        if params.get('step_id') == 'peer_review' and (
            params.get('workflow_id') == 'paper-writing' or params.get('workflow_ref') == 'builtin:paper-writing'
        ):
            return RuntimeExtension(release_context_slots=True)
        from lazymind.chat.workflow import ppt_runtime
        if ppt_runtime.is_ppt_workflow(params):
            return ppt_runtime.runtime_extension(params)
    return RuntimeExtension()
