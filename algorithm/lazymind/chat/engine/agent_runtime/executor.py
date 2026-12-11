from __future__ import annotations

import asyncio
import inspect
import os
import re
import types
import uuid
from typing import Any, AsyncIterator, Optional, Tuple

import lazyllm
import lazyllm.module.stream_helper as _sh
import lazyllm.tools.agent as _agent_mod
from lazyllm.tools.agent.toolsManager import ToolGroup

from lazymind.chat.engine.tools.infra import CitationResultMiddleware
from lazymind.chat.engine.tools.skill_listing import restore_loaded_skill_runtime
from lazymind.config import config as _cfg
from lazymind.model_token_limits import bounded_model_for_role

from .context_estimator import estimate_non_history_tokens
from .cancellation import request_cancel
from .models import AgentRole, AgentRunPlan
from .model_availability import (
    is_model_failure_event,
    refine_unavailable_model_event,
    refine_unavailable_model_terminal,
)
from .pruner import estimate_history_tokens, make_history_compactor
from .telemetry import (
    append_event,
    make_runtime_observer,
    sid,
    telemetry_enabled,
)
from .tool_call_guard import (
    DEFAULT_ARGUMENT_REPAIR_LIMIT,
    ExactRepeatMonitor,
    FailureRetryPolicy,
    OneShotNoticeBuffer,
    ToolCallQuota,
    ToolExecutionMiddleware,
    ToolArgumentRetryExhausted,
)
from .tool_limit_control import tool_limit_decision_coordinator
from .skill_sandbox import configure_skill_sandbox


# Older LazyLLM releases deliver context notices but do not persist them in history.
_SUPPORTS_PERSIST_MODEL_CONTEXT = 'persist_model_context' in inspect.signature(_agent_mod.ReactAgent).parameters


def _sanitize_tools(tools: list[Any]) -> list[Any]:
    """Drop invalid tool entries (e.g. partially-imported modules) before ReactAgent."""
    cleaned: list[Any] = []
    for tool in tools:
        if isinstance(tool, types.ModuleType):
            lazyllm.LOG.error(
                '[AgentExecutor] dropping invalid tool module '
                f'name={getattr(tool, "__name__", None)} file={getattr(tool, "__file__", None)}'
            )
            continue
        if isinstance(tool, dict):
            children = tool.get('tools')
            if isinstance(children, list):
                kept = []
                for child in children:
                    if isinstance(child, types.ModuleType):
                        lazyllm.LOG.error(
                            '[AgentExecutor] dropping invalid ToolGroup child module '
                            f'group={tool.get("name")} name={getattr(child, "__name__", None)} '
                            f'file={getattr(child, "__file__", None)}'
                        )
                        continue
                    kept.append(child)
                tool = {**tool, 'tools': kept}
        cleaned.append(tool)
    return cleaned


def _tool_name(tool: Any) -> str:
    if isinstance(tool, tuple) and len(tool) == 2:
        return _tool_name(tool[0])
    if isinstance(tool, dict):
        return str(tool.get('name') or '')
    if isinstance(tool, ToolGroup):
        return tool._name
    return str(getattr(tool, '__name__', '') or '') or tool.__class__.__name__


def _deduplicate_tools(tools: list[Any]) -> list[Any]:
    from lazyllm.tools import get_tool_runtime_metadata

    result, seen = [], set()
    for tool in tools:
        target = tool[0] if isinstance(tool, tuple) and len(tool) == 2 else tool
        metadata = get_tool_runtime_metadata(target)
        name = _tool_name(tool)
        origin = metadata.tool_origin if metadata and metadata.tool_source == 'mcp' else ''
        key = ('mcp', origin, metadata.tool_identity) if origin and metadata.tool_identity else (name, origin)
        if name and key in seen:
            continue
        if name:
            seen.add(key)
        result.append(tool)
    return result


def _skill_filesystem(fs: Any, skills_dir: Optional[str]) -> Any:
    if os.name != 'nt' or fs is None or not skills_dir:
        return fs
    from lazyllm.tools.fs.client import FS
    if fs is not FS:
        return fs
    dirs = [item.strip() for item in skills_dir.split(',') if item.strip()]
    if dirs and all(re.match(r'^[A-Za-z]:[/\\]', item) for item in dirs):
        from fsspec.implementations.local import LocalFileSystem
        return LocalFileSystem()
    return fs


AGENT_MODULE_TRACE = {
    'by_class': {
        'FunctionCall': False, 'ToolManager': False,
        'Pipeline': False, 'Diverter': False,
        'ReactAgent': False, 'FallbackLLM': False, 'CancellableLLM': False,
    },
    'by_name': {
        '_build_history': False, '_post_action': False,
        '_safe_call': False, '_indexed_call': False, '_stop': False,
    },
}


class AgentInvocation:
    """LazyLLM-traceable boundary for one in-process agent invocation."""

    __span_name__ = 'ChatAgent'
    __trace_exclude__ = {'plan'}
    _type = 'agent'
    _agent_name = 'ChatAgent'

    def __init__(self, executor: 'AgentExecutor', agent: Any, plan: AgentRunPlan):
        self._executor = executor
        self._agent = agent
        self._plan = plan
        self._agent_name = 'ChatAgent'

    def __call__(self):
        return self._executor.stream_agent(self._agent, self._plan)

    def stream(self, **trace_context):
        if not lazyllm.config['trace_enabled']:
            return self()
        return lazyllm.enable_trace(self, **trace_context)


class _ChatWithoutTools(_agent_mod.ReactAgent):
    """The pinned ReactAgent requires tools even for a plain conversation.

    Its FunctionCall supports an empty supplied ToolManager; bypass only the
    constructor assertion while keeping streaming/history handling unchanged.
    """
    def _assert_tools(self):
        pass


class AgentExecutor:
    """Create and drive ReactAgent instances from a fully assembled run plan."""

    def create_agent(self, llm: Any, plan: AgentRunPlan) -> Any:
        from lazymind.chat.lazyllm_tool_docs import ensure_lazyllm_tool_docs

        options = plan.execution_options
        from lazymind.model_features import feature_is_enabled
        tools_enabled = options.allow_tools and feature_is_enabled('tool_calling', options.llm_config)
        llm = bounded_model_for_role(llm, options.llm_config)
        fallback_state = None
        if options.model_candidates and not options.context_preview:
            from .model_fallback import FallbackLLM, create_fallback_state
            fallback_state = create_fallback_state(llm, options)
            llm = FallbackLLM(fallback_state, cancel_check=options.extra_stop_condition,
                              attempt_timeout=options.model_attempt_timeout_seconds,
                              visual_tool_input=options.visual_tool_input)
        elif (options.extra_stop_condition is not None and not options.context_preview
              and isinstance(llm, lazyllm.OnlineChatModule)):
            from .model_cancellation import CancellableLLM
            llm = CancellableLLM(llm, cancel_check=options.extra_stop_condition,
                                 attempt_timeout=options.model_attempt_timeout_seconds,
                                 visual_tool_input=options.visual_tool_input)
        keep_full_turns = options.keep_full_turns
        if keep_full_turns is None:
            keep_full_turns = int(_cfg['agentic_keep_full_turns'])
        history_compactor = options.history_compactor
        if not _cfg['context_compression_enabled']:
            history_compactor = None
        elif history_compactor is None:
            history_compactor = make_history_compactor(
                max_input_tokens=options.max_input_tokens,
                llm_config=options.llm_config,
                keep_recent=keep_full_turns,
                trigger='mid_turn',
                llm=llm,
                summarizer=llm.auxiliary_call if fallback_state is not None else None,
                budget_provider=(lambda: fallback_state.budget) if fallback_state is not None else None,
                workspace=options.workspace,
                first_exposure_tool_bytes=options.first_exposure_tool_bytes,
            )
        if history_compactor is not None and options.history_compactor_wrapper is not None:
            history_compactor = options.history_compactor_wrapper(history_compactor)
        run_id = uuid.uuid4().hex[:12]
        observer = (
            make_runtime_observer(
                role=getattr(plan.role, 'value', str(plan.role)),
                run_id=run_id,
            )
            if telemetry_enabled() else None
        )
        repeat_monitor = ExactRepeatMonitor()
        notice_buffer = OneShotNoticeBuffer()
        if history_compactor is not None:
            compact_history = history_compactor

            def history_compactor(history, keep_full_turns=None, **kwargs):
                import inspect
                if fallback_state is not None:
                    kwargs['budget_provider'] = lambda: fallback_state.budget
                state = kwargs.get('runtime_state', {})
                previous = state.get('compression_revision', 0)
                parameters = inspect.signature(compact_history).parameters
                if not any(p.kind == inspect.Parameter.VAR_KEYWORD for p in parameters.values()):
                    kwargs = {key: value for key, value in kwargs.items() if key in parameters}
                result = compact_history(history, keep_full_turns, **kwargs)
                if state.get('compression_revision', 0) != previous:
                    repeat_monitor.context_compacted()
                    notice_buffer.clear()
                return result

        tool_middleware = None

        def stop_condition(value):
            # Cancellation must be evaluated before the normal final-answer path.
            if options.extra_stop_condition and options.extra_stop_condition(value):
                return True
            if tool_middleware is not None and tool_middleware.argument_failure:
                raise ToolArgumentRetryExhausted(tool_middleware.argument_failure)
            return options.stop_on_repeated_results and repeat_monitor.stop_requested
        configuration_runtime = None if options.context_preview or not tools_enabled else options.configuration_runtime

        def prepare_request():
            if options.before_model_request is not None:
                result = options.before_model_request()
                if result is not None:
                    import inspect
                    if inspect.iscoroutine(result):
                        result.close()
                    raise TypeError('before_model_request must return None')
            if configuration_runtime is not None:
                configuration_runtime.before_request()

        if configuration_runtime is not None:
            def runtime_observer(event, **payload):
                configuration_runtime.observe(event, **payload)
                if observer is not None:
                    observer(event, **payload)
        else:
            runtime_observer = observer

        def model_context():
            notices = []
            # FunctionCall bounds this context. Deliver the actionable one-shot
            # notice before potentially larger configuration/evidence snapshots.
            notice = notice_buffer.take()
            if notice:
                repeat_monitor.notice_delivered()
                notices.append(notice)
            if not options.context_preview and options.model_context_provider is not None:
                notice = options.model_context_provider()
                if isinstance(notice, str) and notice.strip():
                    notices.append(notice.strip())
            if configuration_runtime is not None:
                notice = configuration_runtime.model_context()
                if notice:
                    notices.append(notice)
            if options.directory_runtime is not None:
                evidence_context = options.directory_runtime.model_context()
                if evidence_context:
                    notices.append(evidence_context)
            return '\n\n'.join(notices) or None

        kwargs = {
            'stream': True,
            'max_retries': options.max_retries or _cfg['max_retries'],
            'enable_builtin_tools': (
                bool(_cfg['trusted_local_mode'])
                if options.enable_builtin_tools is None else options.enable_builtin_tools
            ),
            'force_summarize': True,
            'force_summarize_context': plan.force_summarize_context,
            'on_max_retries': (
                tool_limit_decision_coordinator.on_max_retries
                if plan.role == AgentRole.CHAT and options.allow_round_extension else None
            ),
        }
        optional = {
            'skills': options.skills if tools_enabled else False,
            'prompt_skills': options.prompt_skills,
            'excluded_skills': options.excluded_skills,
            'skill_search': options.skill_search,
            'workspace': options.workspace,
            'keep_full_turns': keep_full_turns,
            'history_compactor': history_compactor,
            'fs': _skill_filesystem(options.fs, options.skills_dir),
            'skills_dir': options.skills_dir,
            'extra_stop_condition': stop_condition,
            'runtime_observer': runtime_observer,
            'model_context_provider': model_context,
            'before_model_request': (
                prepare_request if configuration_runtime is not None
                else options.before_model_request) if not options.context_preview else None,
            'final_summary_call': (
                (lambda prompt: llm.auxiliary_call('', prompt)) if fallback_state is not None else None),
        }
        if options.persist_model_context and _SUPPORTS_PERSIST_MODEL_CONTEXT:
            kwargs['persist_model_context'] = True
        kwargs.update({key: value for key, value in optional.items() if value is not None})
        if not tools_enabled:
            kwargs['enable_builtin_tools'] = False
        tools = _sanitize_tools(_deduplicate_tools(plan.tools)) if tools_enabled else []
        ensure_lazyllm_tool_docs(tools)
        agent_class = _agent_mod.ReactAgent if tools_enabled else _ChatWithoutTools
        agent = agent_class(
            llm=llm,
            tools=tools,
            prompt=plan.prompt.system_prompt,
            **kwargs,
        )
        if configuration_runtime is not None:
            configuration_runtime.bind(agent._tools_manager)
        configure_skill_sandbox(getattr(agent, '_skill_manager', None))
        from .tool_retrieval import configure_tool_retrieval
        agent._model_fallback_state = fallback_state
        configure_tool_retrieval(
            agent, plan,
            budget_provider=(lambda: fallback_state.budget) if fallback_state is not None else None,
            initialization_budget_provider=llm.initialization_budget if fallback_state is not None else None,
            defer_request_validation=fallback_state is not None)
        restore_loaded_skill_runtime(getattr(agent, '_skill_manager', None), plan.history)
        trusted_opaque_tools = tuple(
            tool for name in (getattr(agent, '_skill_tool_names', set()) & {'run_script', 'run_skill_script'})
            if (tool := agent._tools_manager.tools_info.get(name)) is not None
        )
        permission = options.workspace_permission
        agent._tools_manager = ToolExecutionMiddleware(
            CitationResultMiddleware(agent._tools_manager),
            failure_policy=FailureRetryPolicy(options.tool_failure_limits),
            call_quota=ToolCallQuota(options.tool_call_limits, observer=options.tool_call_budget_observer),
            argument_limits={name: DEFAULT_ARGUMENT_REPAIR_LIMIT for name in plan.stop_tools},
            expanded_round_limit=(options.expanded_round_limit if options.expanded_round_limit is not None
                                  else max(2, int(_cfg['agentic_expanded_max_rounds']))),
            cancel_check=options.extra_stop_condition,
            repeat_monitor=repeat_monitor,
            notice_buffer=notice_buffer,
            authorization_gate=options.authorization_gate,
            knowledge_management=options.knowledge_management,
            workspace_permission=permission,
            tool_context=options.tool_context,
            trusted_opaque_tools=trusted_opaque_tools,
            directory_runtime=options.directory_runtime,
        )
        tool_middleware = agent._tools_manager
        tool_middleware.restore_argument_results(options.argument_result_history)
        agent._agent_lab_run_id = run_id
        agent._runtime_llm = llm
        agent._exact_repeat_monitor = repeat_monitor
        agent._runtime_notice_buffer = notice_buffer
        # Restore lazy Toolkit activation before the streaming helper takes over.
        # Relying only on ReactAgent._pre_process makes restoration dependent on
        # llm_chat_history surviving the helper/framework call path.
        agent._prepare_tool_context(plan.prompt.current_input, plan.history)
        prefix = agent._model_facing_prefix()
        estimated = (
            estimate_non_history_tokens(prefix, plan.prompt.current_input)
            + estimate_history_tokens(plan.history or [])
        )
        if telemetry_enabled():
            append_event(
                'run_prepare',
                role=getattr(plan.role, 'value', str(plan.role)),
                compression_enabled=bool(_cfg['context_compression_enabled']),
                history_len=len(plan.history or []),
                estimated_tokens=estimated,
                sid=sid(),
            )
        agent.set_stop_tools(plan.stop_tools)
        return agent

    @staticmethod
    def runtime_llm(agent: Any) -> Any:
        """Return the configured module that actually issues model calls.

        ReactAgent creates its FunctionCall model lazily.  Resolving the model
        before ``build_agent`` returns the unconfigured source model instead of
        the shared copy carrying the agent prompt, formatter, and history.  A
        stream hook installed on that source model can therefore bypass the
        complete model request context.
        """
        function_call = getattr(agent, '_fc', None)
        if function_call is None:
            build_agent = getattr(agent, 'build_agent', None)
            if callable(build_agent):
                build_agent()
                function_call = getattr(agent, '_fc', None)
        function_call_llm = getattr(function_call, '_llm', None)
        if function_call_llm is not None:
            return function_call_llm
        runtime_llm = getattr(agent, '_runtime_llm', None)
        return runtime_llm if runtime_llm is not None else getattr(agent, '_llm', None)

    async def stream(
        self,
        llm: Any,
        plan: AgentRunPlan,
    ) -> AsyncIterator[Tuple[str, Any]]:
        agent = self.create_agent(llm, plan)
        stream = self.stream_agent(agent, plan)
        try:
            async for item in stream:
                yield item
        finally:
            await stream.aclose()

    async def stream_agent(
        self,
        agent: Any,
        plan: AgentRunPlan,
    ) -> AsyncIterator[Tuple[str, Any]]:
        history = plan.history if plan.history else None
        run_id = getattr(agent, '_agent_lab_run_id', '')
        repeat_monitor = getattr(agent, '_exact_repeat_monitor', None)
        notice_buffer = getattr(agent, '_runtime_notice_buffer', None)
        if repeat_monitor is not None:
            repeat_monitor.reset()
        if notice_buffer is not None:
            notice_buffer.clear()
        if telemetry_enabled():
            append_event(
                'run_start',
                role=getattr(plan.role, 'value', str(plan.role)),
                run_id=run_id,
                history_len=len(history or []),
                estimated_tokens=estimate_history_tokens(history or []),
                input_preview=(plan.prompt.current_input or '')[:240],
                sid=sid(),
            )
        run_sid = lazyllm.globals._sid
        helper = _sh.StreamCallHelper(agent, init_sid=False, on_cancel=lambda: request_cancel(run_sid))
        kwargs = {'llm_chat_history': history} if history is not None else {}
        execution_options = getattr(plan, 'execution_options', None)
        llm_config = getattr(execution_options, 'llm_config', None)
        finished_model_calls: set[str] = set()
        failed = True
        stream = helper.astream(plan.prompt.current_input, **kwargs)
        try:
            async for item in stream:
                if is_model_failure_event(item) and getattr(agent, '_model_fallback_state', None) is None:
                    item = await asyncio.to_thread(
                        refine_unavailable_model_event,
                        item,
                        llm_config,
                    )
                self._record_finished_model_call(item, finished_model_calls)
                yield 'event', item
            try:
                result = helper.future.result()
            except Exception as exc:
                failed = True
                if any(getattr(error, '_model_fallback_local_failure', False)
                       for error in self._exception_chain(exc)):
                    yield 'event', {'tag': 'model_fallback_failed', 'fallback_code': 'runtime_failure'}
                terminal = self._find_model_terminal(exc)
                if terminal:
                    terminal_summary = {key: terminal.get(key) for key in (
                        'model_call_id', 'kind', 'finish', 'attempt_count', 'duration_ms', 'usage')}
                    lazyllm.LOG.warning(f'[AgentExecutor] failed model call terminal: {terminal_summary}')
                model_call_id = str((terminal or {}).get('model_call_id') or '')
                if terminal and model_call_id not in finished_model_calls:
                    if getattr(agent, '_model_fallback_state', None) is None:
                        terminal = await asyncio.to_thread(
                            refine_unavailable_model_terminal,
                            terminal,
                            llm_config,
                        )
                    yield 'event', {
                        'tag': 'runtime_event',
                        'runtime_event': {
                            'schema_version': 1,
                            'event_id': uuid.uuid4().hex,
                            'type': 'model_call_finished',
                            'data': terminal,
                        },
                    }
                lazyllm.LOG.exception(
                    f'[AgentExecutor] agent future raised: {type(exc).__name__}: {exc}'
                )
                raise
            failed = False
            if getattr(execution_options, 'directory_runtime', None) is not None:
                await asyncio.to_thread(execution_options.directory_runtime.finish)
            yield 'final', result
        finally:
            try:
                await stream.aclose()
            finally:
                if repeat_monitor is not None:
                    repeat_monitor.reset()
                if notice_buffer is not None:
                    notice_buffer.clear()
                if telemetry_enabled():
                    append_event(
                        'run_end',
                        role=getattr(plan.role, 'value', str(plan.role)),
                        run_id=run_id,
                        ok=not failed,
                        sid=run_sid,
                    )

    @staticmethod
    def _record_finished_model_call(item: Any, seen: set[str]) -> None:
        if not isinstance(item, dict) or item.get('tag') != 'runtime_event': return
        event = item.get('runtime_event')
        if not isinstance(event, dict) or event.get('type') != 'model_call_finished': return
        data = event.get('data')
        if isinstance(data, dict) and data.get('model_call_id'):
            seen.add(str(data['model_call_id']))

    @staticmethod
    def _exception_chain(exc: Exception):
        seen = set()
        while exc is not None and id(exc) not in seen:
            seen.add(id(exc))
            yield exc
            exc = exc.__cause__ or exc.__context__

    @staticmethod
    def _find_model_terminal(exc: Exception) -> Optional[dict[str, Any]]:
        for error in AgentExecutor._exception_chain(exc):
            if getattr(error, '_model_fallback_local_failure', False):
                return None
            terminal = getattr(error, 'terminal', None)
            if terminal is not None:
                if getattr(terminal, 'attempt_count', None) == 0:
                    return None
                public_dict = getattr(terminal, 'public_dict', None)
                result = public_dict() if callable(public_dict) else terminal
                return result
        return None

    def run(self, llm: Any, plan: AgentRunPlan) -> Any:
        """Run a one-shot agent while preserving ReactAgent's synchronous API."""
        agent = self.create_agent(llm, plan)
        return agent(plan.prompt.current_input)
