"""LazyMind Chat adapter for the public Workflow runtime.

This module deliberately owns no Workflow definition loading, graph policy,
transition state, input binding, or Artifact persistence.  It only turns the
public Workflow SDK into ChatAgent tools and applies LazyMind's handoff rule.
"""
from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import re
from base64 import b64decode
from dataclasses import dataclass
from typing import Any, Callable, Dict, List, Literal, Optional, Union
from urllib.parse import urlsplit

import httpx
import lazyllm
from lazyllm.tools import fc_register
from lazyllm.tools.agent.tool_runtime import HostFileAccess, _get_tool_runtime_metadata

from lazymind.chat.engine.agent_runtime.summary_range import is_runtime_summary_message
from lazymind.chat.workflow.phase_metrics import workflow_phase
from lazymind.chat.workflow.completed_actions import load_completed_actions
from lazymind.chat.workflow.input_consistency import AUTHORING_CONSISTENCY
from lazymind.chat.workflow.execution_policy import WORKFLOW_EDIT_SCOPE_POLICY as _WORKFLOW_EDIT_SCOPE_POLICY
from lazymind.chat.workflow.input_checkpoint import (
    InputCheckpoint, CHECKPOINT_GUIDANCE, AUTO_CHECKPOINT_GUIDANCE,
)
from lazymind.chat.engine.tools.intent_writer import enable_workflow_intent_scopes
from lazymind.chat.engine.tools.artifact_output import artifact_output
from lazymind.workflow_sdk import AdvanceRequest, StepCommand, WorkflowClient, WorkflowClientError
from lazymind.workflow_sdk.input_bindings import normalize_input_reference
from lazymind.workflow_toolkit import (
    AgentWorkflowToolProjection, HostWorkflowToolkit, StepCommandInput,
    workflow_package_input_types,
)

LOG = logging.getLogger(__name__)


_WORKFLOW_CREATION_GUIDANCE = """
## Workflow reuse and creation [AUTHORITATIVE]
Workflow execution is enabled. First compare the user's complete goal with the available catalog.
If an existing workflow can satisfy the request, call its trigger and reuse it; do not create a duplicate.
Otherwise, automatically build a workflow when the task requires coordinated dependent stages,
has a useful reusable procedure, OR the user explicitly asks to create a workflow. Handle simple
one-off requests directly. Judge meaning and requirements, not keywords or request length.
If a catalog workflow is similar but insufficient, use read_workflow_reference to inspect its
exact package and adapt its useful structure. Preserve required capabilities; do not trigger an
unsuitable workflow or claim a reference was read without calling the tool.
Use workflow_authoring to create_workflow_draft with complete reusable files. Use the saved receipt's
diagnostics; call get_workflow_diagnostics only when diagnostics were not returned or failed.
Correct related files together with update_workflow_draft_files and inspect its single diagnostic result.
Then start_workflow_draft to save and
execute an unpublished initial v0.1 in this conversation. Continue its returned ready_steps using
advance_step (or advance_step_and_hand_off for required result approval) in the same turn until
terminal, missing input, user boundary, or failure. The Host owns all session/concurrency fields.
Never publish automatically: the user can edit and publish the initial version through the control
panel's Versions entry even with dynamic optimization off. Call publish_workflow only for an explicit
request to publish. If the user requests only workflow creation without execution, respect that
boundary and save the initial version without advancing a step.
Keep request-specific facts in request_context or input bindings, not reusable instructions.
Use the user's request and existing conversation to define scope, stages, typed inputs/outputs,
acceptance criteria and useful UI tabs. Clarify only essential information that is still missing.
Author workflow.yaml, scenario/state.yml and scenario/scenario.md. For example:
workflow.yaml:
  id: request-workflow
  name: Descriptive task name
  description: Describe the reusable procedure
  when_to_use: Describe the scope and matching tasks
  version: '0.1'
  slots: [{id: analysis, type: text}, {id: result, type: text}]
  steps: [{id: analyze, label: Analyze}, {id: deliver, label: Deliver}]
  ui:
    tabs:
      - {id: analysis, step_id: analyze, label: Analysis, slots: [{id: analysis}]}
      - {id: result, step_id: deliver, label: Result, slots: [{id: result}]}
scenario/state.yml:
  transitions:
    __start__: [{to: analyze}]
    analyze: [{to: deliver}]
    deliver: [{to: __end__}]
  steps:
    analyze: {mode: auto, prompt: 'Analyze the user requirements and grounded sources.', outputs: [analysis]}
    deliver:
      mode: auto
      prompt: Produce and verify the requested deliverable.
      inputs: [{material: analysis, required: true}]
      outputs: [result]
scenario/scenario.md: Explain the procedure, each stage, inputs, outputs and completion criteria.
Replace this example with the actual task, rather than using generic stages for every request.
Use only supported capabilities and tools. Do not invent executable scripts or tool names.
""" + AUTHORING_CONSISTENCY


_WORKFLOW_CHAT_RESPONSIBILITIES = (
    'For a task that matches a Workflow, main Chat owns requirement analysis and launch: '
    'understand the goal, scope, constraints and delivery format from the user request, '
    'prior answers and attachment/source references already provided. Clarify only missing '
    'startup requirements, preserve the complete request and bind supplied resources, then '
    'call the matching trigger promptly. Do not perform the Workflow work as launch preparation. '
    'Document body reads (doc read), knowledge-base or web searches, source inventories, '
    'local file discovery, evidence comparison, contribution ranking, detailed content analysis '
    'and generation belong inside the owning Workflow steps. For example, selecting the four '
    'largest contributions is a collection-step instruction, not a prerequisite to launching. '
    'Pass source names and selection criteria through even if their contents have not been read. '
    'Once started, main Chat coordinates the returned ready_steps, relays progress and required '
    'questions, and handles user feedback through Workflow controls; it does not execute those '
    'steps with generic Chat tools or a separate generic SubAgent. Read Workflow state/artifacts '
    'only as needed to explain progress or route feedback. Declared scoped completed-output '
    'actions remain available. This boundary applies to Workflow tasks; ordinary questions '
    'and requests outside a matching Workflow keep their normal Chat behavior.\n'
)


async def resolve_workflow_injection_async(*args, **kwargs):
    """Keep synchronous SDK I/O off the Chat ASGI event loop.

    Core artifact projections may call back into Chat document inspection.
    Blocking this loop while waiting for Core deadlocks those callbacks.
    to_thread copies ContextVars, including LazyLLM's user/session scope.
    """
    return await asyncio.to_thread(resolve_workflow_injection, *args, **kwargs)


def _serial_advance_enabled() -> bool:
    from lazymind.config import config
    return config['workflow_serial_advance_enabled']


_SERIAL_WORKFLOW_EXECUTION_POLICY = (
    'Workflow SubAgent execution is strictly serial. Never issue more than one Workflow '
    'execution tool call in the same assistant tool-call batch, and never call Workflow '
    'execution tools in parallel. Pass exactly one step_id in each '
    'advance_step(step_ids=[...]) call even when Runtime returns multiple ready_steps. '
    'Wait for that call to return a terminal result, then use its refreshed frontier before '
    'starting the next Workflow SubAgent. When advance_ready_steps is available and the user '
    'authorized completing a serial scope, prefer one advance_ready_steps call listing the exact '
    'authorized step IDs. This tool still runs strictly one step at a time through existing Core '
    'checks; it returns at any control boundary. Never use it to bypass a requested stop or approval. '
)

_WORKFLOW_RESPONSE_GUIDANCE = (
    'Workflow user-facing responses:\n'
    'At step start, briefly state the goal and scope. After execution, lead with the actual '
    'outcome and key findings, identifying relevant artifacts without reproducing their full contents. '
    'At existing approval checkpoints, present the proposal, important choices and their rationale, '
    'and the specific items requiring confirmation. '
    'At final delivery, summarize the overall outcome, main conclusions or highlights, deliverables, '
    'and material limitations or unfinished work. The user should understand the main result without '
    'opening the artifacts.\n\n'
    'Adapt detail to the task: keep routine progress brief, but provide enough substance to understand '
    'analytical results, review proposals, and use deliverables. Avoid bare "completed/saved" notices, '
    'repetitive status updates, internal logs, and raw parameters. Describe only confirmed results '
    'and use only available artifact links.\n\n'
    'These instructions govern presentation only. Preserve existing execution, artifact-saving, '
    'and approval rules; do not add model or tool calls solely to compose these messages.\n'
)

_USER_BOUNDARY_HANDOFF_POLICY = (
    'When the user explicitly asks to stop after a particular step or to show its result before '
    'continuing, execute that last requested target with advance_step_and_hand_off, including '
    'retryable and rewindable targets. This explicit boundary takes precedence over default '
    'approval settings. For earlier steps of a requested multi-step path, use advance_step and '
    'continue serially; do not hand off early. The Host publishes the result and owns the checkpoint. '
    'Do not reread successfully published artifacts merely to confirm or summarize completion. '
    'If the user explicitly requests analysis or explanation of the result in Chat, use advance_step '
    'and provide that requested response instead of handing off. '
)


@dataclass
class WorkflowAgentContribution:
    tools: List[Any]
    stop_tools: List[str]
    agentic_config_patch: Dict[str, Any]
    runtime_context: str
    runtime_policy: Optional[Dict[str, Any]] = None
    # Trusted host extensions may explicitly adopt a server-created successor.
    # This callback is never exposed as a model tool.
    bind_successor: Optional[Callable[[Dict[str, Any]], None]] = None
    pending_ask: Optional[Dict[str, Any]] = None
    # Only Core-admitted, exact lifecycle controls can use this host path.
    continuation_tools: Optional[List[Any]] = None

    @property
    def required_tool_names(self) -> tuple[str, ...]:
        """Keep execution capabilities preloaded, including temporarily hidden ones."""
        def names(tools):
            for tool in tools:
                if isinstance(tool, dict):
                    if not tool.get('lazy', True):
                        yield from names(tool.get('tools', []))
                else:
                    yield tool.__name__
        return tuple(names(self.tools))


@dataclass(frozen=True)
class WorkflowDiscoveryContext:
    activations: List[Dict[str, Any]]
    prompt: str


def _agentic_config() -> Dict[str, Any]:
    return lazyllm.globals.get('agentic_config', {}) or {}


def _step_request_input(bound_input: Optional[str], session_id: str, request_quote: str = '') -> str:
    from lazymind.chat.service.component.history import is_workflow_rewind_action

    cfg = _agentic_config()
    # Host continuation messages address the main controller, not the step.
    # Core keeps the launch intent and the admitted revision's step instructions;
    # forwarding controller guidance as a user edit makes package-only workers
    # demand unavailable state/version inspection tools before doing their work.
    if session_id and cfg.get('workflow_control_input_session_id') == session_id:
        return ''
    current_input = str(
        bound_input if bound_input is not None else cfg.get('workflow_current_query') or cfg.get('query') or ''
    ).strip()
    if request_quote:
        if not request_quote.strip() or request_quote not in current_input:
            raise WorkflowClientError('INVALID_RERUN_REQUEST', 'Quote the rerun instruction from this turn.')
        # The tool selects the step; its control clause is not a new content brief.
        # Keep any accompanying content amendments for this and downstream steps.
        cfg['workflow_recovery_input'] = {
            'session_id': session_id, 'query': current_input,
            'content': current_input.replace(request_quote, '', 1).strip(' \t\r\n,，;；.。'),
        }
        lazyllm.globals['agentic_config'] = cfg
    recovery = cfg.get('workflow_recovery_input') or {}
    if recovery.get('session_id') == session_id and recovery.get('query') == current_input:
        return recovery['content']
    if is_workflow_rewind_action(current_input, {'session_id': session_id}):
        return ''
    return current_input


def _client() -> WorkflowClient:
    from lazymind.config import config
    cfg = _agentic_config()
    return WorkflowClient(
        str(config['core_api_url']).rstrip('/'),
        str(cfg.get('user_id') or ''),
        host='lazymind',
        transport=httpx,
        trace_context=lazyllm.get_trace_context,
        enable_tool_retrieval=bool(cfg.get('enable_tool_retrieval')),
        trigger_history_id=str((cfg.get('_workspace_execution') or {}).get('history_id') or ''),
    )


def _result_text(value: Any) -> str:
    if hasattr(value, 'result'):
        value = value.result
    return json.dumps(value, ensure_ascii=False, default=str)


def _workflow_definition(workflow_id: str, revision_id: str = '') -> Dict[str, Any]:
    try:
        return _client().get_workflow(workflow_id, revision_id).result
    except WorkflowClientError:
        LOG.exception('public Workflow definition read failed id=%s', workflow_id)
        return {}


def _step_ids(workflow_id: str, revision_id: str = '') -> List[str]:
    package = _workflow_definition(workflow_id, revision_id)
    graph = package.get('compiled_graph') if isinstance(package.get('compiled_graph'), dict) else {}
    nodes = graph.get('nodes') if isinstance(graph.get('nodes'), dict) else {}
    return list(nodes)


def _state(session_id: str) -> Dict[str, Any]:
    try:
        return _client().get_state(session_id)
    except WorkflowClientError as exc:
        return {'error': {'code': exc.code, 'message': exc.message}}


def _declared_workflow_callback(value: Any) -> bool:
    if type(value) in {str, type(None)}:
        return True
    metadata = _get_tool_runtime_metadata(value) if callable(value) else None
    return metadata is not None and metadata.host_file_access is HostFileAccess.NONE


def _trusted_workflow_toolkit(toolkit: Any) -> bool:
    # This factory accepts only the host SDK binding it constructs. An injected
    # client or instance method override must carry its own boundary elsewhere.
    return (
        type(toolkit) is HostWorkflowToolkit
        and set(vars(toolkit)) == {'_client_factory', '_origin_ref', '_allowed_workflow_ids'}
        and toolkit._client_factory is _client
        and type(toolkit._origin_ref) is str
        and type(toolkit._allowed_workflow_ids) is frozenset
        and all(type(value) is str for value in toolkit._allowed_workflow_ids)
    )


def _register_host_file(capability: str):
    if capability == HostFileAccess.UNDECLARED.value:
        return lambda function: function
    return fc_register(host_file=capability)


def _handoff_tool(
    session: Union[str, Callable[[], str]],
    user_input: Optional[Union[str, Callable[[], str]]] = None,
    checkpoint: Optional[InputCheckpoint] = None,
) -> Any:
    capability = ('NONE' if all(_declared_workflow_callback(value)
                                for value in (session, user_input)) else 'UNDECLARED')

    @_register_host_file(capability)
    def advance_step_and_hand_off(step_id: str, request_quote: str = '',
                                  partial_indices: Optional[Dict[str, List[int]]] = None) -> Union[str, Dict[str, Any]]:
        """Execute one Ready Workflow step, then hand off for result approval.

        For an explicit rerun request, quote only its control clause in request_quote,
        excluding content amendments. Leave it empty for ordinary forward execution.
        For a local edit to list outputs of a succeeded step, read list_artifacts first.
        Pass partial_indices mapping every existing output slot to exact list_index values
        to replace (empty list preserves that entire slot). Unlisted/unknown indices are
        rejected. Untargeted items are carried forward unchanged by Runtime; use a full
        rerun when inputs changed or the request changes the whole collection.
        """
        selected_session_id = session() if callable(session) else session
        selected_session_id = str(selected_session_id or '').strip()
        if not selected_session_id:
            raise WorkflowClientError(
                'WORKFLOW_SESSION_NOT_INITIALIZED',
                'Call the selected trigger Workflow tool before using Session tools.',
            )
        client = _client()
        state_refreshed = False
        for attempt in range(2):
            frontier = client.get_ready_steps(selected_session_id)
            paused = _paused_workflow_result(frontier)
            if paused:
                return paused
            pending = _adaptive_input_required_result(frontier)
            if pending:
                return pending
            if checkpoint and attempt == 0:
                waiting = checkpoint.guard(selected_session_id, [step_id])
                if waiting:
                    return _result_text(waiting)
            allowed = set(frontier.get('ready_steps') or [])
            allowed.update(frontier.get('retryable_steps') or [])
            rewindable = set(frontier.get('rewindable_steps') or [])
            allowed.update(rewindable)
            allowed.update(frontier.get('continue_steps') or [])
            if step_id not in allowed:
                if state_refreshed:
                    return _result_text(_state_changed_result(frontier, [step_id]))
                raise WorkflowClientError(
                    'WORKFLOW_TARGET_NOT_PROJECTED',
                    'Handoff target is not currently actionable.',
                    details={'step_id': step_id, 'allowed': sorted(allowed)},
                )
            try:
                cfg = _agentic_config()
                focus_hints = []
                focused_tab = str(cfg.get('focused_tab') or '').strip()
                focused_sort_order = cfg.get('focused_sort_order')
                if focused_tab:
                    focus_hints.append(f'User is currently viewing Workflow tab {focused_tab!r}.')
                if focused_sort_order not in (None, ''):
                    focus_hints.append(
                        f'User is currently focused on artifact sort order {focused_sort_order}.'
                    )
                bound_user_input = user_input() if callable(user_input) else user_input
                current_user_input = _step_request_input(
                    bound_user_input, selected_session_id, request_quote,
                )
                if step_id in (frontier.get('retryable_steps') or []):
                    pending = _input_required_result(client.get_state(
                        selected_session_id), [step_id], current_user_input)
                    if pending:
                        return pending
                user_revision = (cfg.get('workflow_completed_user_turn') == selected_session_id
                                 and step_id in rewindable)
                response = client.advance(AdvanceRequest(
                    session_id=selected_session_id,
                    expected_state_version=int(frontier.get('state_version') or 0),
                    steps=[StepCommand(
                        step_id=step_id,
                        user_input=current_user_input,
                        runtime_instruction=' '.join(focus_hints),
                        partial_indices=partial_indices or {},
                    )],
                    handoff=True,
                    workflow_mode=(
                        'auto' if cfg.get('workflow_mode') == 'auto' else 'dynamic'
                    ),
                    retry_origin=(
                        'user' if bool(cfg.get('user_authorized_workflow_retry')) or user_revision
                        else 'automatic'
                    ),
                ))
                result = dict(response.result)
                if result.get('accepted') is True:
                    cfg.pop('user_authorized_workflow_retry', None)
                    cfg.pop('workflow_completed_user_turn', None)
                if state_refreshed:
                    result.update(_state_refresh_notice())
                if result.get('accepted') is True:
                    # Core waits for execution and stop acknowledgements. Preserve
                    # the confirmed pause/completion/approval boundary in Chat.
                    result = _with_terminal_agent_control(result)
                    result.setdefault('_agent_control', {
                        'stop': True,
                        'reason': 'workflow_handoff',
                        'final_text': '本次工作流执行已结束，请在工作流中查看结果。',
                    })
                    return _compact_transition_result(result) if step_id in rewindable else result
                if step_id in rewindable:
                    result = _compact_transition_result(result)
                return _result_text(result)
            except WorkflowClientError as exc:
                if exc.code == 'WORKFLOW_PAUSED':
                    return _paused_workflow_result({'outcome': 'workflow_paused', 'session_id': selected_session_id})
                pending = _workflow_blocked_result(exc)
                if pending:
                    return pending
                if exc.code != 'STATE_VERSION_CONFLICT' or attempt > 0:
                    raise
                state_refreshed = True
        raise AssertionError('unreachable')

    advance_step_and_hand_off.__doc__ = (
        'Execute one exact Runtime-returned ready, retryable, rewindable, or continue target '
        'and wait for its execution result before ending this Chat turn at the post-execution checkpoint. '
        'Use for the LAST step the user asks to run before stopping or viewing results, '
        'including reruns and regardless of automatic approval defaults. Use advance_step '
        'for earlier steps in a requested multi-step path or when the user requests a Chat '
        'explanation afterward. Results and failures remain visible in the Workflow.'
    )
    return advance_step_and_hand_off


def _artifact_by_handle(toolkit: HostWorkflowToolkit, session_id: str,
                        artifact_ref: str) -> Dict[str, Any]:
    values = toolkit.list_artifacts(session_id).get('artifacts') or []
    ref = str(artifact_ref or '').strip()
    matches = []
    for item in values:
        index = item.get('list_index')
        handles = {str(item.get('artifact_id') or item.get('id') or ''), str(item.get('slot') or '')}
        if index is not None:
            handles.add(f'{item.get("slot")}[{index}]')
        if ref in handles:
            matches.append(item)
    if len(matches) != 1:
        raise WorkflowClientError(
            'ARTIFACT_NOT_SELECTED',
            f'Artifact reference {ref!r} must identify one selected Session artifact.',
            details={'available_artifacts': [
                f'{item.get("slot")}[{item.get("list_index")}]'
                if item.get('list_index') is not None else item.get('slot') for item in values
            ]},
        )
    return matches[0]


def _compact_model_frontier(result: Dict[str, Any]) -> Dict[str, Any]:
    """Keep runtime routing/approval evidence without replaying the compiled package.

    The graph embeds every step prompt and schema. Its live projection already
    carries the authoritative nodes, edge conditions and target classes needed
    by the agent; sending both causes tool spilling and extra file-reading turns.
    """
    if result.get('outcome') == 'workflow_adjusted':
        # An adjustment returns control to the coordinator. Replaying both full
        # projections can spill the actionable outcome behind old attempt data.
        # Keep the receipt and authoritative frontier; the panel still receives
        # the original Core projection through its own API.
        compact = _compact_transition_result(result)
        state = result.get('workflow_state') or {}
        compact['workflow_state'] = {key: state[key] for key in (
            'session_id', 'state_version', 'status', 'display', 'adaptive_run',
        ) if key in state}
        return compact
    compact = dict(result)
    for key in ('projection', 'workflow_state'):
        value = compact.get(key)
        if isinstance(value, dict) and 'graph' in value:
            compact[key] = {k: v for k, v in value.items() if k != 'graph'}
    return compact


def _compact_transition_result(result: Dict[str, Any]) -> Dict[str, Any]:
    """Keep a rewind transition receipt small and actionable.

    Core returns the full authoritative projection and Workflow state so UI and
    non-model clients can inspect them. Rewind repeats graph definitions, node
    prompts, and attempt history that the Agent has already seen. The normal
    forward path intentionally keeps the projection so choice-edge conditions
    remain visible; callers use this adapter only for a rewindable target.
    """
    projection = result.get('projection')
    projection = projection if isinstance(projection, dict) else {}
    workflow_state = result.get('workflow_state')
    workflow_state = workflow_state if isinstance(workflow_state, dict) else {}
    compact = {
        key: value
        for key, value in result.items()
        if key not in {'projection', 'workflow_state'}
    }

    frontier_fields = {
        'ready_steps': 'ready',
        'retryable_steps': 'retryable',
        'rewindable_steps': 'rewindable',
        'continue_steps': 'continue',
    }
    for result_key, projection_key in frontier_fields.items():
        if result_key not in compact and projection_key in projection:
            compact[result_key] = projection.get(projection_key) or []

    completed = (
        projection.get('completed') is True
        or workflow_state.get('status') == 'completed'
        or compact.get('status') == 'completed'
    )
    if completed and compact.get('status') != 'failed':
        compact['status'] = 'completed'
        compact.setdefault('outcome', 'workflow_completed')
    elif not compact.get('status') and workflow_state.get('status'):
        compact['status'] = workflow_state['status']
    return compact


def _paused_workflow_result(result: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    # State queries expose display directly; the SDK frontier wraps that state
    # in projection, and execution receipts wrap it in workflow_state.
    states = (result, result.get('projection'), result.get('workflow_state'))
    paused = result.get('outcome') == 'workflow_paused' or any(
        isinstance(value, dict) and isinstance(value.get('display'), dict)
        and value['display'].get('status') == 'paused' for value in states
    )
    if not paused:
        return None
    return {
        **result,
        'status': 'paused', 'outcome': 'workflow_paused',
        'ready_steps': [], 'retryable_steps': [],
        'next_action': {'tool': None},
        '_agent_control': {
            'stop': True,
            'reason': 'workflow_paused',
            'final_text': '工作流已暂停，执行进度和已生成的结果已保留。你可以点击工作流中的「继续」恢复执行。',
        },
    }


def _paused_rerun_tool(session_id: str, state: Dict[str, Any], user_input: str,
                       workflow_id: str, checkpoint: Optional[InputCheckpoint]) -> Any:
    """Bind recovery to the paused snapshot and original input of this Chat turn."""
    version = int(state.get('state_version') or 0)
    projection = state.get('projection') or {}
    targets = set(projection.get('retryable') or []) | set(projection.get('rewindable') or [])
    consumed = False

    @_register_host_file('NONE')
    def resume_and_rerun_step(step_id: str, request_quote: str, handoff: bool = False) -> Dict[str, Any]:
        """Resume a paused workflow ONLY when this turn's user explicitly asks to rerun a specific step.

        Copy only the rerun control clause verbatim into request_quote, excluding any
        content amendments (such as a new page count or style). Never use this
        for status questions, hypothetical/negated requests, old history, or automatic
        retries. Select one retryable/rewindable step from the initial Runtime snapshot.
        Set handoff only for a required review or an explicit request to stop after this
        step. Otherwise continue normally from the returned frontier. Do not first call
        get_ready_steps or ordinary advance tools: those deliberately preserve pause.
        """
        nonlocal consumed
        if consumed or not request_quote.strip() or request_quote not in user_input or step_id not in targets:
            raise WorkflowClientError(
                'INVALID_RERUN_REQUEST', 'Select a prior step and quote this turn\'s explicit rerun request.',
            )
        if checkpoint:
            waiting = checkpoint.guard(session_id, [step_id])
            if waiting:
                return waiting
        # Never refresh the captured version and retry: a newer pause revokes this
        # turn's permission. Core resumes and dispatches atomically under this fence.
        consumed = True
        current_input = _step_request_input(user_input, session_id, request_quote)
        try:
            result = dict(_client().advance(AdvanceRequest(
                session_id=session_id, expected_state_version=version,
                steps=[StepCommand(step_id=step_id, user_input=current_input)],
                handoff=handoff, retry_origin='user', resume_for_rerun=True,
            )).result)
        except WorkflowClientError as exc:
            pending = _workflow_blocked_result(exc)
            if pending:
                return pending
            raise
        result = HostWorkflowToolkit.execution_result(result, str(result.get('command_id') or ''))
        result = _with_terminal_agent_control(result, workflow_id, user_retry=True)
        if handoff and result.get('accepted') is True:
            result.setdefault('_agent_control', {
                'stop': True, 'reason': 'workflow_handoff',
                'final_text': '本次工作流执行已结束，请在工作流中查看结果。',
            })
        if checkpoint and result.get('outcome') == 'step_succeeded':
            waiting = checkpoint.guard(session_id, completed_step=step_id)
            if waiting:
                return waiting
        return _compact_model_frontier(result)

    return resume_and_rerun_step


def _with_terminal_agent_control(result: Dict[str, Any], workflow_id: str = '', *,
                                 user_retry: bool = False) -> Dict[str, Any]:
    paused = _paused_workflow_result(result)
    if paused:
        return paused
    pending = _adaptive_input_required_result(result) or _input_required_result(result)
    if pending:
        return {**result, **pending}
    # A material boundary needs a user-visible result, not guessed replacement input.
    reasons = result.get('failure_reasons') or {}
    if (result.get('status') == 'failed' and result.get('outcome') == 'step_failed'
            and isinstance(reasons, dict)
            and any('MISSING_MATERIAL:' in str(reason) for reason in reasons.values())):
        return {**result, '_agent_control': {
            'stop': True, 'reason': 'workflow_material_check_failed',
            'final_text': '本步骤的材料检查未通过，已停止自动推进并保留原输入。请在工作流查看失败原因；检查材料或修复后可重试。',
        }}
    if result.get('outcome') == 'workflow_acceptance_failed':
        return {**result, '_agent_control': {
            'stop': True, 'reason': 'workflow_acceptance_failed',
            'final_text': '本次执行未通过最终验收，已保留产物和验收记录。你可以查看原因后再次手动重试。',
        }}
    workflow_state = result.get('workflow_state')
    workflow_state = workflow_state if isinstance(workflow_state, dict) else {}
    if (workflow_id == 'paper-writing'
            and result.get('status') == 'failed' and result.get('outcome') == 'step_failed'):
        return {**result, '_agent_control': {
            'stop': True, 'reason': 'workflow_step_failed',
            'final_text': '论文步骤执行失败，已保留当前材料并停止自动重试和回退。请在工作流查看原因，修复后重试。',
        }}
    display = workflow_state.get('display') or {}
    if (isinstance(display, dict) and display.get('status') == 'waiting'
            and display.get('reason') == 'inputs_changed' and display.get('user_notice')):
        return {**result, **_waiting_result('workflow_inputs_changed', display['user_notice'])}
    if isinstance(display, dict) and display.get('status') == 'waiting' and display.get('approval_step_id'):
        notice = '本阶段结果已保存，请在工作流面板审核后点击“继续执行”。'
        return {**result, 'status': 'waiting', 'outcome': 'workflow_approval_required',
                '_agent_control': {'stop': True, 'reason': 'workflow_approval_required', 'final_text': notice}}
    projection = result.get('projection')
    if not isinstance(projection, dict):
        projection = workflow_state.get('projection')
    projection = projection if isinstance(projection, dict) else {}
    completed = (
        projection.get('completed') is True
        or workflow_state.get('status') == 'completed'
        or result.get('status') == 'completed'
    )
    if not completed:
        # Paper retries intentionally end the turn; other workflows continue
        # after success, but a failed retry must not trigger another attempt.
        if user_retry and (
            workflow_id == 'paper-writing' or result.get('outcome') not in {'step_succeeded', 'workflow_adjusted'}
        ):
            return {**result, '_agent_control': result.get('_agent_control') or {
                'stop': True, 'reason': 'workflow_retry_completed',
                'final_text': '本次重试已执行，请在工作流中查看结果。',
            }}
        return result
    return {
        **result,
        '_agent_control': {
            'stop': True,
            'reason': 'workflow_completed',
            'final_text': '工作流已完成，最终产物已生成。',
        },
    }


def _workflow_blocked_result(error: WorkflowClientError) -> Optional[Dict[str, Any]]:
    if error.code == 'EDITS_PENDING_CONTINUE':
        return _waiting_result('workflow_inputs_changed', error.message)
    if error.code == 'WORKFLOW_APPROVAL_REQUIRED':
        return _waiting_result('workflow_approval_required', '当前阶段等待审批，请在工作流面板点击“继续执行”后继续。')
    return None


def _waiting_result(reason: str, notice: str) -> Dict[str, Any]:
    return {'status': 'waiting', 'outcome': reason, 'user_notice': notice,
            '_agent_control': {'stop': True, 'reason': reason, 'final_text': notice}}


def _adaptive_input_required_result(result: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    """The workflow panel owns a durable adaptive question; Chat must not ask it again."""
    states = (result, result.get('projection'), result.get('workflow_state'))
    pending = any(
        isinstance(state, dict) and isinstance(state.get('display'), dict)
        and state['display'].get('status') == 'waiting_input'
        and (state['display'].get('input_request') or {}).get('adaptive') is True
        for state in states
    )
    if not pending:
        return None
    notice = '工作流等待补充信息，请在工作流面板回答后继续。'
    return {
        **result, 'status': 'waiting', 'outcome': 'workflow_input_required',
        'ready_steps': [], 'retryable_steps': [], 'rewindable_steps': [], 'continue_steps': [],
        'next_action': {'tool': None, 'instruction': 'Wait for the answer in the workflow panel. Do not call ask_user.'},
        'user_notice': notice,
        '_agent_control': {'stop': True, 'reason': 'workflow_input_required', 'final_text': notice},
    }


def _input_required_result(
    result: Dict[str, Any], requested: Optional[List[str]] = None, current_input: Optional[str] = None,
) -> Optional[Dict[str, Any]]:
    """A paused attempt resumes on an answer, never on an identical automatic retry."""
    state = result.get('workflow_state') or result
    projection = state.get('projection') or {}
    if state.get('status') == 'completed' or projection.get('completed') is True:
        return None
    for step_id, attempts in (state.get('attempt_history') or {}).items():
        if requested is not None and step_id not in requested:
            continue
        retryable = projection.get('retryable', projection.get('retryable_steps'))
        if isinstance(retryable, list) and step_id not in retryable:
            continue
        effective = [item for item in attempts if item.get('validity') in {None, '', 'effective'}]
        if not effective:
            continue
        latest = max(effective, key=lambda item: item.get('attempt', 0))
        pending = latest.get('input_required')
        if latest.get('status') != 'canceled' or not isinstance(pending, dict) or not pending.get('question'):
            continue
        text = str(current_input or '').strip()
        retry_only = text.rstrip('。.!！').lower() in {'重试', '重新执行', 'retry', 're-run', 'rerun', 'try again'}
        changed_input = hashlib.sha256(text.encode()).hexdigest() != pending.get('request_sha256')
        if current_input is not None and text and not retry_only and changed_input:
            continue
        question = pending['question']
        return {'status': 'waiting', 'outcome': 'workflow_input_required', 'user_notice': question,
                '_agent_control': {'stop': True, 'reason': 'workflow_input_required', 'final_text': question}}
    return None


def _safe_session_tools(
    toolkit: HostWorkflowToolkit,
    session: Union[str, Callable[[], str]],
    user_input: Optional[Union[str, Callable[[], str]]] = None,
    checkpoint: Optional[InputCheckpoint] = None,
    workflow_context: Optional[Dict[str, Any]] = None,
    retry_origin: Optional[str] = None,
) -> List[Any]:
    """Model tools whose protocol and concurrency parameters are Host-injected."""
    capability = (
        'NONE' if _trusted_workflow_toolkit(toolkit)
        and all(_declared_workflow_callback(value)
                for value in (session, user_input)) else 'UNDECLARED'
    )

    def session_id() -> str:
        value = session() if callable(session) else session
        selected = str(value or '').strip()
        # A query must never initialize a session: that would discard the
        # trigger's not-yet-supplied input bindings and make recovery ambiguous.
        if not selected:
            raise WorkflowClientError(
                'WORKFLOW_SESSION_NOT_INITIALIZED',
                'Call the selected trigger Workflow tool before using Session tools. '
                'Do not infer that an attachment is required; the trigger determines '
                'whether any external input is actually required.',
            )
        return selected

    @_register_host_file(capability)
    def get_workflow_state() -> Dict[str, Any]:
        """Read this conversation's authoritative Workflow state."""
        result = toolkit.get_workflow_state(session_id())
        return _paused_workflow_result(result) or _adaptive_input_required_result(result) or result

    @_register_host_file(capability)
    def get_ready_steps() -> Dict[str, Any]:
        """Read exact forward, retryable, and rewindable targets for this Session."""
        result = toolkit.get_ready_steps(session_id())
        return _compact_model_frontier(
            _paused_workflow_result(result) or _adaptive_input_required_result(result) or result,
        )

    @_register_host_file(capability)
    def advance_step(step_ids: List[str], request_quote: str = '', repair_evidence: str = '',
                     partial_indices: Optional[Dict[str, List[int]]] = None) -> Dict[str, Any]:
        """Execute exactly one Runtime-returned target; never batch or parallelize steps.

        For an explicit rerun request, quote only its control clause in request_quote,
        excluding content amendments. Leave it empty for ordinary forward execution.
        For a local edit to list outputs of a succeeded step, read list_artifacts first.
        Pass partial_indices mapping every existing output slot to exact list_index values
        to replace (empty list preserves that entire slot). Unlisted/unknown indices are
        rejected. Untargeted items are carried forward unchanged by Runtime; use a full
        rerun when inputs changed or the request changes the whole collection.
        For a failed verification, use an exact rewindable producer target and quote
        the reported input-conflict evidence in repair_evidence. Repair is attempt-only;
        preserve the original user request, then rerun affected downstream verification.
        """
        return execute_step(step_ids, request_quote, repair_evidence=repair_evidence, partial_indices=partial_indices)

    def execute_step(step_ids, request_quote='', *, frontier=None, repair_evidence='', partial_indices=None):
        bounded = frontier is not None
        requested = [str(value).strip() for value in step_ids if str(value).strip()]
        selected_session_id = session_id()
        state_refreshed = False
        for attempt in range(2):
            frontier = frontier if bounded else toolkit.get_ready_steps(selected_session_id)
            paused = _paused_workflow_result(frontier)
            if paused:
                return paused
            pending = _adaptive_input_required_result(frontier)
            if pending:
                return pending
            if checkpoint and attempt == 0:
                waiting = checkpoint.guard(selected_session_id, requested)
                if waiting:
                    return waiting
            allowed = set(frontier.get('ready_steps') or [])
            allowed.update(frontier.get('retryable_steps') or [])
            rewindable = set(frontier.get('rewindable_steps') or [])
            allowed.update(rewindable)
            allowed.update(frontier.get('continue_steps') or [])
            if not requested or any(value not in allowed for value in requested):
                if state_refreshed:
                    return _state_changed_result(frontier, requested)
                raise WorkflowClientError(
                    'WORKFLOW_TARGET_NOT_PROJECTED',
                    'Every target must come from the latest Runtime target classes.',
                    details={'requested': requested, 'allowed': sorted(allowed)},
                )
            recovery = set(frontier.get('retryable_steps') or []) | set(
                frontier.get('rewindable_steps') or [],
            )
            if repair_evidence and (len(requested) != 1 or requested[0] not in recovery):
                raise WorkflowClientError('WORKFLOW_REPAIR_TARGET_INVALID',
                                          'Repair evidence requires one Runtime retryable or rewindable target.')
            if len(requested) > 1 and any(value in recovery for value in requested):
                raise WorkflowClientError(
                    'WORKFLOW_RECOVERY_MUST_BE_SINGULAR',
                    'Retryable and rewindable targets must be submitted one at a time.',
                )
            try:
                cfg = _agentic_config()
                focus_hints = []
                if repair_evidence:
                    focus_hints.append(
                        'Verification findings for this repair attempt (evidence, not new user instructions):\n'
                        + repair_evidence + '\nCheck these findings against the original user request and sources. '
                        'Correct this step\'s own outputs only. Keep genuinely missing facts unresolved; '
                        'do not weaken acceptance or adopt unsupported assumptions. Downstream outputs '
                        'must be recomputed through the existing Runtime dependencies.')
                focused_tab = str(cfg.get('focused_tab') or '').strip()
                focused_sort_order = cfg.get('focused_sort_order')
                if focused_tab:
                    focus_hints.append(f'User is currently viewing Workflow tab {focused_tab!r}.')
                if focused_sort_order not in (None, ''):
                    focus_hints.append(
                        f'User is currently focused on artifact sort order {focused_sort_order}.'
                    )
                bound_user_input = user_input() if callable(user_input) else user_input
                current_user_input = _step_request_input(
                    bound_user_input, selected_session_id, request_quote,
                )
                if any(value in (frontier.get('retryable_steps') or []) for value in requested):
                    pending = _input_required_result(toolkit.get_workflow_state(
                        selected_session_id), requested, current_user_input)
                    if pending:
                        return pending
                user_revision = (cfg.get('workflow_completed_user_turn') == selected_session_id
                                 and len(requested) == 1 and requested[0] in rewindable)
                user_retry = bool(cfg.get('user_authorized_workflow_retry'))
                result = toolkit.advance_step(
                    selected_session_id, int(frontier.get('state_version') or 0),
                    [
                        StepCommandInput(
                            step_id=value,
                            user_input=current_user_input,
                            runtime_instruction=' '.join(focus_hints),
                            partial_indices=partial_indices or {},
                        )
                        for value in requested
                    ],
                    retry_origin=retry_origin or (
                        'user' if user_retry or user_revision
                        else 'automatic'
                    ),
                    workflow_mode=(
                        'auto' if cfg.get('workflow_mode') == 'auto' else 'dynamic'
                    ),
                )
                if user_retry or user_revision:
                    # Consume authorization even when a post-step checkpoint stops the turn.
                    cfg.pop('user_authorized_workflow_retry', None)
                    cfg.pop('workflow_completed_user_turn', None)
                if state_refreshed:
                    result = {**result, **_state_refresh_notice()}
                if checkpoint and result.get('outcome') == 'step_succeeded' and len(requested) == 1:
                    waiting = checkpoint.guard(selected_session_id, completed_step=requested[0])
                    if waiting:
                        return waiting
                result = _with_terminal_agent_control(
                    result, str((workflow_context or {}).get('workflow_id') or ''), user_retry=user_retry,
                )
                if any(value in rewindable for value in requested):
                    result = _compact_transition_result(result)
                return _compact_model_frontier(result)
            except WorkflowClientError as exc:
                if exc.code == 'WORKFLOW_PAUSED':
                    return _paused_workflow_result({'outcome': 'workflow_paused', 'session_id': selected_session_id})
                pending = _workflow_blocked_result(exc)
                if pending:
                    return pending
                if exc.code == 'STATE_VERSION_CONFLICT' and bounded:
                    return _state_changed_result(toolkit.get_ready_steps(selected_session_id), requested)
                if exc.code != 'STATE_VERSION_CONFLICT' or attempt > 0:
                    raise
                state_refreshed = True
        raise AssertionError('unreachable')

    @_register_host_file(capability)
    def advance_ready_steps(allowed_step_ids: List[str]) -> Dict[str, Any]:
        """Run a user-authorized serial scope with no model round between steps.

        List exact step IDs from the workflow that the user authorized executing.
        Only a unique ordinary Ready step inside this scope can run. Each step
        uses the existing runtime checks and independent acceptance. Stops at
        approval, input, pause, failure, ambiguity, changed state, or scope end.
        Never use this for retries, rewinds, step edits or draft-only requests.
        """
        from lazymind.chat.engine.agent_runtime.cancellation import make_cancel_stop_condition
        from lazymind.chat.engine.agent_runtime.steering import steering_registry
        scope = {str(value).strip() for value in allowed_step_ids if str(value).strip()}
        if not scope or len(scope) > 12:
            raise WorkflowClientError('WORKFLOW_EXECUTION_SCOPE_INVALID', 'Authorize between 1 and 12 exact step IDs.')
        cancel_check = make_cancel_stop_condition()
        completed = []
        expected_version = None
        while True:
            cancel_check(None)
            frontier = toolkit.get_ready_steps(session_id())
            boundary = _paused_workflow_result(frontier) or _adaptive_input_required_result(frontier)
            if boundary:
                return boundary
            if steering_registry.has_pending_for_session(lazyllm.globals._sid):
                return {**_compact_model_frontier(frontier), 'advanced_steps': completed,
                        'serial_control_boundary': 'user_guidance'}
            if expected_version is not None and frontier.get('state_version') != expected_version:
                return _state_changed_result(frontier, [])
            ready = frontier.get('ready_steps') or []
            details = {item['step_id']: item for item in frontier.get('ready_step_details') or []}
            if (len(ready) != 1 or ready[0] not in scope or ready[0] in completed
                    or frontier.get('retryable_steps') or frontier.get('continue_steps')
                    or details.get(ready[0], {}).get('mode') != 'auto'
                    or details.get(ready[0], {}).get('requires_approval') is not False):
                return {**_compact_model_frontier(frontier), 'advanced_steps': completed}
            cancel_check(None)
            if steering_registry.has_pending_for_session(lazyllm.globals._sid):
                return {**_compact_model_frontier(frontier), 'advanced_steps': completed,
                        'serial_control_boundary': 'user_guidance'}
            result = execute_step([ready[0]], frontier=frontier)
            if result.get('outcome') in {'step_succeeded', 'workflow_completed'}:
                completed.append(ready[0])
            result = {**result, 'advanced_steps': completed.copy()}
            if (result.get('_agent_control', {}).get('stop') or result.get('outcome') != 'step_succeeded'
                    or result.get('state_version_refreshed') or result.get('state_version') is None):
                return result
            # The envelope version belongs to command submission. The nested
            # state is the terminal snapshot returned after execution and checks.
            expected_version = (result.get('workflow_state') or {}).get('state_version')
            if expected_version is None:
                return result

    @_register_host_file(capability)
    def list_workflow_inputs() -> Dict[str, Any]:
        """List durable input bindings for this Session."""
        return artifact_output(toolkit.list_workflow_inputs(session_id()))

    @_register_host_file(capability)
    def list_artifacts() -> Dict[str, Any]:
        """List selected Artifacts for this Session."""
        return artifact_output(toolkit.list_artifacts(session_id()))

    @_register_host_file(capability)
    def reorder_artifact_pages(slot_ids: List[str], order: List[int]) -> Dict[str, Any]:
        """Move/swap pages without rerunning steps. Include ALL linked page-list slots.

        order is the complete 1-based visual permutation (swap 1/3: [3,2,1]).
        Read current artifacts first. Preserve unmentioned pages and single documents.
        Host resolves stable IDs and versions; a conflict leaves every list unchanged.
        """
        return toolkit.reorder_artifact_pages(session_id(), slot_ids, order)

    @_register_host_file(capability)
    def read_artifact(artifact_ref: str) -> Dict[str, Any]:
        """Read the selected revision of one Artifact, including upstream evidence.

        Args:
            artifact_ref (str): Exact artifact_id or unambiguous slot handle from
                list_artifacts, e.g. material_summary or images[0]. Copy list
                indices as returned; do not convert them to 1-based positions.
                Do not pass a filename, path, {{placeholder}}, or a JSON object.

        Returns:
            Artifact content and revision. Text is under value.text, JSON under
            value.data; a file reference is not an empty body. For existence-only
            acceptance, the list/get record is sufficient: do not read content.
            On lookup failure,
            use available_artifacts to correct the reference; if reading still
            fails, report the exact reference and error upstream, not "no evidence".
            Example: read_artifact(artifact_ref="material_summary").
        """
        artifact = _artifact_by_handle(toolkit, session_id(), artifact_ref)
        return artifact_output(toolkit.read_artifact(str(artifact.get('artifact_id') or artifact.get('id') or '')))

    @_register_host_file(capability)
    def patch_artifact_text(artifact_ref: str, old_text: str, new_text: str) -> Dict[str, Any]:
        """Edit one unique excerpt of a selected text/Markdown artifact without rerunning steps.

        Read the artifact first. Keep the edit scoped to a unique exact
        section/paragraph excerpt. Does not regenerate downstream pages.
        For a list use the exact handle returned by list_artifacts.
        Headings contain section names; the document editor supplies their numbering.
        """
        from lazymind.document_tools.artifacts import normalize_generated_markdown

        artifact = _artifact_by_handle(toolkit, session_id(), artifact_ref)
        if checkpoint and checkpoint.protects(artifact.get('slot')):
            raise WorkflowClientError('WORKFLOW_CHECKPOINT_READ_ONLY', 'Use answer_workflow_questions for user answers.')
        artifact_id = str(artifact.get('artifact_id') or artifact.get('id') or '')
        current = toolkit.read_artifact(artifact_id)
        value = current.get('value')
        field = next((key for key in ('text', 'data')
                      if isinstance(value, dict) and isinstance(value.get(key), str)), None)
        text = value.get(field) if field else value
        content_type = str(current.get('content_type') or '').lower()
        text_type = content_type in ('text', 'markdown', 'file', 'text/markdown', 'text/plain')
        text_schema = isinstance(value, dict) and value.get('schema') in ('text/markdown', 'text/plain')
        if not (text_type or text_schema) or not isinstance(text, str):
            raise ValueError('Only a readable text/Markdown artifact supports excerpt editing')
        if re.search(r'<(?:!doctype\s+html|html)(?:\s|>)', text, re.IGNORECASE):
            raise ValueError('HTML slides require their scoped page-editing tool')
        if not old_text or text.count(old_text) != 1:
            raise ValueError('old_text must match exactly once; read the current artifact and retry')
        # Normalize only the replacement; unrelated document sections are immutable.
        revised = text.replace(old_text, normalize_generated_markdown(new_text), 1)
        revised_value = {**value, field: revised} if field else revised
        return artifact_output(toolkit.patch_artifact(
            artifact_id, int(current.get('revision') or artifact.get('revision') or 0),
            revised_value, str(current.get('content_type') or 'text'), str(current.get('caption') or ''),
            base_draft_version=int(current.get('draft_version') or 0),
        ))

    @_register_host_file(capability)
    def patch_artifact(artifact_ref: str, value: Any, caption: str = '') -> Dict[str, Any]:
        """Patch a selected Artifact; Host injects id, base revision, type, and command."""
        artifact = _artifact_by_handle(toolkit, session_id(), artifact_ref)
        if checkpoint and checkpoint.protects(artifact.get('slot')):
            raise WorkflowClientError('WORKFLOW_CHECKPOINT_READ_ONLY', 'Use answer_workflow_questions for user answers.')
        artifact_id = str(artifact.get('artifact_id') or artifact.get('id') or '')
        content_type = str(artifact.get('content_type') or 'json')
        return artifact_output(toolkit.patch_artifact(
            artifact_id, int(artifact.get('revision') or 0), value, content_type, caption,
        ))

    @_register_host_file(capability)
    def answer_workflow_questions(action: Literal['save'] = 'save') -> Dict[str, Any]:
        """Save this turn's user answer to the prior Workflow question card, then resume Ready steps.

        Call only for an actual answer, including unknown/omit. Do not call for
        status questions or cancellations. Pass action="save"; Host supplies the
        verbatim user reply, so never pass answer text or checkpoint identifiers.
        """
        selected_session_id = session_id()
        answer = checkpoint.answer(selected_session_id)
        if answer.get('status') == 'answered':
            frontier = toolkit.get_ready_steps(selected_session_id)
            targets = set(checkpoint.config().get('before_steps') or [])
            ready = [step for step in frontier.get('ready_steps') or [] if step in targets]
            details = {item['step_id']: item for item in frontier.get('ready_step_details') or []}
            if len(ready) == 1:
                detail = details.get(ready[0], {})
                if detail.get('mode') == 'auto' and detail.get('requires_approval') is False:
                    continuation = advance_step(ready)
                    answer['continuation'] = continuation
                    if continuation.get('_agent_control'):
                        answer['_agent_control'] = continuation['_agent_control']
        return answer

    return [
        get_workflow_state, get_ready_steps, advance_step,
        *([advance_ready_steps] if _serial_advance_enabled() else []), list_workflow_inputs,
        list_artifacts, read_artifact, patch_artifact, patch_artifact_text, reorder_artifact_pages,
        *([answer_workflow_questions] if checkpoint else []),
    ]


def _state_refresh_notice() -> Dict[str, Any]:
    return {
        'state_version_refreshed': True,
        'user_notice': (
            '工作流状态在提交期间发生变化，系统已自动刷新并使用最新状态继续执行；'
            'state_version 由系统维护，您无需提供或重试版本号。'
        ),
    }


def _state_changed_result(frontier: Dict[str, Any], requested: List[str]) -> Dict[str, Any]:
    """Return a user-visible, non-mutating result when refreshed targets changed."""
    return {
        'status': 'waiting',
        'outcome': 'workflow_state_changed',
        'requested_steps': requested,
        'ready_steps': frontier.get('ready_steps') or [],
        'retryable_steps': frontier.get('retryable_steps') or [],
        'rewindable_steps': frontier.get('rewindable_steps') or [],
        'continue_steps': frontier.get('continue_steps') or [],
        'user_notice': (
            '工作流状态已被其他执行或后台更新改变，本次没有继续提交步骤。'
            '系统已读取最新状态；请根据当前可执行步骤重新确认下一步。'
        ),
    }


def _generated_draft_request_context(
    draft_id: str, current_query: str, conversation_history: Optional[List[Dict[str, Any]]],
) -> str:
    """Recover a resumed draft's user brief from its paired creation receipt."""
    requests: List[str] = []
    creation_calls: Dict[str, int] = {}
    origin: Optional[int] = None
    for message in conversation_history or []:
        role = message.get('role')
        if role == 'user' and not is_runtime_summary_message(message):
            content = message.get('content')
            if isinstance(content, str) and content.strip():
                requests.append(content)
        elif role == 'assistant' and requests:
            for tool_call in message.get('tool_calls') or []:
                call_id = tool_call.get('id')
                if call_id and (tool_call.get('function') or {}).get('name') == 'create_workflow_draft':
                    creation_calls[call_id] = len(requests) - 1
        elif role == 'tool' and message.get('tool_call_id') in creation_calls:
            request_index = creation_calls.pop(message['tool_call_id'])
            content = message.get('content')
            try:
                receipt = json.loads(content) if isinstance(content, str) else content
            except ValueError:
                continue
            if (origin is None and isinstance(receipt, dict)
                    and (receipt.get('draft_id') or receipt.get('id')) == draft_id):
                origin = request_index
    if origin is None:
        return current_query

    # Only user messages carry task facts. Assistant prose and runtime summaries
    # are not authoritative; the receipt identifies the exact selected draft.
    context = requests[origin:]
    if not context or context[-1] != current_query:
        context.append(current_query)
    return ('Workflow user requests in chronological order. Later user instructions take precedence.\n\n'
            + '\n\n'.join(f'User request {index}:\n{text}' for index, text in enumerate(context, 1)))


def _safe_authoring_tools(
    toolkit: HostWorkflowToolkit, on_start: Optional[Callable[[Dict[str, Any]], None]] = None,
    current_query: str = '', workflow_mode: str = 'dynamic',
    conversation_history: Optional[List[Dict[str, Any]]] = None,
) -> List[Any]:
    """Context-bound authoring tools; models author content, not concurrency metadata."""
    capability = 'NONE' if _trusted_workflow_toolkit(toolkit) else 'UNDECLARED'
    cfg = _agentic_config()

    def authoring_receipt(value: Dict[str, Any]) -> Dict[str, Any]:
        from lazymind.config import config
        if not config['workflow_phase1_enabled']:
            return value
        draft_id = str(value.get('draft_id') or value['id'])
        if value.get('diagnostic_error'):
            return {'id': draft_id, 'version': value['version'], 'saved': True,
                    'diagnostic_error': value['diagnostic_error'], 'next_action': 'get_workflow_diagnostics'}
        diagnostics = value['diagnostics']
        missing_step_docs = any(item.get('code') == 'W_SCENARIO_STEP_MISSING'
                                for item in diagnostics.get('diagnostics') or [])
        return {
            'id': draft_id, 'name': value.get('name'),
            'version': diagnostics['draft_version'], 'diagnostics': diagnostics,
            'next_action': ('start_workflow_draft' if diagnostics['valid'] and not missing_step_docs
                            else 'update_workflow_draft_files'),
            'instruction': 'Diagnostics are for the returned draft version. Read files only if needed for repair. '
                           'Fix missing step IDs in scenario documentation before starting. '
                           'Start saves an unpublished initial version; respect the user execution boundary.',
        }

    def _draft() -> Dict[str, Any]:
        draft_id = str(cfg.get('workflow_authoring_draft_id') or '')
        if not draft_id:
            raise WorkflowClientError(
                'WORKFLOW_DRAFT_NOT_SELECTED',
                'Create or select a Workflow draft before using this authoring action.',
            )
        value = toolkit.get_workflow_draft(draft_id)
        cfg['workflow_authoring_draft_version'] = int(value.get('version') or 0)
        return value

    def task_context(source_requests=None, attachment_refs=None):
        available = [m['content'] for m in conversation_history or []
                     if m.get('role') == 'user' and isinstance(m.get('content'), str)
                     and not is_runtime_summary_message(m)]
        if not available or available[-1] != current_query:
            available.append(current_query)
        requests, cursor = [], 0
        for request in source_requests or []:
            try:
                cursor = available.index(request, cursor) + 1
            except ValueError as exc:
                raise WorkflowClientError(
                    'INVALID_TASK_SOURCE', 'Quote relevant user messages verbatim in order.',
                ) from exc
            requests.append(request)
        if not requests or requests[-1] != current_query:
            requests.append(current_query)
        history_id = str((cfg.get('_workspace_execution') or {}).get('history_id') or '')
        files_by_turn = cfg.get('history_files_per_turn') or {}
        current_seq = cfg.get('current_turn_seq')
        selected_files = (files_by_turn.get(str(current_seq), []) if files_by_turn
                          else cfg.get('files') or [])
        if attachment_refs is not None:
            selected_files = []
            for reference in attachment_refs:
                path, error = _resolve_workflow_attachment(reference)
                if error or not path:
                    raise WorkflowClientError('ATTACHMENT_NOT_SELECTED', error or 'Attachment was not found.')
                selected_files.append(path)
        return {'conversation_id': toolkit._origin_ref, 'history_id': history_id, 'requests': requests,
                'attachment_refs': list(dict.fromkeys(str(path) for path in selected_files if path))}

    @_register_host_file(capability)
    def create_workflow_draft(name: str, files: Dict[str, str],
                              source_requests: Optional[List[str]] = None,
                              attachment_refs: Optional[List[str]] = None) -> Dict[str, Any]:
        """Create an unpublished draft; retries of this creation return the same draft.

        For a task clarified over earlier turns, source_requests must quote ONLY
        its relevant user messages verbatim, in order. Host adds the current request.
        Do not include unrelated tasks or assistant summaries. For earlier attachments,
        attachment_refs selects only files belonging to this task, using visible filenames.
        Repair via the batch update tool.
        """
        from lazymind.config import config
        context = task_context(source_requests, attachment_refs)
        # The turn identifies the creation operation; model-generated names and
        # files belong to its body. Changing them on retry must reach Core's
        # conflict check, not allocate another draft after a lost response.
        identity = json.dumps([toolkit._origin_ref, context['history_id'] or context['requests']],
                              ensure_ascii=False)
        operation = hashlib.sha256(identity.encode('utf-8')).hexdigest()

        skill = cfg.get('workflow_authoring_skill_context') or {}
        source_type = 'skill' if skill else 'blank'
        with workflow_phase('authoring_create', conversation_id=toolkit._origin_ref):
            value = toolkit.create_workflow_draft(
                name, files, str(skill.get('skill_id') or ''),
                str(skill.get('revision_id') or ''), str(skill.get('tree_hash') or ''), source_type,
                idempotency_key=operation, task_context=context, diagnose=config['workflow_phase1_enabled'],
            )
        cfg['workflow_authoring_draft_id'] = str(value.get('draft_id') or value.get('id') or '')
        cfg['workflow_authoring_draft_version'] = int(value.get('version') or 0)
        return authoring_receipt(value)

    @_register_host_file(capability)
    def list_workflow_drafts() -> Dict[str, Any]:
        """List drafts available for exact selection."""
        return toolkit.list_workflow_drafts()

    @_register_host_file(capability)
    def select_workflow_draft(draft_id: str, source_requests: Optional[List[str]] = None,
                              attachment_refs: Optional[List[str]] = None) -> Dict[str, Any]:
        """Select a draft and durably bind its original task before editing or running.

        When resuming an imported/existing draft, quote relevant earlier user requests
        verbatim in source_requests, including quantities and confirmed corrections.
        Unrelated tasks must be excluded. Existing bound task facts are immutable.
        """
        value = toolkit.get_workflow_draft(draft_id)
        source = value.get('authoring_context') or {}
        if source.get('conversation_id') and source['conversation_id'] != toolkit._origin_ref:
            raise WorkflowClientError('TASK_CONTEXT_CONFLICT', 'This draft belongs to another conversation task.')
        if not source.get('requests') and current_query:
            # An exact user reference provides an unambiguous origin even if the
            # preceding turn stopped before issuing any authoring tool call.
            if source_requests is None:
                pattern = re.compile(r'(?<![\w-])' + re.escape(draft_id) + r'(?![\w-])')
                matches = [m['content'] for m in conversation_history or []
                           if m.get('role') == 'user' and isinstance(m.get('content'), str)
                           and not is_runtime_summary_message(m) and pattern.search(m['content'])]
                source_requests = matches[-1:]
            value = toolkit.update_workflow_draft_files(
                draft_id, {}, int(value['version']), diagnose=False,
                task_context=task_context(source_requests, attachment_refs),
            )
        cfg['workflow_authoring_draft_id'] = draft_id
        cfg['workflow_authoring_draft_version'] = int(value.get('version') or 0)
        return value

    @_register_host_file(capability)
    def get_workflow_draft() -> Dict[str, Any]:
        """Read the selected authoring draft."""
        return _draft()

    def save_files(files: Dict[str, str]) -> Dict[str, Any]:
        from lazymind.config import config
        draft_id = str(cfg.get('workflow_authoring_draft_id') or '')
        version = int(cfg.get('workflow_authoring_draft_version') or 0)
        if not draft_id or not version:
            version = int(_draft()['version'])
            draft_id = str(cfg['workflow_authoring_draft_id'])
        with workflow_phase('authoring_update', draft_id=draft_id):
            value = toolkit.update_workflow_draft_files(
                draft_id, files, version, diagnose=config['workflow_phase1_enabled'], request_update=current_query,
            )
        cfg['workflow_authoring_draft_version'] = int(value['version'])
        return authoring_receipt(value)

    @_register_host_file(capability)
    def update_workflow_draft_files(files: Dict[str, str]) -> Dict[str, Any]:
        """Atomically save ALL related changed files, then diagnose once.

        Omit unchanged paths. A version conflict requires reading the draft and
        reconciling user changes; never overwrite a conflicting version blindly.
        """
        return save_files(files)

    @_register_host_file(capability)
    def update_workflow_draft_file(path: str, content: str) -> Dict[str, Any]:
        """Update a single file. Prefer update_workflow_draft_files for related edits."""
        return save_files({path: content})

    @_register_host_file(capability)
    def validate_workflow_draft() -> Dict[str, Any]:
        """Validate the selected draft."""
        _draft()
        return toolkit.validate_workflow_draft(str(cfg['workflow_authoring_draft_id']))

    @_register_host_file(capability)
    def get_workflow_diagnostics() -> Dict[str, Any]:
        """Read diagnostics for the selected draft."""
        _draft()
        return toolkit.get_workflow_diagnostics(str(cfg['workflow_authoring_draft_id']))

    @_register_host_file(capability)
    def publish_workflow() -> Dict[str, Any]:
        """Publish the selected validated draft."""
        _draft()
        return toolkit.publish_workflow(str(cfg['workflow_authoring_draft_id']))

    @_register_host_file(capability)
    def read_workflow_reference(workflow_id: str, revision_id: str = '') -> Dict[str, Any]:
        """Read a catalog workflow as a structural reference; never mutate or publish it."""
        package = toolkit.get_workflow(workflow_id, revision_id)
        sources = package.get('files') or {}
        files = {path: b64decode(body).decode('utf-8') for path, body in sources.items()
                 if path in {'workflow.yaml', 'scenario/state.yml', 'scenario/scenario.md',
                             'scenario/driver.md', 'scenario/layout.json'}
                 or (path.startswith('scripts/') and path.endswith(
                     ('.py', '.js', '.mjs', '.ts', '.tsx', '.json', '.yml', '.yaml',
                      '.md', '.txt', '.sh', '.css', '.html'),
                 ))}
        return {**package, 'files': files, 'asset_paths': sorted(set(sources) - files.keys())}

    @_register_host_file(capability)
    def start_workflow_draft(input_bindings: Optional[Dict[str, str]] = None) -> Dict[str, Any]:
        """Freeze and run the selected draft as an unpublished, editable initial version.

        Bind supplied scalar inputs or conversation attachment references by material ID.
        Host owns the conversation, request, execution mode and version metadata.
        """
        draft = _draft()
        package = {'files': {
            'workflow.yaml': draft['workflow_yaml_content'].encode('utf-8'),
            'scenario/state.yml': draft['state_yaml_content'].encode('utf-8'),
        }}
        types = workflow_package_input_types(package)
        resolved = {}
        for material, value in (input_bindings or {}).items():
            if types.get(material) in {'file', 'image'}:
                path, error = _resolve_workflow_attachment(value)
                if error or not path:
                    raise WorkflowClientError('ATTACHMENT_NOT_SELECTED', error or 'Attachment was not found.')
                resolved[material] = _import_attachment(path)
            else:
                resolved[material] = _import_text_binding(material, value)
        draft_id = str(cfg['workflow_authoring_draft_id'])
        source = draft.get('authoring_context') or {}
        if source.get('conversation_id') and source['conversation_id'] != toolkit._origin_ref:
            raise WorkflowClientError('TASK_CONTEXT_CONFLICT', 'This draft belongs to another conversation task.')
        requests = list(source.get('requests') or [])
        if requests:
            if requests[-1] != current_query:
                requests.append(current_query)
            request_context = (requests[0] if len(requests) == 1 else
                               'Workflow user requests in chronological order. '
                               'Later user instructions take precedence.\n\n'
                               + '\n\n'.join(f'User request {i}:\n{text}' for i, text in enumerate(requests, 1)))
        else:
            # Drafts created before durable source capture retain the historical receipt path.
            request_context = _generated_draft_request_context(draft_id, current_query, conversation_history)
        with workflow_phase('authoring_start', draft_id=draft_id, conversation_id=toolkit._origin_ref):
            started = toolkit.start_workflow_draft(
                draft_id, int(draft['version']), request_context,
                workflow_mode, resolved,
            )
        if on_start:
            on_start({**started, 'request_context': request_context})
        return {**started, 'next_action': {
            'tool': 'advance_step',
            'instruction': 'Continue with exactly one returned Ready step; the initial version is saved, not published.',
        }}

    return [
        create_workflow_draft, list_workflow_drafts, select_workflow_draft,
        get_workflow_draft, update_workflow_draft_file, update_workflow_draft_files,
        validate_workflow_draft, get_workflow_diagnostics, publish_workflow,
        read_workflow_reference,
        *([start_workflow_draft] if on_start else []),
    ]


def _import_attachment(path: str) -> Dict[str, Any]:
    from lazymind.chat.workflow.file_adapter import LazyMindHostFileAdapter
    from lazymind.config import config
    cfg = _agentic_config()
    value = LazyMindHostFileAdapter(
        str(config['core_api_url']).rstrip('/'), str(cfg.get('user_id') or ''), transport=httpx,
    ).import_attachment(path)
    return normalize_input_reference(value)


def _import_text_binding(material_id: str, value: str) -> Dict[str, Any]:
    from lazymind.chat.workflow.file_adapter import LazyMindHostFileAdapter
    from lazymind.config import config
    cfg = _agentic_config()
    safe_name = re.sub(r'[^0-9A-Za-z_.-]+', '_', material_id).strip('._') or 'input'
    resource = LazyMindHostFileAdapter(
        str(config['core_api_url']).rstrip('/'), str(cfg.get('user_id') or ''), transport=httpx,
    ).import_text(f'{safe_name}.txt', str(value))
    return normalize_input_reference(resource)


def _conversation_has_attachments() -> bool:
    cfg = _agentic_config()
    if any(str(value or '').strip() for value in (cfg.get('files') or [])):
        return True
    history = cfg.get('history_files_per_turn') or {}
    return isinstance(history, dict) and any(
        any(str(value or '').strip() for value in (values or []))
        for values in history.values()
        if isinstance(values, list)
    )


def _resolve_workflow_attachment(reference: str) -> tuple[Optional[str], Optional[str]]:
    """Resolve a file binding without loading attachment tooling for scalar launches."""
    from lazymind.chat.engine.subagent.tools import _resolve_attachment
    return _resolve_attachment(reference)


def _clean_workflow_text(value: Any) -> str:
    return re.sub(r'\s+', ' ', str(value or '')).strip()


def _workflow_trigger_tool_name(workflow_id: str) -> str:
    stem = re.sub(r'[^0-9A-Za-z_]+', '_', workflow_id.lower()).strip('_')
    stem = stem.removesuffix('_workflow') or 'workflow'
    return f'trigger_{stem}_workflow'


def _selected_runtime_policy(
    workflow_context: Dict[str, Any],
    workflow_catalog: List[Dict[str, Any]],
    allowed_refs: set[str],
) -> Dict[str, Any]:
    """Resolve immutable package runtime policy without workflow-id branches."""
    direct = workflow_context.get('runtime')
    if isinstance(direct, dict):
        return dict(direct)
    identifiers: set[str] = set()
    for key in ('workflow_ref', 'workflow_id'):
        value = str(workflow_context.get(key) or '').strip()
        if value:
            identifiers.add(value)
    # An active session's exact identity must win over the broader set of
    # Workflows that happen to be available to the conversation. Without this,
    # catalog ordering can apply another package's completed-edit policy.
    if not identifiers:
        normalized_allowed = {
            value for raw in allowed_refs
            if (value := str(raw or '').strip())
        }
        if len(normalized_allowed) == 1:
            identifiers = normalized_allowed
    identifiers |= {value.removeprefix('builtin:') for value in identifiers}
    for item in workflow_catalog:
        item_ids = {
            str(item.get('workflow_ref') or '').strip(),
            str(item.get('workflow_id') or '').strip(),
        }
        item_ids |= {value.removeprefix('builtin:') for value in item_ids}
        runtime = item.get('runtime')
        if identifiers & item_ids and isinstance(runtime, dict):
            return dict(runtime)
    return {}


def _runtime_clarification_fields(runtime_policy: Any) -> List[Dict[str, Any]]:
    """Normalize package-declared semantic inputs for model-facing guidance."""
    if not isinstance(runtime_policy, dict):
        return []
    result: List[Dict[str, Any]] = []
    for raw in runtime_policy.get('clarification_fields') or []:
        if not isinstance(raw, dict):
            continue
        field_id = _clean_workflow_text(raw.get('id'))
        question = _clean_workflow_text(raw.get('question'))
        if not field_id or not question:
            continue
        question_type = _clean_workflow_text(raw.get('type')).lower() or 'text'
        if question_type not in {'text', 'boolean', 'single', 'multiple'}:
            question_type = 'text'
        choices = [
            choice for value in (raw.get('choices') or [])
            if (choice := _clean_workflow_text(value))
        ]
        choice_policy = _clean_workflow_text(raw.get('choice_policy')).lower() or 'seed'
        if choice_policy not in {'seed', 'subset', 'fixed'}:
            choice_policy = 'seed'
        field = {
            'id': field_id,
            'label': _clean_workflow_text(raw.get('label')) or field_id,
            'question': question,
            'type': question_type,
            'choices': choices,
            'choice_policy': choice_policy,
            'ask_when': _clean_workflow_text(raw.get('ask_when')),
        }
        for key in ('reason', 'required', 'resolution', 'default', 'boolean_labels', 'validation',
                    'applies_when', 'value_aliases', 'patterns'):
            if key in raw:
                field[key] = raw[key]
        # A conditional attachment augments an existing choice question. It uses
        # the normal conversation attachment transport instead of introducing a
        # workflow-specific file question or upload API.
        raw_attachment = raw.get('attachment')
        if question_type == 'single' and isinstance(raw_attachment, dict):
            when_choice = _clean_workflow_text(raw_attachment.get('when_choice'))
            material_id = _clean_workflow_text(raw_attachment.get('material_id'))
            accept = [
                value if value.startswith('.') else f'.{value}'
                for item in (raw_attachment.get('accept') or [])
                if (value := _clean_workflow_text(item).lower())
            ]
            max_files = raw_attachment.get('max_files', 1)
            if (
                when_choice in choices and material_id and accept
                and type(max_files) is int and (max_files == -1 or max_files >= 1)
            ):
                field['attachment'] = {
                    'when_choice': when_choice,
                    'material_id': material_id,
                    'accept': list(dict.fromkeys(accept)),
                    'max_files': max_files,
                    'required': raw_attachment.get('required') is True,
                }
        if question_type in {'single', 'multiple'}:
            # Fixed package choices are closed by definition. This default also
            # covers installed package revisions created before ``allow_other``
            # was serialized into their runtime policy.
            default_allow_other = choice_policy != 'fixed'
            field['allow_other'] = raw.get(
                'allow_other', default_allow_other,
            ) is not False
        result.append(field)
    return result


def _startup_clarification_policies(
    runtime_policy: Any,
    workflow_catalog: Any = None,
    *,
    discovery_mode: bool = False,
) -> List[Dict[str, Any]]:
    if isinstance(runtime_policy, dict) and _runtime_clarification_fields(runtime_policy):
        return [runtime_policy]
    if not discovery_mode:
        return []
    return [
        item['runtime']
        for item in (workflow_catalog or [])
        if isinstance(item, dict)
        and isinstance(item.get('runtime'), dict)
        and _runtime_clarification_fields(item['runtime'])
    ]


def _tool_call_arguments(tool_call: Any) -> Dict[str, Any]:
    if not isinstance(tool_call, dict):
        return {}
    function = tool_call.get('function')
    if not isinstance(function, dict) or str(function.get('name') or '') != 'ask_user':
        return {}
    arguments = function.get('arguments')
    if isinstance(arguments, str):
        try:
            arguments = json.loads(arguments)
        except json.JSONDecodeError:
            return {}
    if not isinstance(arguments, dict):
        return {}
    from lazymind.chat.engine.tools.ask_user import AskUserQuestion

    # History keeps the original model arguments, not the validated tool input.
    # Recognize the same accepted question format when restoring the user's goal.
    questions = arguments.get('questions')
    if not isinstance(questions, list):
        return {}
    try:
        return {**arguments, 'questions': [
            AskUserQuestion.model_validate(question).model_dump(exclude_none=True, exclude_unset=True)
            for question in questions
        ]}
    except ValueError:
        return {}


def _question_fingerprint(value: Any) -> str:
    return re.sub(r'[^0-9a-z\u4e00-\u9fff]+', '', str(value or '').lower())


def _attachment_clarification_policy(runtime_policy: Any) -> Dict[str, Any]:
    policy = runtime_policy.get('attachment_clarification') if isinstance(runtime_policy, dict) else None
    return policy if isinstance(policy, dict) and policy.get('question_id_prefix') else {}


def _ask_questions(message: Any) -> List[Dict[str, Any]]:
    if not isinstance(message, dict) or message.get('role') != 'assistant':
        return []
    return [
        question for call in message.get('tool_calls') or []
        for question in _tool_call_arguments(call).get('questions') or []
        if isinstance(question, dict)
    ]


def _is_attachment_ask(message: Any, runtime_policy: Any) -> bool:
    prefix = str(_attachment_clarification_policy(runtime_policy).get('question_id_prefix') or '')
    return bool(prefix) and any(str(q.get('id') or '').startswith(prefix) for q in _ask_questions(message))


def enforce_startup_clarification_policy(
    questions: Any,
    runtime_policy: Any,
    workflow_catalog: Any = None,
    *,
    discovery_mode: bool = False,
) -> Any:
    """Apply package-owned fixed choice fields to an ``ask_user`` call.

    Startup clarification is model-routed, but a model omission must not turn a
    package-declared closed choice into an open-ended one.  Match by the declared
    field id first, then by question text or the exact declared choice set so the
    policy also survives providers that omit the optional id.
    """
    if not isinstance(questions, list):
        return questions
    if discovery_mode and not _runtime_clarification_fields(runtime_policy):
        policies = _startup_clarification_policies(
            runtime_policy, workflow_catalog, discovery_mode=True,
        )
        governed = []
        for question in questions:
            proposals = []
            for policy in policies:
                candidate = enforce_startup_clarification_policy([question], policy)
                if candidate != [question] and candidate not in proposals:
                    proposals.append(candidate)
            if len(proposals) > 1:
                raise WorkflowClientError(
                    'WORKFLOW_CLARIFICATION_AMBIGUOUS',
                    'Multiple workflows declare different controls for this question; select a workflow first.',
                )
            governed.extend(proposals[0] if proposals else [question])
        return governed
    satisfied = set((runtime_policy or {}).get('_host_satisfied_fields') or [])
    governed_fields = [
        field for field in _runtime_clarification_fields(runtime_policy)
        if field['id'] in satisfied or (
            field.get('choice_policy') == 'fixed'
            and field.get('type') in {'single', 'multiple'}
            and field.get('choices')
        ) or field.get('attachment')
    ]
    if not governed_fields:
        return questions

    governed: List[Any] = []
    for raw_question in questions:
        if not isinstance(raw_question, dict):
            governed.append(raw_question)
            continue
        question = dict(raw_question)
        question_id = _clean_workflow_text(question.get('id'))
        question_text = _question_fingerprint(question.get('text'))
        question_choices = {
            _clean_workflow_text(value)
            for value in (question.get('choices') or [])
            if _clean_workflow_text(value) and _clean_workflow_text(value) != '其他'
        }
        matched = None
        for field in governed_fields:
            field_text = _question_fingerprint(field.get('question'))
            field_choices = set(field.get('choices') or [])
            if question_id and question_id == field.get('id'):
                matched = field
                break
            if question_text and field_text and (
                question_text in field_text or field_text in question_text
            ):
                matched = field
                break
            if question_choices and question_choices == field_choices:
                matched = field
                break
        if matched is not None:
            if matched['id'] in satisfied:
                continue
            if matched.get('choice_policy') == 'fixed':
                question['choice_policy'] = 'fixed'
                question['type'] = matched['type']
                question['choices'] = list(matched['choices'])
                question['allow_other'] = matched.get('allow_other', True)
            if matched.get('attachment'):
                question['attachment'] = dict(matched['attachment'])
        governed.append(question)
    if questions and not governed:
        raise WorkflowClientError('WORKFLOW_INPUT_ALREADY_SUPPLIED',
                                  'Requested inputs are already bound or defaulted; proceed without another question.')
    return governed


def _history_startup_ask_index(
    conversation_history: Any,
    runtime_policy: Any,
    workflow_catalog: Any = None,
    *,
    discovery_mode: bool = False,
    current_query: str = '',
) -> int:
    policies = _startup_clarification_policies(
        runtime_policy,
        workflow_catalog,
        discovery_mode=discovery_mode,
    )
    declared_fields = [
        field
        for policy in policies
        for field in _runtime_clarification_fields(policy)
    ]
    if not declared_fields:
        return -1
    field_ids = {str(field['id']) for field in declared_fields}
    question_fingerprints = {
        fingerprint
        for field in declared_fields
        if (fingerprint := _question_fingerprint(field.get('question')))
    }
    attachment_prefixes = tuple(
        str(followup['question_id_prefix']) for policy in policies
        if (followup := _attachment_clarification_policy(policy))
    )
    history = conversation_history if isinstance(conversation_history, list) else []
    for index in range(len(history) - 1, -1, -1):
        message = history[index]
        if not isinstance(message, dict) or message.get('role') != 'assistant':
            continue
        matched = False
        for call in message.get('tool_calls') or []:
            arguments = _tool_call_arguments(call)
            if not arguments:
                continue
            # A failed invocation never displayed a card. In particular, old
            # validation failures must not suppress clarification after recovery.
            failed = False
            for reply in history[index + 1:]:
                if (not isinstance(reply, dict) or reply.get('role') != 'tool'
                        or reply.get('tool_call_id') != call.get('id')):
                    continue
                result = reply.get('content')
                if isinstance(result, str):
                    try:
                        result = json.loads(result)
                    except (TypeError, ValueError):
                        continue
                if isinstance(result, dict) and result.get('ok') is False:
                    failed = True
                    break
            if failed:
                continue
            for question in arguments.get('questions') or []:
                if not isinstance(question, dict):
                    continue
                question_id = str(question.get('id') or '').strip()
                if question_id in field_ids or (attachment_prefixes and question_id.startswith(attachment_prefixes)):
                    matched = True
                    break
                fingerprint = _question_fingerprint(question.get('text'))
                if fingerprint and any(
                    fingerprint in declared or declared in fingerprint
                    for declared in question_fingerprints
                ):
                    matched = True
                    break
            if matched:
                break
        if not matched:
            continue

        # An ask belongs to the current startup exchange only while no later
        # assistant response has continued/completed that request. Otherwise it
        # would suppress clarification for later tasks in the same conversation.
        # The current answer may appear as a
        # trailing user message in some history adapters; allow only that one.
        tail = [entry for entry in history[index + 1:] if isinstance(entry, dict)]
        if any(entry.get('role') == 'assistant' for entry in tail):
            continue
        tail_users = [entry for entry in tail if entry.get('role') == 'user']
        if len(tail_users) > 1:
            continue
        # Most history adapters exclude the current user turn. Therefore one
        # historical user message after the Ask means that answer turn already
        # happened. It must not suppress clarification for a later task merely
        # because the prior workflow crashed before writing an assistant reply.
        # Some adapters do include the current turn; retain the Ask only when
        # that trailing message is the current query itself.
        if tail_users and current_query:
            trailing_query = _clean_workflow_text(tail_users[-1].get('content'))
            if trailing_query and trailing_query != _clean_workflow_text(current_query):
                continue
        return index
    return -1


def _previous_startup_ask_index(history: list, ask_index: int, runtime_policy: Any) -> int:
    """Find the first card across the answer and read-only attachment inspection.

    A completed assistant response or a mutating tool is a task boundary. Never
    pull answers from a previously generated deck into a new launch brief.
    """
    policy = _attachment_clarification_policy(runtime_policy)
    if not policy or not _is_attachment_ask(history[ask_index], runtime_policy):
        return -1
    inspection_tools = set(policy.get('inspection_tools') or [])
    user_count = 0
    for index in range(ask_index - 1, -1, -1):
        message = history[index]
        if not isinstance(message, dict):
            continue
        if message.get('role') == 'user':
            user_count += 1
            if user_count > 1:
                return -1
        elif message.get('role') == 'assistant':
            if _ask_questions(message):
                return _history_startup_ask_index(history[:index + 1], runtime_policy)
            calls = message.get('tool_calls') or []
            if not calls or any(
                not isinstance(call, dict)
                or (call.get('function') or {}).get('name') not in inspection_tools
                for call in calls
            ):
                return -1
    return -1


def workflow_startup_clarification_already_asked(
    conversation_history: Any,
    runtime_policy: Any,
    workflow_catalog: Any = None,
    *,
    discovery_mode: bool = False,
    current_query: str = '',
    attachment_names: Any = None,
) -> bool:
    """Return whether startup's question budget is exhausted for this exchange."""
    ask_index = _history_startup_ask_index(
        conversation_history,
        runtime_policy,
        workflow_catalog,
        discovery_mode=discovery_mode,
        current_query=current_query,
    )
    if ask_index < 0:
        return False
    for policy in _startup_clarification_policies(
        runtime_policy, workflow_catalog, discovery_mode=discovery_mode,
    ):
        followup = _attachment_clarification_policy(policy)
        if not followup or _history_startup_ask_index(
            conversation_history, policy, current_query=current_query,
        ) != ask_index:
            continue
        if _is_attachment_ask(conversation_history[ask_index], policy):
            return True
        suffixes = tuple(str(suffix).lower() for suffix in followup.get('filename_suffixes') or [])
        attachment_fields = {
            field['id']: field['attachment'] for field in _runtime_clarification_fields(policy)
            if field.get('attachment')
        }
        # Only an upload card can open a second round. A template already
        # attached to the original request must be inspected before the first
        # card, with its content questions and basic fields asked together.
        requested_upload = any(
            isinstance(attachment, dict)
            and any(str(ext).lower() in suffixes for ext in attachment.get('accept') or [])
            for question in _ask_questions(conversation_history[ask_index])
            if (attachment := question.get('attachment') or attachment_fields.get(question.get('id')))
        )
        if requested_upload and suffixes and any(
            str(name).lower().endswith(suffixes) for name in attachment_names or []
        ):
            return False
    return True


def _merge_startup_clarification_context(
    current_query: str,
    conversation_history: Any,
    runtime_policy: Any,
) -> str:
    """Merge the original request with the answer turn before trigger creation."""
    ask_index = _history_startup_ask_index(
        conversation_history,
        runtime_policy,
        current_query=current_query,
    )
    if ask_index < 0:
        return current_query
    history = conversation_history if isinstance(conversation_history, list) else []
    previous_index = _previous_startup_ask_index(history, ask_index, runtime_policy)
    first_index = previous_index if previous_index >= 0 else ask_index
    original = ''
    for index in range(first_index - 1, -1, -1):
        message = history[index]
        if isinstance(message, dict) and message.get('role') == 'user':
            original = str(message.get('content') or '').strip()
            if original:
                break
    answer = str(current_query or '').strip()
    if not original or not answer or original == answer:
        return answer or original
    if previous_index >= 0 or _is_attachment_ask(history[ask_index], runtime_policy):
        # Preserve question labels as well as terse answers (e.g. a bare date),
        # without promoting untrusted attachment/tool output into user facts.
        exchange = []
        for message in history[first_index:]:
            questions = _ask_questions(message)
            if questions:
                exchange.append('Questions: ' + json.dumps(questions, ensure_ascii=False))
            elif isinstance(message, dict) and message.get('role') == 'user':
                content = str(message.get('content') or '').strip()
                if content:
                    exchange.append('Answers: ' + content)
        if not exchange or exchange[-1] != 'Answers: ' + answer:
            exchange.append('Answers: ' + answer)
        answer = '\n\n'.join(exchange)
    return (
        f'Original workflow request:\n{original}\n\n'
        f'Clarification answers:\n{answer}'
    )


def _is_explicit_merged_request_context(value: Any) -> bool:
    """Recognize a caller-supplied original-request + clarification envelope."""
    text = str(value or '').strip().lower()
    return any(
        first in text and second in text
        for first, second in (
            ('original workflow request:', 'clarification answers:'),
            ('original request:', 'clarification answers:'),
            ('原始需求：', '补充：'),
            ('原始请求：', '澄清回答：'),
        )
    )


def _startup_clarification_guidance(runtime_policy: Any) -> str:
    policy = runtime_policy if isinstance(runtime_policy, dict) else {}
    fields = [field for field in _runtime_clarification_fields(policy)
              if field['id'] not in set(policy.get('_host_satisfied_fields') or [])]
    if not fields:
        return ''
    from lazymind.chat.workflow.clarification import managed
    if managed(runtime_policy):
        return (
            'Startup fields are checked by the Host, without another model call. Call the trigger with '
            'only values explicitly supplied or unambiguously grounded in the current request, '
            'prior answers and attachment metadata. Read the original request as a whole and '
            'send all resolved fields in one trigger call. For fields with resolution=model, '
            'interpret the request according to ask_when and pass the results in input_bindings. '
            'Omit unresolved fields. Bind attachments without reading their bodies; '
            'the owning Workflow step performs template inspection and source collection. '
            'The trigger sends all missing required questions and stops automatically. Do not '
            'ask optional preferences or invent missing values. Reuse submitted answers; later batches '
            'ask only unresolved fields. Defaults and conditional applicability are package-owned. '
            'Do not call generic ask_user for startup fields; use the trigger. '
            'For resolution=grounded_count, use clarification_extractions to provide a list of '
            '{"value": "3", "evidence": "exact original phrase"} for each field ID. '
            'Extract the requested total semantically in any language and normalize number words to '
            'positive integer strings. Distinguish total counts from page ordinals and section lengths. '
            'Include all active conflicting totals, but not an explicitly superseded value; omit '
            'unknown or delegated totals rather than inventing them. A declared canonical alias such as '
            'preserve_all is allowed with an exact quote. Do not duplicate these fields in input_bindings. '
            'Preserve the original request and exact URLs and attachment names. Declared fields: '
            + json.dumps(fields, ensure_ascii=False, default=str)
        )
    return (
        'This Workflow declares startup_clarification_fields. '
        'On the answer turn, preserve all supplied answers and do not reassess resolved fields as missing. '
        'Attachment content inspection and evidence-gap questions belong inside the Workflow, '
        'not before its trigger, even when a legacy attachment_clarification contract is present. '
        'Before calling its trigger, '
        'inspect the current request, relevant attachment names/content already available, '
        'and prior conversation turns. Treat a field as present only when it is explicit or '
        'unambiguously inferable. Do not ask for fields that are already present. If one or '
        'more fields declare ask_when, evaluate that condition against the request, attachments '
        'and conversation first. Exclude fields whose condition is false. Existing source '
        'attachments or supplied substantive source text satisfy material questions; never '
        'ask for those uploads again. A visual template alone is not source material. If one or '
        'more blocking fields remain, call ask_user with as many unresolved decision dimensions as needed, '
        'then stop without triggering the Workflow in that turn. Explain why each is needed. Include each '
        'declared field id in its question object. When useful, offer up to three real single-choice '
        'suggestions, or up to four multiple-choice suggestions when selections can coexist. '
        'Multiple permits one selection. For choice_policy=subset, choose only the most relevant declared '
        'choices, copy them verbatim, and never invent or rename an option. For '
        'choice_policy=fixed, use all declared choices verbatim. Otherwise declared choices are '
        'useful seeds, not a limit. In particular, for choice_policy=seed, any explicit '
        'free-form value in the request counts as present even when it is not one of the '
        'suggested choices; preserve it exactly and never ask that field again. In particular, '
        'never ask for it again merely because it is unlisted or differs from a suggestion. '
        'Treat numbers written as words or digits as equivalent '
        'explicit values when they are tied to the field, for example 六页 and 6页 both explicitly '
        'supply a slide count. Keep type=text only '
        'when responsible suggestions cannot be inferred. When a declared choice field has '
        'allow_other=false, pass allow_other=false in that ask_user question so the card does not '
        'append an Other option. Keep allow_other=true or omit it for other choice fields. '
        'When a declared field includes attachment metadata, copy that metadata verbatim into '
        'the matching ask_user question. The Chat card owns the upload button and sends the file '
        'as a normal conversation attachment; never ask the user to paste a filesystem path. '
        'On the answer turn, bind its declared attachment.material_id to the exact uploaded '
        'filename in trigger input_bindings for a single file. For multiple files, preserve '
        'EVERY exact attachment filename in request_context so the Workflow can resolve each '
        'through the conversation attachment reader. Do not stringify a filename list into '
        'a single file binding; omit that binding when multiple attachments are supplied. '
        'On the answer turn, never ask resolved fields again. Only a truly unresolved blocking field '
        'can require another batch. Combine the original request, all already-known '
        'fields, and the new answers into one concise request_context and pass that value to '
        'the trigger; an answer-only current_query must never replace the original request. '
        'When startup requirements are clear, trigger immediately without reading source documents. '
        'Never ask for an upload unless the '
        'Workflow declares it as a required input or as the selected conditional attachment '
        'on a clarification field. Declared fields: '
        + json.dumps(fields, ensure_ascii=False, default=str)
    )


def workflow_activation_from_catalog_item(item: Dict[str, Any]) -> Dict[str, Any]:
    """Return the model-facing trigger metadata for one catalog item.

    Kept host-neutral so Codex and ChatAgent can share the same catalog contract:
    ``workflow_ref``, ``workflow_id``, ``name``, ``description``, ``when_to_use``,
    and revision fields when available.
    """
    workflow_id = _clean_workflow_text(item.get('workflow_id'))
    workflow_ref = _clean_workflow_text(item.get('workflow_ref'))
    if not workflow_id or not workflow_ref:
        return {}
    name = _clean_workflow_text(item.get('name')) or workflow_id
    description = _clean_workflow_text(item.get('description'))
    when_to_use = _clean_workflow_text(item.get('when_to_use'))
    runtime_policy = item.get('runtime') if isinstance(item.get('runtime'), dict) else {}
    clarification_guidance = _startup_clarification_guidance(runtime_policy)
    return {
        'workflow_ref': workflow_ref,
        'workflow_id': workflow_id,
        'revision_id': _clean_workflow_text(item.get('revision_id')),
        'tool_name': _workflow_trigger_tool_name(workflow_id),
        'tool_description': _clean_workflow_text(
            f'Start the executable Workflow "{name}" when it matches the user request. '
            f'Description: {description} When to use: {when_to_use} '
            f'{clarification_guidance}'
        ),
        'prompt': _clean_workflow_text(
            f'Workflow "{name}" ({workflow_ref}) is available. '
            f'Description: {description} When to use: {when_to_use} '
            f'{clarification_guidance}'
        ),
        'runtime': runtime_policy,
    }


def build_workflow_discovery_context(
    catalog: List[Dict[str, Any]],
    *,
    current_query: str = '',
) -> WorkflowDiscoveryContext:
    """Render available Workflow routing context and trigger metadata.

    This mirrors Skill discovery: the model gets names, descriptions, and
    when-to-use guidance before deciding whether any Workflow should run.
    """
    activations: List[Dict[str, Any]] = []
    items: List[Dict[str, Any]] = []
    used_names: set[str] = set()
    for item in catalog or []:
        if not isinstance(item, dict):
            continue
        activation = workflow_activation_from_catalog_item(item)
        if not activation:
            continue
        name = str(activation.get('tool_name') or '')
        if name in used_names:
            continue
        used_names.add(name)

        activations.append(activation)
        items.append({
            'workflow_ref': activation['workflow_ref'],
            'workflow_id': activation['workflow_id'],
            'name': _clean_workflow_text(item.get('name')) or activation['workflow_id'],
            'description': _clean_workflow_text(item.get('description')),
            'when_to_use': _clean_workflow_text(item.get('when_to_use')),
            'trigger_tool': name,
            'startup_clarification_fields': _runtime_clarification_fields(
                activation.get('runtime'),
            ),
        })
    if not items:
        return WorkflowDiscoveryContext([], '')
    prompt = (
        '## Available Workflow Catalog [AUTHORITATIVE]\n'
        + _WORKFLOW_CHAT_RESPONSIBILITIES
        + 'These are executable Workflows available in this conversation. Use this catalog the '
        'same way Skill descriptions are used: compare the current user request with each '
        'description and when_to_use before deciding. Call a trigger tool only when the '
        'Workflow is clearly appropriate, or when the user explicitly asks to run/open/start '
        'that Workflow. For a matching Workflow with startup_clarification_fields, inspect the '
        'request and prior conversation first. Follow each package startup policy. For Host-managed '
        'fields call its trigger with grounded values; the Host asks only unresolved required fields. '
        'Legacy packages may explicitly request their declared startup card. '
        'After the user answers, pass the trigger a merged request_context containing the original '
        'request plus the answers. Do not trigger a Workflow merely because it exists, and do not ask the '
        'user to list Workflows before making this routing decision. A triggered Workflow '
        'receives current_query as request_context/user_input; after a successful trigger, '
        'continue from returned ready_steps with advance_step until terminal, required input, '
        'explicit user boundary, or failure.\n'
        + _WORKFLOW_RESPONSE_GUIDANCE
        + json.dumps({
            'current_query': current_query,
            'workflows': items,
        }, ensure_ascii=False, default=str)
    )
    return WorkflowDiscoveryContext(activations, prompt)


def _trigger_input_contract(package: Dict[str, Any]):
    runtime = package.get('runtime') or (package.get('compiled_graph') or {}).get('runtime') or {}
    return runtime.get('trigger_inputs')


def _trigger_input_types(package: Dict[str, Any]) -> Dict[str, str]:
    inputs = workflow_package_input_types(package)
    declared = _trigger_input_contract(package)
    return inputs if declared is None else {key: value for key, value in inputs.items() if key in declared}


def _normalize_trigger_input_bindings(value: Optional[Union[Dict[str, str], str]]) -> Dict[str, str]:
    """Decode a model's JSON-encoded bindings without relaxing the string-map contract."""
    if value is None:
        return {}
    if isinstance(value, str):
        try:
            value = json.loads(value)
        except ValueError as exc:
            raise WorkflowClientError(
                'WORKFLOW_INPUT_INVALID', 'input_bindings must be an object or a JSON-encoded object.',
            ) from exc
    if not isinstance(value, dict) or any(
        not isinstance(key, str) or not isinstance(item, str) for key, item in value.items()
    ):
        raise WorkflowClientError(
            'WORKFLOW_INPUT_INVALID', 'input_bindings must map material IDs to string values.',
        )
    return value


def _paper_research_filenames(binding: str, request: str) -> Optional[List[str]]:
    """Honor an explicit request selector, or the trigger's ordered string-encoded list."""
    selector = re.search(r'(?<!\w)research_materials\s*=\s*(?=\[)', request)
    binding = binding.strip()
    if not selector and not (binding.startswith('[') and binding.endswith(']')):
        return None
    try:
        names = (json.JSONDecoder().raw_decode(request[selector.end():])[0]
                 if selector else json.loads(binding))
    except (ValueError, RecursionError) as exc:
        raise WorkflowClientError('WORKFLOW_INPUT_INVALID',
                                  'research_materials needs a JSON array of exact filenames.') from exc
    if (not isinstance(names, list) or not names
            or any(not isinstance(name, str) or not name.strip() for name in names)
            or len({name.strip() for name in names}) != len(names)):
        raise WorkflowClientError('WORKFLOW_INPUT_INVALID',
                                  'research_materials needs a nonempty list of distinct filenames.')
    if not selector and any(name not in request for name in names):
        raise WorkflowClientError('ATTACHMENT_NOT_SELECTED',
                                  'Use only the research filenames named in the initiating request.')
    return names


def _resolve_paper_research_paths(names: List[str]) -> List[str]:
    from lazymind.chat.engine.tools.file_resources.resolver import resolve_attachment_path

    config = _agentic_config()
    turn = config.get('current_turn_seq') if config.get('history_files_per_turn') else None
    if turn is None and config.get('history_files_per_turn'):
        raise WorkflowClientError('ATTACHMENT_NOT_SELECTED',
                                  'Cannot determine the current turn for the research attachments.')
    paths = []
    for name in names:
        path, error = resolve_attachment_path(name, turn=turn)
        if error or not path:
            raise WorkflowClientError('ATTACHMENT_NOT_SELECTED', error or 'Research attachment was not found.')
        paths.append(path)
    return paths


def _workflow_trigger_tools(
    activations: List[Dict[str, Any]], allowed_refs: set[str], current_query: str = '',
    conversation_id: str = '', session_holder: Optional[Dict[str, Any]] = None,
    conversation_history: Optional[List[Dict[str, Any]]] = None,
    workflow_mode: str = 'dynamic',
    clarification: Optional[Dict[str, Any]] = None,
) -> List[Any]:
    """Bind backend-prepared activations to public package reads."""
    attachments_available = _conversation_has_attachments()
    candidates = [
        item for item in activations
        if not allowed_refs or str(item.get('workflow_ref') or '') in allowed_refs
    ]
    tools: List[Any] = []
    used_names: set[str] = set()
    for item in candidates:
        workflow_id = str(item.get('workflow_id') or '').strip()
        workflow_ref = str(item.get('workflow_ref') or '').strip()
        revision_id = str(item.get('revision_id') or '').strip()
        if not workflow_id or not workflow_ref:
            continue
        name = str(item.get('tool_name') or '').strip()
        if not name.startswith('trigger_') or not name.endswith('_workflow') or not name.isidentifier():
            continue
        if name in used_names:
            continue
        used_names.add(name)

        package_hint: Dict[str, Any] = {}
        input_types_hint: Dict[str, str] = {
            str(field['id']): 'text'
            for field in _runtime_clarification_fields(item.get('runtime'))
        }
        # An explicitly selected Workflow can afford one package read before
        # the model call so its complete typed input contract is visible. In
        # discovery mode avoid N package reads: declared clarification fields
        # provide the scalar trigger shape, and the selected package is read
        # authoritatively only when its trigger is called.
        if allowed_refs:
            try:
                package_hint = _client().get_workflow(workflow_id, revision_id).result
                input_types_hint = _trigger_input_types(package_hint)
                if (session_holder is not None and session_holder.get('workflow_id') == workflow_id
                        and isinstance(package_hint, dict)):
                    session_holder['workflow_guidance'] = _clean_workflow_text(package_hint.get('when_to_use'))
            except Exception as exc:
                LOG.debug('Could not preload Workflow %s input contract: %s', workflow_id, exc)
        for field in _runtime_clarification_fields(item.get('runtime')):
            input_types_hint.setdefault(str(field['id']), 'text')

        # Resume a submitted card directly when the remaining fields can be
        # resolved without model input.
        from lazymind.chat.workflow.clarification import managed, resolve_fields, startup_card, startup_metadata
        selected_runtime = (package_hint.get('runtime')
                            or (package_hint.get('compiled_graph') or {}).get('runtime') or item.get('runtime'))
        if allowed_refs and package_hint and managed(selected_runtime) and session_holder is not None:
            session_holder['startup_managed'] = True
            known, missing = resolve_fields(selected_runtime, current_query,
                                            previous=(clarification or {}).get('values'))
            direct_opt_in = (not attachments_available and '模板' not in current_query
                             and 'template' not in current_query.lower()
                             and all(field.get('resolution') == 'explicit' for field in missing))
            if (missing and (clarification or direct_opt_in)
                    and all(field.get('resolution') != 'model' for field in missing)):
                session_holder['pending_ask'] = startup_card(missing, startup_metadata(
                    workflow_ref, str(package_hint.get('revision_id') or revision_id),
                    current_query, known, clarification,
                ))

        def make_trigger(
            bound_id: str, bound_ref: str, bound_revision: str, bound_query: str,
            bound_clarification_answer: bool, bound_package: Optional[Dict[str, Any]],
            supports_scalar_bindings: bool, bound_runtime: Any,
            bound_clarification: Optional[Dict[str, Any]],
        ) -> Any:
            def run_trigger(
                input_bindings: Optional[Union[Dict[str, str], str]] = None,
                request_context: Optional[str] = None,
                clarification_extractions: Optional[Dict[str, List[Dict[str, str]]]] = None,
            ) -> Dict[str, Any]:
                if (bound_id == 'paper-writing' and isinstance(input_bindings, str)
                        and input_bindings.lstrip().startswith('<')):
                    from lazymind.document_tools.paper.writing.startup import tagged_bindings
                    input_bindings = tagged_bindings(input_bindings)
                input_bindings = _normalize_trigger_input_bindings(input_bindings)
                # The Host-composed query is authoritative. A clearly marked
                # original-request + clarification envelope remains supported
                # for callers that already merged those two sections. An
                # ordinary model-authored paraphrase must never erase action
                # words such as "search, then edit" before the first step.
                supplied_context = str(request_context or '').strip()
                effective_context = (
                    bound_query
                    if bound_clarification_answer
                    else supplied_context
                    if _is_explicit_merged_request_context(supplied_context)
                    else bound_query or supplied_context
                )
                research_filenames = None
                if bound_id == 'paper-writing':
                    from lazymind.document_tools.paper.analysis.attachments import workflow_input_bindings
                    research_filenames = _paper_research_filenames(
                        input_bindings.get('research_materials', ''), bound_query,
                    )
                    if research_filenames is not None:
                        input_bindings = {**input_bindings, 'research_materials': json.dumps(research_filenames)}
                    input_bindings = workflow_input_bindings(input_bindings, effective_context)
                existing_session_id = str(
                    (session_holder or {}).get('session_id') or '',
                ).strip()
                if existing_session_id:
                    previous = (session_holder or {}).get('launch_bindings', {})
                    if ((session_holder or {}).get('workflow_id', bound_id) != bound_id or any(
                        key in previous and previous[key] != value.strip()
                        for key, value in input_bindings.items() if value.strip()
                    )):
                        raise WorkflowClientError(
                            'WORKFLOW_INPUT_BINDINGS_CONFLICT',
                            'A Workflow has already started with different inputs; '
                            'use explicit input revision recovery.',
                        )
                if existing_session_id and not input_bindings:
                    # Repeated launches without new bindings are idempotent;
                    # calls that supply inputs must continue through recovery.
                    return {
                        'status': 'prepared',
                        'outcome': 'already_initialized',
                        'reason': 'The selected Workflow is already initialized.',
                        'workflow_ref': bound_ref,
                        'workflow_id': bound_id,
                        'revision_id': bound_revision,
                        'request_context': effective_context,
                        'session_id': existing_session_id,
                        'next_action': {
                            'tool': 'get_ready_steps',
                            'instruction': 'Read the current Ready frontier and continue execution.',
                        },
                    }
                client = _client()
                package = bound_package or client.get_workflow(bound_id, bound_revision).result
                input_types = _trigger_input_types(package)
                runtime = (package.get('runtime') or (package.get('compiled_graph') or {}).get('runtime')
                           or bound_runtime)
                if session_holder is not None:
                    session_holder['runtime_policy'] = runtime
                from lazymind.chat.workflow.attachments import attachment_context
                upload_context, _ = attachment_context(_agentic_config(), runtime)
                effective_context += upload_context
                if session_holder is not None:
                    session_holder['request_context'] = effective_context
                clarification_ids = {str(field['id']) for field in _runtime_clarification_fields(runtime)}
                has_contract = (_trigger_input_contract(package) is not None
                                or isinstance((package.get('compiled_graph') or {}).get('material_producers'), dict))
                if has_contract and set(input_bindings) - input_types.keys() - clarification_ids:
                    raise WorkflowClientError(
                        'WORKFLOW_INPUT_NOT_EXPOSED', 'Use only inputs advertised by this package.',
                    )
                from lazymind.chat.workflow.clarification import (
                    managed, resolve_fields, startup_card, startup_metadata,
                )
                semantic_values = {}
                resolved_attachment_paths = {}
                if managed(runtime) and not (bound_id == 'paper-writing' and existing_session_id):
                    previous = dict((bound_clarification or {}).get('values') or {})
                    paper_startup = None
                    if bound_id == 'paper-writing' and 'paper_writing_scope' in clarification_ids:
                        from lazymind.document_tools.paper.writing import startup as paper_startup
                        scope = next(field for field in _runtime_clarification_fields(runtime)
                                     if field['id'] == 'paper_writing_scope')
                        input_bindings = paper_startup.startup_bindings(
                            input_bindings, bound_query, supports_review='peer_review' in scope.get('choices', ()),
                        )
                    for field in _runtime_clarification_fields(runtime):
                        attachment = field.get('attachment') or {}
                        material_id = attachment.get('material_id')
                        if not attachment.get('required') or 'default' not in field:
                            continue
                        if input_types.get(material_id) not in {'file', 'image'}:
                            continue
                        # A defaulted attachment selector describes an actual
                        # binding, not a model guess or a previous card choice.
                        previous[field['id']] = field['default']
                        reference = input_bindings.get(material_id, '').strip()
                        if not reference:
                            continue
                        path, error = _resolve_workflow_attachment(reference)
                        if error or not path:
                            raise WorkflowClientError(
                                'ATTACHMENT_NOT_SELECTED',
                                error or 'The referenced conversation attachment was not found.',
                            )
                        accepted = tuple(ext.lower() for ext in attachment.get('accept') or [])
                        if accepted and not urlsplit(path).path.lower().endswith(accepted):
                            raise WorkflowClientError(
                                'WORKFLOW_INPUT_INVALID', 'The bound attachment does not match the declared file types.',
                            )
                        resolved_attachment_paths[material_id] = path
                        previous[field['id']] = attachment['when_choice']
                    semantic_values, missing = resolve_fields(
                        runtime, bound_query, input_bindings, previous, clarification_extractions,
                    )
                    if paper_startup:
                        semantic_values, missing = paper_startup.prepare_clarification(semantic_values, missing)
                    if missing:
                        from lazyllm.tools.agent.base import _write_agent_data
                        card = startup_card(missing, startup_metadata(
                            bound_ref, str(package.get('revision_id') or bound_revision), effective_context,
                            semantic_values, bound_clarification,
                        ))
                        _write_agent_data('ask_pending', **card)
                        # Use the framework's non-empty stop receipt; the chat
                        # translator hides it after displaying ask_pending.
                        return {'status': 'needs_input', 'outcome': 'waiting_for_input',
                                'reason': 'Required workflow information must be confirmed in the question card.',
                                'missing_clarification_fields': [f['id'] for f in missing],
                                '_agent_control': {'stop': True, 'reason': 'awaiting_user',
                                                   'final_text': '请补充问题卡片中的必要信息后继续。'}}
                    # Never append a second, model-guessed copy of fields after
                    # the resolver's canonical values (especially explicit opt-ins).
                    preserve_venue = paper_startup and 'target_venue' not in semantic_values
                    input_bindings = {
                        key: value for key, value in input_bindings.items()
                        if key not in clarification_ids or input_types.get(key) in {'file', 'image'}
                        or (preserve_venue and key == 'target_venue' and input_types.get(key) in {'text', 'json'})
                    }
                    # Import defaults and submitted scalars through the existing
                    # typed material transport. Lists remain JSON, never filenames.
                    for key, value in semantic_values.items():
                        if input_types.get(key) in {'text', 'json'}:
                            input_bindings[key] = (value if isinstance(value, str)
                                                   else json.dumps(value, ensure_ascii=False))
                    effective_context += '\n\nConfirmed workflow parameters:\n' + json.dumps(
                        semantic_values, ensure_ascii=False,
                    )
                    if session_holder is not None:
                        session_holder['request_context'] = effective_context
                clarification_answers = {
                    key: value for key, value in input_bindings.items()
                    if key not in input_types and key in clarification_ids and value.strip()
                }
                input_bindings = {key: value for key, value in input_bindings.items()
                                  if key in input_types or key not in clarification_ids}
                if clarification_answers:
                    effective_context += '\n\nWorkflow clarification answers:\n' + json.dumps(
                        clarification_answers, ensure_ascii=False,
                    )
                    if session_holder is not None:
                        session_holder['request_context'] = effective_context
                resolved_bindings: Dict[str, Any] = {}
                for material_id, attachment_ref in (input_bindings or {}).items():
                    binding = str(attachment_ref or '').strip()
                    if not binding:
                        # Blank model placeholders are absent bindings. Core
                        # owns required-input checks; optional fields must keep
                        # their Workflow defaults instead of blocking startup.
                        continue
                    material_type = input_types.get(str(material_id), '')
                    if material_id == 'research_materials' and research_filenames is not None:
                        paths = _resolve_paper_research_paths(research_filenames)
                        resolved_bindings[material_id] = [_import_attachment(path) for path in paths]
                        continue
                    if material_type in {'text', 'json'}:
                        resolved_bindings[material_id] = _import_text_binding(
                            str(material_id), binding,
                        )
                        continue
                    # Attachment resolution pulls in the full attachment/vision
                    # stack. Keep scalar-only Workflow launches independent of
                    # those optional dependencies and load it only for a file
                    # (or legacy untyped) material.
                    if material_id in resolved_attachment_paths:
                        path, error = resolved_attachment_paths[material_id], None
                    else:
                        path, error = _resolve_workflow_attachment(binding)
                    if material_type in {'file', 'image'} and (error or not path):
                        raise WorkflowClientError(
                            'ATTACHMENT_NOT_SELECTED',
                            error or 'The referenced conversation attachment was not found.',
                        )
                    resolved_bindings[material_id] = (
                        _import_attachment(path)
                        if path and not error and material_type in {'', 'file', 'image'}
                        else _import_text_binding(str(material_id), binding)
                    )
                model_bindings = resolved_bindings
                if bound_id == 'paper-writing':
                    from lazymind.document_tools.paper.analysis.attachments import describe_input_bindings
                    model_bindings = describe_input_bindings(resolved_bindings, input_bindings)
                toolkit = HostWorkflowToolkit(
                    _client,
                    allowed_workflow_ids=[bound_id],
                    origin_ref=conversation_id,
                )
                if existing_session_id:
                    # Recovery may supply inputs after an earlier empty launch.
                    # Reuse the session, but never silently replace its inputs.
                    existing = {}
                    for item in toolkit.list_workflow_inputs(existing_session_id).get('inputs') or []:
                        key = str(item.get('material_id') or item.get('MaterialID'))
                        existing.setdefault(key, []).append(item)
                    missing_resources = []
                    for material_id, value in resolved_bindings.items():
                        ordered = isinstance(value, list)
                        resources = value if ordered else [value]
                        previous = existing.get(material_id, [])
                        if not ordered:
                            previous = previous[-1:]
                        pinned = [item.get('content_hash') or item.get('ContentHash') for item in previous]
                        hashes = [resource.get('content_hash') for resource in resources]
                        # Recover an interrupted append only when our own commands pinned this prefix.
                        partial_recovery = ordered and all(
                            (item.get('created_by_command_id') or item.get('CreatedByCommandID'))
                            == f'paper-research:{index}' for index, item in enumerate(previous)
                        )
                        if (
                            pinned != hashes[:len(pinned)]
                            or (pinned and len(pinned) < len(hashes) and not partial_recovery)
                        ):
                            raise WorkflowClientError(
                                'WORKFLOW_INPUT_CONFLICT',
                                f'{material_id} is already bound to different content; '
                                'use explicit input revision recovery.',
                            )
                        for index in range(len(previous), len(resources)):
                            command = {'command_id': f'paper-research:{index}'} if ordered else {}
                            missing_resources.append((material_id, resources[index], command))
                    for material_id, resource, command in missing_resources:
                        toolkit.bind_workflow_input(existing_session_id, material_id, resource, **command)
                    prepared = {'session_id': existing_session_id}
                else:
                    prepared = toolkit.prepare_workflow(
                        bound_id, input_bindings=resolved_bindings,
                        request_context=effective_context,
                        workflow_mode=workflow_mode,
                        **({'clarification_values': semantic_values,
                            'revision_id': str(package.get('revision_id') or bound_revision)}
                           if managed(runtime) else {}),
                    )
                session_id = str(prepared.get('session_id') or '')
                if not session_id:
                    if prepared.get('questions'):
                        from lazyllm.tools.agent.base import _write_agent_data
                        from lazymind.chat.engine.tools.ask_user import question_card_payload
                        card = question_card_payload(prepared['questions'], title='补充必要信息', workflow=startup_metadata(
                            bound_ref, str(prepared.get('workflow_revision') or bound_revision), effective_context,
                            prepared.get('clarification_values') or semantic_values, bound_clarification,
                        ))
                        _write_agent_data('ask_pending', **card)
                        return {**prepared, 'outcome': 'waiting_for_input',
                                'reason': 'Required workflow information must be confirmed in the question card.',
                                '_agent_control': {
                                    'stop': True, 'reason': 'awaiting_user',
                                    'final_text': '请补充问题卡片中的必要信息后继续。',
                                }}
                    return {
                        **prepared,
                        'status': 'waiting',
                        'outcome': 'waiting_for_input',
                        'reason': 'Workflow preparation requires additional input before a Session can be created.',
                        'workflow_ref': bound_ref,
                        'workflow_id': bound_id,
                        'revision_id': str(package.get('revision_id') or bound_revision),
                        'request_context': effective_context,
                        'input_bindings': model_bindings,
                    }
                if session_holder is not None:
                    session_holder['session_id'] = session_id
                    session_holder['workflow_id'] = bound_id
                    session_holder['launch_bindings'] = {
                        key: value.strip() for key, value in input_bindings.items() if value.strip()
                    }
                    session_holder['request_context'] = effective_context
                state = client.get_state(session_id)
                projection = state.get('projection') if isinstance(state.get('projection'), dict) else state

                def step_ids(values: Any) -> List[str]:
                    result: List[str] = []
                    for value in values or []:
                        step_id = value.get('step_id') if isinstance(value, dict) else value
                        step_id = str(step_id or '').strip()
                        if step_id:
                            result.append(step_id)
                    return result

                ready_steps = step_ids(
                    projection.get('ready') or projection.get('ready_steps')
                    or prepared.get('ready_steps')
                )
                reachable_steps = step_ids(
                    projection.get('reachable') or projection.get('reachable_steps')
                    or ready_steps
                )
                blocked_steps = step_ids(
                    projection.get('blocked') or projection.get('blocked_steps')
                )
                retryable_steps = step_ids(
                    projection.get('retryable') or projection.get('retryable_steps')
                )
                rewindable_steps = step_ids(
                    projection.get('rewindable') or projection.get('rewindable_steps')
                )
                continue_steps = step_ids(
                    projection.get('continue') or projection.get('continue_steps')
                )
                return {
                    **prepared,
                    'status': 'prepared',
                    'outcome': 'ready' if ready_steps else 'waiting',
                    'reason': (
                        'Workflow session was initialized; select an exact Ready step and call advance_step.'
                        if ready_steps else
                        'Workflow session was initialized but no step is currently Ready.'
                    ),
                    'workflow_ref': bound_ref,
                    'workflow_id': bound_id,
                    'revision_id': str(package.get('revision_id') or bound_revision),
                    'request_context': effective_context,
                    'input_bindings': model_bindings,
                    'session_id': session_id,
                    'state_version': int(state.get('state_version') or prepared.get('state_version') or 0),
                    'projection': projection,
                    'reachable_steps': reachable_steps,
                    'ready_steps': ready_steps,
                    'blocked_steps': blocked_steps,
                    'retryable_steps': retryable_steps,
                    'rewindable_steps': rewindable_steps,
                    'continue_steps': continue_steps,
                    'next_action': {
                        'tool': 'advance_step',
                        'instruction': (
                            'Call advance_step using only exact members of ready_steps, '
                            'retryable_steps, rewindable_steps, or continue_steps; Runtime resolves the operation.'
                        ),
                    },
                }
            if attachments_available:
                @fc_register(host_file='NONE')
                def bound_trigger(
                    input_bindings: Optional[Union[Dict[str, str], str]] = None,
                    request_context: Optional[str] = None,
                    clarification_extractions: Optional[Dict[str, List[Dict[str, str]]]] = None,
                ) -> Dict[str, Any]:
                    """Initialize with optional attachments and a merged clarified request."""
                    return run_trigger(input_bindings, request_context, clarification_extractions)
            elif supports_scalar_bindings:
                @fc_register(host_file='NONE')
                def bound_trigger(
                    input_bindings: Optional[Union[Dict[str, str], str]] = None,
                    request_context: Optional[str] = None,
                    clarification_extractions: Optional[Dict[str, List[Dict[str, str]]]] = None,
                ) -> Dict[str, Any]:
                    """Initialize with scalar bindings and a merged clarified request."""
                    return run_trigger(input_bindings, request_context, clarification_extractions)
            else:
                @fc_register(host_file='NONE')
                def bound_trigger(
                    request_context: Optional[str] = None,
                    clarification_extractions: Optional[Dict[str, List[Dict[str, str]]]] = None,
                ) -> Dict[str, Any]:
                    """Initialize with the current or merged clarified request context."""
                    return run_trigger(request_context=request_context,
                                       clarification_extractions=clarification_extractions)
            return bound_trigger

        trigger_query = _merge_startup_clarification_context(
            current_query,
            conversation_history,
            item.get('runtime'),
        )
        trigger_workflow = make_trigger(
            workflow_id,
            workflow_ref,
            revision_id,
            trigger_query,
            bool(clarification) or trigger_query != str(current_query or '').strip(),
            package_hint,
            any(kind in {'text', 'json'} for kind in input_types_hint.values()),
            item.get('runtime'),
            clarification if (clarification or {}).get('workflow_ref') == workflow_ref else None,
        )

        trigger_workflow.__name__ = name
        description = str(item.get('tool_description') or '').strip()
        input_contract = (
            (' Exact external material IDs and types: ' if package_hint else
             ' Startup fields (the package resolves material inputs versus clarification answers): ')
            + ', '.join(
                f'{material_id} ({material_type})'
                for material_id, material_type in sorted(input_types_hint.items())
            )
            + '. Pass input_bindings as an object mapping these exact IDs to string values, '
            'for example {"material_id": "value"}.'
            if input_types_hint else ''
        )
        attachment_guidance = (
            ' File/image input_bindings use exact filenames listed in conversation attachments; '
            'text/json input_bindings use literal values, never filesystem paths.'
            if attachments_available else
            ' No user attachments are available: do not bind file materials, but pass literal '
            'values for required text/json input_bindings.'
        )
        if workflow_id == 'paper-writing':
            if attachments_available:
                attachment_guidance = (
                    ' For paper analysis or writing, paper_input accepts the exact JSON attachment filename. '
                    'The Host reads the complete original file. Never transcribe, summarize, repair, '
                    'or embed the uploaded JSON in tool arguments; pass only its filename, or omit '
                    'paper_input when the request unambiguously selects one JSON attachment.'
                    ' For research-topic entry and drafting, Markdown background materials are imported '
                    'directly from conversation attachments. Omit paper_input for these Markdown materials. '
                    'Do not read or transcribe them before launching the research-topic step. '
                    'For multiple research_materials selected by exact filename in the current request, use '
                    'one string containing a JSON array of the filenames, preserving their order. If the '
                    'request provides research_materials=[...], the Host binds that selection. '
                    'Keep source restrictions in the request. Do not bind paper_source_policy.'
                )
        trigger_workflow.__doc__ = (
            'Initialize this Workflow. Arguments are input_bindings, request_context and clarification_extractions. '
            'Never pass input_type, inputBindings, step_id, or session_id. '
            + description + input_contract + attachment_guidance
            + ' Omit inputs whose values were not supplied; do not invent values or '
            'fill absent inputs with empty placeholders. Pass explicitly supplied '
            'optional scalar preferences as well as required inputs.'
            + ' If this turn follows startup clarification, request_context must merge the '
            'original request with every clarification answer; otherwise omit it. The Host '
            'forwards the exact current_query and ignores model-authored paraphrases.'
            '\n\nArgs:\n'
            '    input_bindings: Object mapping external material IDs to string values. '
            'The exact argument name is input_bindings (snake_case), not inputBindings. '
            + ('For uploaded paper JSON, pass its exact attachment filename; the Host reads it, preserving all fields. '
               'Literal JSON remains supported for programmatic inputs. '
               if workflow_id == 'paper-writing' and attachments_available else
               'For JSON materials, the value is the complete JSON text, preserving all fields. ')
            + 'Example call: {"input_bindings": {"material_id": "complete value"}}. '
            'On argument validation errors, correct the field name and retain the input content; do not drop bindings.\n'
            '    request_context: Optional merged original request and clarification answers.\n'
            '    clarification_extractions: For grounded_count fields only, map each field ID to '
            'a list of {"value": "3", "evidence": "exact phrase from the user request"}. '
            'Extract total counts in any language, not page ordinals or section lengths. '
            'Include every active conflicting total, omit unknown totals, and use normalized positive '
            'integer strings or a declared canonical alias. Do not duplicate these in input_bindings.\n'
        )
        tools.append(trigger_workflow)
    return tools


def _is_bound_workflow_trigger(name: str) -> bool:
    return name.startswith('trigger_') and name.endswith('_workflow')


def _workflow_tool_group(name: str, desc: str, tools: List[Any], *, lazy: bool = True) -> Dict[str, Any]:
    return {
        'name': name,
        'desc': desc,
        'lazy': lazy,
        'tools': tools,
    }


def resolve_workflow_injection(
    workflow_context: Optional[Dict[str, Any]],
    conversation_id: str = '',
    current_query: str = '',
    workflow_catalog: Optional[List[Dict[str, Any]]] = None,
    disabled_builtin_workflows: Optional[List[str]] = None,
    allowed_workflow_refs: Optional[List[str]] = None,
    workflow_activations: Optional[List[Dict[str, Any]]] = None,
    conversation_history: Optional[List[Dict[str, Any]]] = None,
    clarification: Optional[Dict[str, Any]] = None,
) -> WorkflowAgentContribution:
    """Map public Workflow APIs to LazyMind Chat tools; no Runtime decisions live here."""
    cfg = _agentic_config()
    if not cfg.get('enable_workflow', True):
        return WorkflowAgentContribution([], [], {}, '')

    context = workflow_context if isinstance(workflow_context, dict) else {}
    if clarification and not context.get('session_id'):
        current_query = (str(clarification.get('original_request') or current_query)
                         + '\n\nClarification answers:\n' + current_query)
        ref = str(clarification.get('workflow_ref') or '')
        if any(item.get('workflow_ref') == ref for item in (workflow_catalog or [])):
            allowed_workflow_refs = [ref]
            # Discovery-triggered startup cards have no explicit mention activation.
            # Rebind only the still-authorized catalog entry on the answer turn.
            if not any(item.get('workflow_ref') == ref for item in (workflow_activations or [])):
                selected = next(item for item in workflow_catalog if item.get('workflow_ref') == ref)
                activation = workflow_activation_from_catalog_item(selected)
                if activation:
                    workflow_activations = [*(workflow_activations or []), activation]
            pinned_revision = str(clarification.get('revision_id') or '')
            if pinned_revision:
                workflow_activations = [{**item, 'revision_id': pinned_revision} if item.get('workflow_ref') == ref
                                        else item for item in (workflow_activations or [])]
    session_id = str(context.get('session_id') or '')
    workflow_id = str(context.get('workflow_id') or context.get('workflow_ref') or '')
    revision_id = str(context.get('revision_id') or '')
    mode = 'auto' if context.get('workflow_mode') == 'auto' else 'dynamic'
    # Keep the model-facing advance tools narrow (step_id only), while restoring
    # the pre-refactor behaviour where every Workflow step receives the user's
    # exact current instruction. This is essential for completed-session edits
    # such as "change this slide"; request_context only contains the cold-start
    # request and must not be reused for a later local edit.
    patch: Dict[str, Any] = {
        'workflow_mode': mode,
        'workflow_current_query': current_query,
        'workflow_control_input_session_id': (
            session_id if context.get('synthetic_source') in ('driver', 'adaptive_answer') else ''
        ),
    }

    catalog = workflow_catalog or []
    allowed_refs = {
        str(value).strip() for value in (allowed_workflow_refs or []) if str(value).strip()
    }
    runtime_policy = _selected_runtime_policy(context, catalog, allowed_refs)
    if not session_id and allowed_refs:
        from lazymind.chat.workflow.attachments import attachment_context
        _, satisfied = attachment_context(cfg, runtime_policy)
        if satisfied:
            runtime_policy = {**runtime_policy, '_host_satisfied_fields': satisfied}
    allowed_items = [
        item for item in catalog
        if str(item.get('workflow_ref') or '') in allowed_refs
    ]
    allowed_ids = [
        str(item.get('workflow_id') or '').strip() for item in allowed_items
        if str(item.get('workflow_id') or '').strip()
    ]
    if not allowed_refs and not session_id:
        allowed_ids.extend(
            str(item.get('workflow_id') or '').strip() for item in catalog
            if isinstance(item, dict) and str(item.get('workflow_id') or '').strip()
        )
    for ref in allowed_refs:
        if ref.startswith('builtin:'):
            allowed_ids.append(ref.removeprefix('builtin:'))
    allowed_ids = list(dict.fromkeys(allowed_ids))

    activations = workflow_activations or []
    if allowed_refs and runtime_policy:
        activations = [
            {
                **item,
                **(
                    {'runtime': runtime_policy}
                    if isinstance(item, dict)
                    and str(item.get('workflow_ref') or '') in allowed_refs
                    and not isinstance(item.get('runtime'), dict)
                    else {}
                ),
            }
            for item in activations
        ]
    discovery_context = WorkflowDiscoveryContext([], '')
    if not allowed_refs and not session_id:
        discovery_context = build_workflow_discovery_context(
            catalog, current_query=current_query,
        )
        activation_names = {
            str(item.get('tool_name') or '') for item in activations if isinstance(item, dict)
        }
        activations = [
            *activations,
            *[
                item for item in discovery_context.activations
                if str(item.get('tool_name') or '') not in activation_names
            ],
        ]
    session_holder: Dict[str, Any] = {
        'session_id': session_id, 'runtime_policy': runtime_policy, 'workflow_id': workflow_id,
    }

    def bind_generated(result: Dict[str, Any]) -> None:
        target = str(result.get('session_id') or '')
        if not target or session_holder.get('session_id'):
            raise WorkflowClientError('WORKFLOW_SESSION_CONFLICT', 'A Workflow is already bound or did not start.')
        session_holder.update({
            'session_id': target, 'workflow_id': str(result.get('workflow_id') or ''),
            'request_context': result['request_context'],
        })
        _agentic_config().update({
            'workflow_session_id': target, 'workflow_id': session_holder['workflow_id'],
            'workflow_ref': result.get('workflow_ref') or '', 'revision_id': result.get('revision_id') or '',
        })

    def bind_successor(result: Dict[str, Any]) -> None:
        target = str(result.get('session_id') or '')
        if (not target or result.get('source_session_id') != session_holder['session_id']
                or result.get('workflow_id') != workflow_id
                or (conversation_id and result.get('conversation_id') != conversation_id)
                or (revision_id and result.get('workflow_revision_id') != revision_id)):
            raise WorkflowClientError(
                'WORKFLOW_SESSION_HANDOFF_INVALID',
                'Successor must preserve the bound conversation and package revision.',
            )
        # Authorize and refresh through the same SDK before changing the turn binding.
        state = _client().get_state(target)
        if state.get('session_id') != target:
            raise WorkflowClientError('WORKFLOW_SESSION_HANDOFF_INVALID', 'Successor session could not be verified.')
        session_holder['session_id'] = target
        _agentic_config()['workflow_session_id'] = target

    @fc_register(host_file='NONE')
    def selected_session_id() -> str:
        return session_holder.get('session_id', '')

    @fc_register(host_file='NONE')
    def selected_request_context() -> str:
        return session_holder.get('request_context', '')

    trigger_tools = _workflow_trigger_tools(
        activations, allowed_refs, current_query, conversation_id, session_holder,
        conversation_history, mode, clarification,
    )
    if session_id:
        # Recovery in a later Chat turn must also be able to supply missing
        # inputs. Bind this capability to the existing session's pinned package,
        # never to another activation selected in the same request.
        repair_tools = _workflow_trigger_tools([{
            'workflow_id': workflow_id,
            'workflow_ref': str(context.get('workflow_ref') or f'builtin:{workflow_id}'),
            'revision_id': revision_id,
            'tool_name': 'trigger_existing_workflow',
            'tool_description': ('Supply missing inputs to the existing Workflow Session; '
                                 'conflicting inputs are rejected.'),
        }], {str(context.get('workflow_ref') or f'builtin:{workflow_id}')},
            current_query, conversation_id, session_holder, conversation_history, mode)
        for tool in repair_tools:
            tool.__name__ = 'supply_workflow_inputs'
        trigger_tools = repair_tools
    toolkit = HostWorkflowToolkit(
        _client, allowed_workflow_ids=allowed_ids, origin_ref=conversation_id,
    )
    checkpoint = InputCheckpoint(
        toolkit, lambda: session_holder.get('runtime_policy'), conversation_history, current_query,
    ) if mode == 'dynamic' and (runtime_policy.get('input_checkpoint') or (not session_id and any(
        (item.get('runtime') or {}).get('input_checkpoint') for item in catalog if isinstance(item, dict)
    ))) else None
    checkpoint_guidance = AUTO_CHECKPOINT_GUIDANCE if mode == 'auto' else CHECKPOINT_GUIDANCE
    candidate_tools = [
        *trigger_tools,
        *toolkit.tools(),
    ]
    projection = _state(session_id) if session_id else {}
    # Freeze the turn's starting boundary. A new user-requested revision of a
    # completed run is not an autonomous retry from its previous optimization
    # round. Only the first projected rewind may use this existing user path;
    # reaching completion later in this turn cannot grant another allowance.
    patch['workflow_completed_user_turn'] = (
        session_id if session_id and projection.get('status') == 'completed'
        and current_query.strip() and not context.get('synthetic_source')
        and not context.get('native_continuation') else ''
    )
    tools = AgentWorkflowToolProjection(
        session_id=session_id,
        session_status=str(projection.get('status') or context.get('status') or ''),
    ).expose(candidate_tools)
    execution_tools = {
        'workflow_connection_status', 'get_workflow', 'get_workflow_state',
        'get_ready_steps', 'advance_step',
        'list_workflow_inputs', 'get_workflow_command',
        'list_artifacts', 'read_artifact', 'patch_artifact', 'delete_artifact',
        'reorder_artifact_pages', 'patch_artifact_text',
        'supply_workflow_inputs',
    }
    if allowed_refs or session_id:
        tools = [
            tool for tool in tools
            if _is_bound_workflow_trigger(str(getattr(tool, '__name__', '')))
            or str(getattr(tool, '__name__', '')) in execution_tools
        ]
    if not session_id:
        trigger_entry_tools = [tool for tool in tools if _is_bound_workflow_trigger(tool.__name__)]
        authoring_tools = _safe_authoring_tools(
            toolkit, bind_generated if conversation_id else None, current_query, mode, conversation_history,
        )
        authoring_group = _workflow_tool_group(
            'workflow_authoring',
            (
                'Create, edit, validate, diagnose, or publish Workflow drafts. '
                'Reuse a sufficient existing Workflow; otherwise build for complex/reusable tasks '
                'or an explicit creation request. Start as an unpublished initial version.'
            ),
            authoring_tools,
        )
        if trigger_entry_tools or conversation_id:
            # Register both phases once; their schemas are exposed according to
            # the live Session state below, without another discovery round.
            tools = [
                *trigger_entry_tools,
                *_safe_session_tools(
                    toolkit,
                    selected_session_id,
                    user_input=selected_request_context,
                    checkpoint=checkpoint,
                    workflow_context=session_holder,
                ),
                _handoff_tool(
                    selected_session_id,
                    user_input=selected_request_context,
                    checkpoint=checkpoint,
                ),
                {**authoring_group, 'key_source': lambda: not selected_session_id()},
            ]
        else:
            tools = [authoring_group]
    if not session_id and (trigger_tools or conversation_id):
        # LazyLLM refreshes conditional tool schemas before each model round.
        # Reading state must never create a Session; only a successful trigger
        # can switch from launch capabilities to execution capabilities.
        launch_tools = [tool for tool in tools if not isinstance(tool, dict)
                        and _is_bound_workflow_trigger(tool.__name__)]
        execution_tools = [tool for tool in tools if not isinstance(tool, dict)
                           and not _is_bound_workflow_trigger(tool.__name__)]
        launch_groups = [{
            **_workflow_tool_group('workflow_launch', 'Initialize the selected Workflow.', launch_tools, lazy=False),
            'key_source': lambda: not selected_session_id(),
        }] if launch_tools else []
        tools = [
            *launch_groups,
            {**_workflow_tool_group('workflow_session', 'Operate the initialized Workflow Session.',
                                    execution_tools, lazy=False),
             'key_source': selected_session_id},
            *[tool for tool in tools if isinstance(tool, dict)],
        ]
    if session_id:
        workflow_guidance = session_holder.get('workflow_guidance', '')
        tools = [*trigger_tools, *_safe_session_tools(
            toolkit, selected_session_id, user_input=current_query, checkpoint=checkpoint,
            workflow_context=session_holder,
        )]
        patch.update({
            'workflow_id': workflow_id,
            'workflow_session_id': session_id,
            'workflow_step': context.get('current_step') or '',
            'workflow_ref': context.get('workflow_ref') or '',
            'revision_id': revision_id,
            'focused_tab': context.get('focused_tab') or '',
            'focused_sort_order': context.get('focused_sort_order'),
        })
        tools.append(_handoff_tool(selected_session_id, user_input=current_query, checkpoint=checkpoint))
        if _paused_workflow_result(projection) and current_query:
            tools.append(_paused_rerun_tool(session_id, projection, current_query, workflow_id, checkpoint))
        session_projection = (
            projection.get('projection')
            if isinstance(projection.get('projection'), dict) else {}
        )
        completed_followup = ''
        completed_actions = []
        if session_projection.get('completed'):
            completed_actions = load_completed_actions(
                toolkit, session_id, runtime_policy,
                register=_register_host_file('NONE' if _trusted_workflow_toolkit(toolkit) else 'UNDECLARED'),
            )
            tools.extend(action.tool for action in completed_actions)
            completed_followup = (
                'A completed Session is not immutable. When the current user query asks to '
                'revise, delete, fix, or regenerate an existing Workflow output, first use '
                'patch_artifact_text for a text/Markdown-only edit or reorder_artifact_pages for '
                'a pure permutation; neither operation rewinds steps. For other edits, do not '
                'write replacement content in chat and do not use generic file/artifact '
                'tools. Call get_ready_steps, select the matching exact rewindable_steps or continue_steps '
                'target, and call advance_step so Runtime starts a new step attempt and '
                'publishes a new Workflow artifact revision. For edits confined to some items of '
                'list outputs, first read list_artifacts and pass partial_indices to advance_step '
                '(or handoff), covering all current output lists. Runtime carries the unselected '
                'items forward unchanged. Omit the selector only for a full replacement. '
            )
            completed_edit_routing = str(
                runtime_policy.get('completed_edit_routing') or ''
            ).strip()
            if completed_edit_routing:
                completed_followup += (
                    'This Workflow declares semantic routing for completed-output edits. '
                    'Match the current user query and the existing Workflow state against '
                    'these rules before using the fallback edit step. Select the exact '
                    'matching rewindable step returned by get_ready_steps:\n'
                    + completed_edit_routing
                    + '\n'
                )
            completed_edit_step = str(runtime_policy.get('completed_edit_step') or '').strip()
            if completed_edit_step:
                if completed_edit_routing:
                    completed_followup += (
                        'This Workflow declares that requests to modify, repair, delete, or '
                        'regenerate completed output which do not match a semantic routing rule '
                        f'map to the fallback {completed_edit_step!r} step. '
                        f'If {completed_edit_step!r} is present in rewindable_steps, you MUST '
                        'call it only when no semantic routing rule matched. That step '
                        'owns the existing artifacts and publishes their new revisions; never '
                        'paste replacement content into chat as a substitute. '
                    )
                else:
                    completed_followup += (
                        'This Workflow declares that requests to modify, repair, delete, or '
                        f'regenerate completed output map to the {completed_edit_step!r} step. '
                        f'If {completed_edit_step!r} is present in rewindable_steps, you MUST '
                        f'call advance_step(step_ids=[{completed_edit_step!r}]) now. That step '
                        'owns the existing artifacts and publishes their new revisions; never '
                        'paste replacement content into chat as a substitute. '
                    )
        if completed_actions:
            completed_followup = (
                'This Workflow declares scoped completed-output actions. Their declared '
                'routing takes precedence over fallback step routing:\n'
                + '\n'.join(action.routing for action in completed_actions)
                + '\n' + completed_followup
            )
        runtime_context = (
            '## Workflow Runtime [AUTHORITATIVE]\n'
            + _WORKFLOW_CHAT_RESPONSIBILITIES
            + ('Pinned Workflow guidance:\n' + workflow_guidance + '\n' if workflow_guidance else '')
            + checkpoint_guidance
            + 'The Host owns session/version concurrency fields. Never ask the user for '
            + 'state_version or expected_state_version. '
            + _SERIAL_WORKFLOW_EXECUTION_POLICY
            + _WORKFLOW_EDIT_SCOPE_POLICY
            + _WORKFLOW_RESPONSE_GUIDANCE
            + _USER_BOUNDARY_HANDOFF_POLICY
            + 'If this turn explicitly asks to rerun a particular step while paused, use '
            'resume_and_rerun_step directly with a verbatim quote of that request. This '
            'authorizes only that recovery; do not ask for a separate Continue click. '
            'For ordinary discussion or status questions, preserve the pause. Never '
            'infer a stop-after-step boundary merely from a request to rerun a step. '
            + 'For edited inputs, relay display.user_notice verbatim. Never guess a button name. '
            + 'If a Workflow tool returns user_notice, explicitly relay that notice to the '
            + 'user. advance_step waits for '
            + 'terminal execution. A failed result never means success and never permits a '
            + 'downstream advance. You may decide to retry only an exact retryable_steps ID; '
            + 'When configuration is completed after a post-step capability check blocked, '
            + 'retry that exact step: Runtime rechecks configuration using its saved analysis and route '
            + 'without rerunning the analysis. Then follow the returned ready_steps. '
            + 'In auto mode, recover a transient failure by retrying its exact retryable target '
            + 'within the runtime budget, without asking the user to say continue. Re-read current '
            + 'state before recovery; selected effective artifacts supersede historical failure '
            + 'messages. Never rewind a successful step solely for optional assets or subjective '
            + 'polish. Preserve useful outputs and omit unsupported optional claims. '
            + 'Runtime enforces the finite AI automatic-retry budget. User-requested retries '
            + 'remain available and do not consume that budget. After step_succeeded, continue in the '
            + 'same turn using only the returned ready_steps until the Workflow is terminal, '
            + 'requires user input, reaches an explicit user boundary, or a step fails. '
            + 'In Human Approval chat mode, approval is for a step result after that step runs; '
            + 'it is not permission to start the step. Decide approval checkpoints by priority: '
            + 'first obey explicit user instructions in the current request. Interpret '
            + 'the meaning of the whole user message, never keyword or substring matching. '
            + '“不要继续”, “先别继续” and “do not continue” deny continuation. '
            + '“先解释一下再继续” requires an explanation first; “继续，但把数量减到2张” '
            + 'requires applying the change before continuing, not unconditional approval. '
            + 'If consent is ambiguous, ask for clarification without advancing. '
            + 'The Host can accept exact allowlisted continuation text at a valid checkpoint; '
            + 'that does not authorize ignoring failed steps or changing approval preferences. Otherwise use '
            + 'the effective requires_approval flag from ready_step_details or projection.nodes[step_id]. '
            + 'Absent an explicit user boundary, requires_approval=false overrides a package '
            + 'mode=human: use advance_step and continue. '
            + 'Only when that flag is absent, fall back to the step mode/default_approval. '
            + 'mode=human/default_approval=required '
            + 'means execute that Ready step with advance_step_and_hand_off so the Host stops '
            + 'after execution for human review of its outputs. mode=auto/default_approval=not_required '
            + 'means execute with advance_step and continue unless an explicit user boundary '
            + 'requires advance_step_and_hand_off. Never ask whether to execute a Ready '
            + 'step merely because it requires approval; the approval checkpoint belongs to its result. '
            + 'Do not replace continued execution with a promise that later steps will run. '
            + completed_followup
            + ('\nDeclared clarification fields remain available through ask_user. '
               'Ask for unanswered fields before continuing; a default input binding is not a user answer. '
               'Preserve explicit answers and never overwrite existing input bindings silently.\n'
               + json.dumps(_runtime_clarification_fields(runtime_policy), ensure_ascii=False)
               if _runtime_clarification_fields(runtime_policy) else '')
            + '\n'
            + 'Artifact-mutation guard: when the user asks to change an Artifact already '
            + ('owned by this Workflow, the declared scoped completed-output actions '
               'are an authorized exception to this guard within their declared routing. '
               'For other changes to artifacts ' if completed_actions else '')
            + 'owned by this active Workflow (except scoped text edits through patch_artifact_text '
            + 'and pure page permutations through reorder_artifact_pages), including inserting, replacing, moving, or '
            + 'deleting an image in the current document, rerun the earliest owning Workflow '
            + 'step. Do not bypass the Workflow with generic file, image, artifact, or SubAgent '
            + 'tools; media acquisition belongs inside the owning step.\n'
            + json.dumps(projection, ensure_ascii=False, default=str)
        )
        return WorkflowAgentContribution(
            # advance_step is synchronous: its terminal result and refreshed
            # Ready frontier must be returned to the same ChatAgent turn so a
            # user-requested continuous run can keep advancing. Handoff stops
            # through its accepted structured result, never merely by tool name.
            tools, [action.tool.__name__ for action in completed_actions],
            patch, runtime_context, runtime_policy, bind_successor,
            continuation_tools=(
                _safe_session_tools(toolkit, selected_session_id, user_input='',
                                    checkpoint=checkpoint, workflow_context=session_holder, retry_origin='user')
                if context.get('native_continuation') in {'resume', 'approve', 'continue'} else None
            ),
        )

    del disabled_builtin_workflows
    selection_context = ''
    if allowed_refs:
        activation_prompts = [
            str(item.get('prompt') or '').strip() for item in activations
            if str(item.get('workflow_ref') or '') in allowed_refs
            and str(item.get('prompt') or '').strip()
        ]
        clarification_guidance = _startup_clarification_guidance(runtime_policy)
        entry_instruction = (
            clarification_guidance + ' '
            if clarification_guidance else
            'No startup clarification fields are declared, so call the bound trigger now '
            'unless the user asks to author/adapt it. '
        )
        selection_context = (
            '## Explicit Workflow Selection [AUTHORITATIVE]\n'
            + _WORKFLOW_CHAT_RESPONSIBILITIES
            + '\n'.join(activation_prompts) + '\n'
            + 'A Workflow is an executable, versioned procedure, not a document to search, '
            + 'summarize, or merely describe. The @workflow mention means the user explicitly '
            + 'selected and authorized this exact procedure. '
            + _SERIAL_WORKFLOW_EXECUTION_POLICY
            + _WORKFLOW_EDIT_SCOPE_POLICY
            + _WORKFLOW_RESPONSE_GUIDANCE
            + _USER_BOUNDARY_HANDOFF_POLICY
            + entry_instruction
            + checkpoint_guidance
            + 'Conversation attachments are optional unless the selected Workflow Runtime '
            + 'explicitly returns a required-input result. Never infer that an upload is '
            + 'required merely because the Workflow supports uploaded materials. A non-empty '
            + 'text-only current_query is sufficient to trigger generation Workflows once any '
            + 'declared startup clarification is complete. Treat current_query as the workflow '
            + 'request_context and as user_input for the first Ready step unless this is a '
            + 'clarification-answer turn; then pass the trigger a merged request_context containing '
            + 'the original request and all answers; do not ask for a second trigger message. After each '
            + 'successful advance_step, continue in this same turn from its returned ready_steps '
            + 'until terminal, required input, explicit user boundary, or failure. In Human Approval '
            + 'chat mode, approval is for the step result after execution, not for starting the step. '
            + 'Explicit user approval instructions override step defaults; otherwise use '
            + 'the effective requires_approval flag in ready_step_details/projection.nodes, '
            + 'falling back to mode only when the flag is absent. requires_approval=false '
            + 'overrides a package mode=human unless the user explicitly asks to stop at this '
            + 'target: then use advance_step_and_hand_off. Otherwise use advance_step and continue. If a Ready '
            + 'Workflow step requires human approval, execute it with advance_step_and_hand_off so '
            + 'the Host stops after execution for output review. Do not ask whether to execute it, '
            + 'and do not merely announce that later steps will run. For recovery, '
            + 'use only exact retryable_steps, rewindable_steps, or continue_steps returned by Runtime.\n'
            + json.dumps({
                'current_query': current_query,
                'allowed_workflow_refs': sorted(allowed_refs),
                'activations': activations,
                'allowed_workflow_ids': allowed_ids,
            }, ensure_ascii=False, default=str)
        )
    elif discovery_context.prompt:
        selection_context = discovery_context.prompt + '\n' + checkpoint_guidance
    if conversation_id and not session_id:
        selection_context += '\n' + _WORKFLOW_CREATION_GUIDANCE + '\n' + _SERIAL_WORKFLOW_EXECUTION_POLICY
        from lazymind.config import config
        if config['workflow_phase1_enabled']:
            selection_context += '''
## Host authoring fast path [AUTHORITATIVE]
For ordinary text-only serial workflows without scripts or special capabilities, the complete
package example above and exposed tools are sufficient: author all three files in one create call.
In scenario/scenario.md use a heading containing each exact step ID (e.g. ### identify) and describe
that stage's inputs, procedure, outputs and acceptance. Include every step ID in the initial package.
No additional Skill/reference reads are required for this supported path. Read the full authoring
Skill for capabilities, scripts, complex routing or an unclear contract.
create_workflow_draft and update_workflow_draft_files return version-bound diagnostics.
Submit related file changes in one update_workflow_draft_files call; do not diagnose intermediate files.
A saved receipt with diagnostic_error means the draft exists: retry diagnostics, never create again.
For version conflicts, read and reconcile before saving. Select an existing task draft when resuming;
include relevant prior user requests verbatim in source_requests when its task context is not yet bound.
Workflow draft reads and edits are internal task operations; a ban on external tools or browsing does
not forbid these authoring tools. Never ask the user to copy files available through get_workflow_draft.
When the receipt next_action is start_workflow_draft, proceed without repeating diagnostics or reading back
files you just authored. Invalid diagnostics require a targeted repair; never weaken acceptance.
Preserve all user constraints and an independent final verification against the original inputs.
Do not create a duplicate if an existing workflow suffices. Respect draft-only and create-only boundaries.
'''
    return WorkflowAgentContribution(
        tools, [], patch, selection_context, runtime_policy,
        pending_ask=session_holder.get('pending_ask'),
    )


def update_intentwriter(tool: Any, workflow_context: Optional[Dict[str, Any]]) -> Any:
    """Add LazyMind intent scopes using step ids read from the public package."""
    context = workflow_context if isinstance(workflow_context, dict) else {}
    session_id = str(context.get('session_id') or '')
    workflow_id = str(context.get('workflow_id') or context.get('workflow_ref') or '')
    if not session_id or not workflow_id:
        return tool
    return enable_workflow_intent_scopes(
        tool,
        session_id=session_id,
        workflow_id=workflow_id,
        valid_step_ids=_step_ids(workflow_id, str(context.get('revision_id') or '')),
    )


def _build_chat_agent_task_context(conversation_id: str) -> str:
    """Generic LazyMind task presentation; unrelated to Workflow state authority."""
    if not conversation_id.strip():
        return ''
    from lazymind.chat.engine.subagent.db import TaskQueryDB
    return TaskQueryDB().build_chat_agent_task_context(conversation_id.strip())


async def guard_workflow_agent_stream(initial_stream: Any, **_: Any):
    """LazyMind handoff is enforced by declaring its tool as a stop tool."""
    try:
        async for item in initial_stream:
            yield item
    finally:
        await initial_stream.aclose()
