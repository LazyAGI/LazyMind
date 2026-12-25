"""Out-of-process LazyMind Workflow Executor.

The worker talks to Workflow Runtime exclusively through the fenced HTTP
protocol. It reuses the ordinary LazyMind SubAgent runtime and mirrors its
events through Core's generic SubAgent event API, preserving Chat/Task streams.
"""
from __future__ import annotations

import asyncio
import base64
import hashlib
import inspect
import json
import logging
import os
import pathlib
import re
import threading
from contextlib import aclosing
from typing import Any, Dict, Optional
from urllib.parse import urlparse

import httpx

from lazymind.config import config
from lazymind.chat.workflow.client import RemoteExecutorClient
from lazymind.chat.workflow.execution_policy import bounded_frames, policy_for
from lazymind.chat.engine.agent_runtime.env_runtime import inject_runtime_env
from lazymind.chat.engine.tools.workspace_context import workflow_execution_scope

LOG = logging.getLogger(__name__)

_active_attempts: set[tuple[str, str]] = set()
_active_attempts_lock = threading.Lock()


def workflow_attempt_is_running(attempt_id: str, lease_token: str) -> bool:
    """Include setup and cleanup, not just the Agent's token stream."""
    with _active_attempts_lock:
        return (attempt_id, lease_token) in _active_attempts


def _base_url() -> str:
    return str(config['core_service_url'] or config['core_api_url']).rstrip('/')


class RemoteWorkflowExecutor:
    def __init__(self) -> None:
        self.base_url = _base_url()
        self.executor_id = os.getenv('LAZYMIND_WORKFLOW_EXECUTOR_ID', 'lazymind-remote-1')
        self.token = os.getenv('LAZYMIND_WORKFLOW_EXECUTOR_TOKEN', '').strip()
        self.poll_seconds = float(os.getenv('LAZYMIND_WORKFLOW_EXECUTOR_POLL_SECONDS', '0.5'))
        self.heartbeat_seconds = float(os.getenv('LAZYMIND_WORKFLOW_EXECUTOR_HEARTBEAT_SECONDS', '10'))
        self.concurrency = max(1, int(os.getenv('LAZYMIND_WORKFLOW_EXECUTOR_CONCURRENCY', '4')))
        self.runtime = RemoteExecutorClient(self.base_url, self.executor_id, 'lazymind', self.token)

    async def run_forever(self) -> None:
        semaphore = asyncio.Semaphore(self.concurrency)
        running: set[asyncio.Task[Any]] = set()
        async with httpx.AsyncClient(timeout=30.0) as client:
            while True:
                acquired = False
                try:
                    await semaphore.acquire()
                    acquired = True
                    response = await self.runtime.claim(client)
                    if response.status_code == 404:
                        semaphore.release()
                        acquired = False
                        await asyncio.sleep(self.poll_seconds)
                        continue
                    claim = self.runtime.data(response)

                    async def execute(value: Dict[str, Any]) -> None:
                        try:
                            await self._run_claim(client, value)
                        except Exception:
                            LOG.exception('remote Workflow Attempt execution failed')
                        finally:
                            semaphore.release()
                    task = asyncio.create_task(execute(claim))
                    acquired = False
                    running.add(task)
                    task.add_done_callback(running.discard)
                except asyncio.CancelledError:
                    raise
                except Exception:
                    if acquired:
                        semaphore.release()
                    LOG.exception('remote Workflow Executor iteration failed')
                    await asyncio.sleep(self.poll_seconds)

    async def _run_claim(self, client: httpx.AsyncClient, claim: Dict[str, Any]) -> None:
        execution = (str(claim['attempt_id']), str(claim['lease_token']))
        with _active_attempts_lock:
            _active_attempts.add(execution)
        try:
            await self._execute_claim(client, claim)
        finally:
            with _active_attempts_lock:
                _active_attempts.discard(execution)
            # A fenced lease stops publication immediately, but only executor
            # exit confirms tools have finished. Never acknowledge from heartbeat.
            await self.runtime.acknowledge_stop(client, str(claim['attempt_id']), str(claim['lease_token']))

    async def _execute_claim(self, client: httpx.AsyncClient, claim: Dict[str, Any]) -> None:
        attempt_id = str(claim['attempt_id'])
        lease = str(claim['lease_token'])
        task_id = ''
        try:
            context = await self.runtime.context(client, attempt_id, lease)
            if context.get('objective_ref') == '#/prompt':
                objective = str(context.get('prompt') or '')
                if context.get('objective'):
                    objective += '\n\nRuntime objective:\n' + str(context['objective'])
                context['objective'] = objective
            metadata = context.get('metadata') or {}
            task_id = str(metadata.get('task_id') or attempt_id)
            spec = await self.runtime.execution_spec(client, task_id, lease)
            from .external_model import model_config
            spec['llm_config'] = model_config(
                context, self.base_url, attempt_id, lease, spec.get('llm_config'))
            task = dict(spec.get('task') or {})
            workspace = str(spec['workspace_path'])
            pathlib.Path(workspace).mkdir(parents=True, exist_ok=True)
            inputs = await self._resolve_inputs(client, attempt_id, lease, context, workspace)
        except Exception as exc:
            # A claimed Attempt must never remain stuck merely because Host setup
            # failed before the SubAgent stream started.
            message = f'executor setup failed: {exc}'
            await self.runtime.fail(client, attempt_id, lease, message)
            # Keep the ordinary SubAgent projection in sync with the authoritative
            # Attempt. Without this terminal event the task remains pending forever
            # even though Workflow Runtime has already marked the Attempt failed.
            if task_id:
                try:
                    await self.runtime.task_event(client, task_id, lease, {
                        'type': 'error', 'status': 'failed', 'message': message,
                    })
                except Exception:
                    LOG.exception('failed to mirror Workflow setup failure to SubAgent task %s', task_id)
            return

        # The fenced context and execution spec above establish the Attempt.
        # Trust covers every step/check (including checkpoint-only retries),
        # and is reset on completion, failure or cancellation.
        with workflow_execution_scope():
            stopped = threading.Event()
            lease_lost = threading.Event()

            def heartbeat() -> None:
                with httpx.Client(timeout=5.0) as heartbeat_client:
                    while not stopped.wait(self.heartbeat_seconds):
                        try:
                            self.runtime.heartbeat_sync(heartbeat_client, attempt_id, lease)
                        except Exception:
                            lease_lost.set()
                            self._cancel_subagent(task_id)
                            return

            heartbeat_thread = threading.Thread(
                target=heartbeat, name=f'workflow-heartbeat-{attempt_id}', daemon=True)
            heartbeat_thread.start()
            artifacts: list[Dict[str, Any]] = []
            check_artifacts: list[Dict[str, Any]] = []
            summary = ''
            control: Dict[str, Any] = {}
            failure: Optional[str] = None
            failure_code = 'LAZYMIND_EXECUTION_FAILED'
            terminal_event: Optional[Dict[str, Any]] = None
            post_step_checkpoint = None
            from .publication_barrier import PublicationBarrier
            publication_barrier = PublicationBarrier(lease_lost)
            try:
                from lazymind.chat.engine.subagent.runner import run_subagent_stream
                params = dict(spec.get('params') or {})
                # Scope public milestones to the immutable current-step contract.
                params['_display_plan_scope'] = {
                    'prompt': context.get('prompt') or '',
                    'acceptance_criteria': context.get('acceptance_criteria') or [],
                }
                output_types = dict(context.get('declared_output_types') or {})
                if output_types:
                    params['output_slot_types'] = output_types
                input_types = dict(context.get('declared_input_types') or {})
                input_transports = self._resolved_input_transports(context, inputs)
                direct_value_slots = sorted(
                    slot for slot, transport in input_transports.items()
                    if transport in {'value', 'reference'}
                )
                # Workflow bindings are typed execution inputs, not user uploads. The
                # compiled step may request values, references, or fenced local paths.
                # Keep every form out of attachment-only tools.
                params['remote_inputs'] = inputs
                params['remote_input_bindings'] = context.get('inputs') or {}
                params['remote_input_types'] = input_types
                params['remote_input_transports'] = input_transports
                params['remote_input_value_slots'] = direct_value_slots
                params['remote_prior_outputs'] = dict(context.get('prior_outputs') or {})
                task.update({
                    'id': task_id,
                    'params': params,
                    'workspace_path': workspace,
                    'input_slots': task.get('input_slots') or [],
                    'output_slots': task.get('output_slots') or [],
                })
                # Both executors receive the same pinned Skills and constraints.
                # Native tool bindings remain in the task; they do not replace
                # the package's shared business instructions.
                execution = context.get('execution') or {}
                if execution.get('output_validator') == 'paper-agent-v1':
                    params['_paper_execution'] = {
                        'session_id': context['session_id'], 'attempt_id': context['attempt_id'],
                        'revision': context['workflow_revision'], 'step_id': context['step_id'],
                        'bindings': context.get('inputs') or {},
                        'request': context.get('user_request') or '',
                        'launch_request': context.get('launch_request') or '',
                        'lease_hash': hashlib.sha256(lease.encode()).hexdigest(), 'check_liveness': True,
                        'knowledge_scope': context.get('knowledge_scope'),
                        'available_tools': [tool['name'] for tool in execution.get('tools', [])
                                            if tool.get('source') == 'package'],
                    }

                shared_instructions = [str(value) for value in execution.get('constraints', [])]
                if metadata.get('adaptive_enabled') == 'true':
                    from .acceptance_policy import REQUIREMENT_INTERPRETATION
                    shared_instructions.append(REQUIREMENT_INTERPRETATION)
                # Core's immutable attempt context owns runtime-only instructions
                # (including answered clarification and adaptive trial evidence).
                # execution_spec.params predates dispatch and does not contain
                # these refinements. Deliver them to the model without editing
                # the reusable workflow prompt or inheriting stale parent goals.
                if context.get('instruction'):
                    shared_instructions.append(
                        'Instructions for this execution attempt only:\n' + str(context['instruction']))
                prior_outputs = context.get('prior_outputs') or {}
                if prior_outputs:
                    task['input_slots'] = sorted(set(task.get('input_slots') or []) | set(prior_outputs))
                    shared_instructions.append(
                        'Read-only sources from BEFORE this adaptive trial (not current outputs): '
                        + json.dumps(prior_outputs, ensure_ascii=False)
                        + '. For prior content you need to revise, use these exact input aliases with get_artifact '
                        'if its full value is not already supplied in the bound inputs. Do not reread every '
                        'unchanged configuration value. '
                        'The normal output slots were invalidated for this new attempt; do not use '
                        'find_artifact on those output slots to locate the old source. Publish new results '
                        'only to the original declared output slots; never overwrite the source file. '
                        'These are YOUR OWN earlier outputs supplied as revision sources, not upstream '
                        'authority. Correct their known defects in the new outputs according to the current '
                        'bound inputs and runtime amendments. Do not report_workflow_input_conflict on '
                        'these aliases or delegate their repair to an upstream producer: this step owns '
                        'that repair. Real conflicts in other steps\' bound outputs must still be reported.')
                for skill in execution.get('skill_files', []):
                    shared_instructions.append(
                        f"Pinned workflow Skill ({skill['path']}):\n{skill['content']}")
                if shared_instructions:
                    task['objective'] = '\n\n'.join([
                        str(task.get('objective') or context.get('objective') or context.get('prompt') or ''),
                        'Shared workflow instructions (apply to every executor):',
                        *shared_instructions,
                    ])
                checkpoint = context.get('post_step_checkpoint')
                if checkpoint:
                    # Core pins this completed execution only when retrying its
                    # configuration gate. Publish under the new fenced attempt so
                    # normal output validation and route selection still apply.
                    if checkpoint.get('workflow_revision') != context.get('workflow_revision'):
                        raise RuntimeError('post-step checkpoint revision mismatch')
                    # The resumed gate has no SubAgent to initialize request-scoped
                    # models. Use the fresh configuration loaded by Core, otherwise
                    # dynamic roles would still appear missing (or belong to another task).
                    import lazyllm
                    from lazymind.model_config import inject_model_config
                    from lazymind.chat.engine.tool_auth import inject_tool_config
                    from lazymind.chat.engine.subagent.runner import _build_agentic_config
                    lazyllm.globals._init_sid(sid=task_id)
                    lazyllm.locals._init_sid(sid=task_id)
                    lazyllm.globals['config']['dynamic_model_configs'] = {}
                    inject_model_config(spec.get('llm_config'))
                    inject_tool_config(spec.get('tool_config'))
                    inject_runtime_env(spec.get('user_env_vars'))
                    agentic_config = _build_agentic_config(task, params, 'workflow_step')
                    agentic_config['_workspace_execution'] = {
                        'task_id': task_id, 'attempt_id': attempt_id,
                        'generation': str(claim.get('fencing_generation') or ''),
                        'lease_token': lease,
                    }
                    agentic_config['system_mcp_config'] = spec.get('system_mcp_config') or []
                    agentic_config['disabled_tools'] = spec.get('disabled_tools') or []
                    agentic_config['_subagent_workspace'] = workspace
                    lazyllm.globals['agentic_config'] = agentic_config
                    artifacts = list(checkpoint['artifacts'])
                    check_artifacts = list(checkpoint.get('check_artifacts', artifacts))
                    summary = str(checkpoint.get('summary') or '')
                    control = dict(checkpoint.get('control') or {})
                    for artifact in artifacts:
                        await self.runtime.artifact(client, attempt_id, lease, artifact)
                        await self.runtime.task_event(client, task_id, lease, {
                            'type': 'artifact', **artifact,
                        })
                    terminal_event = {
                        'type': 'done', 'status': 'succeeded',
                        'summary': summary, 'control': control,
                    }
                else:
                    initial_steps = list(spec.get('steps') or [])
                    stream = run_subagent_stream(
                        task_id=task_id,
                        publication_barrier=publication_barrier,
                        resume=bool(initial_steps),
                        model_config=spec.get('llm_config'),
                        tool_config=spec.get('tool_config'),
                        user_env_vars=spec.get('user_env_vars'),
                        system_mcp_config=spec.get('system_mcp_config') or [],
                        disabled_tools=spec.get('disabled_tools') or [],
                        agent_type='workflow_step',
                        task_spec=task,
                        initial_steps=initial_steps,
                        workspace_execution={
                            'task_id': task_id, 'attempt_id': attempt_id,
                            'generation': str(claim.get('fencing_generation') or ''),
                            'lease_token': lease,
                        },
                    )
                    frames = bounded_frames(
                        stream, params, lambda: self._cancel_subagent(task_id),
                    ) if policy_for(params) else stream
                    if metadata.get('adaptive_enabled') == 'true' and context.get('acceptance_criteria'):
                        frames = self._verified_publications(
                            frames, context, inputs, workspace, spec.get('llm_config'), lease_lost,
                        )
                    async with aclosing(frames):
                        async for frame in frames:
                            event = self._parse_frame(frame)
                            if event is None:
                                continue
                            kind = event.get('type')
                            if kind == 'artifact':
                                artifact = {'slot': event.get('slot'), 'content_type': event.get('content_type'),
                                            'seq': event.get('seq', 1), 'value': event.get('value')}
                                stored_value = await self._persist_files(
                                    client, attempt_id, lease, artifact['value'],
                                    str(artifact.get('content_type') or ''), workspace)
                                check_artifact = self._inline_post_step_artifact(artifact, params, workspace)
                                artifact = {**artifact, 'value': stored_value}
                                # The ordinary Task Center projection must receive the same
                                # host-neutral value as the Workflow artifact sink.  A raw
                                # path here points into this executor's temporary workspace
                                # and is inaccessible to Core after the attempt finishes.
                                await self.runtime.task_event(client, task_id, lease, {
                                    **event, 'value': artifact['value'],
                                })
                                await self.runtime.artifact(client, attempt_id, lease, artifact)
                                artifacts.append(artifact)
                                check_artifacts.append(check_artifact or artifact)
                                publication_barrier.committed(artifact['slot'], artifact['seq'])
                            elif kind == 'publication_barrier':
                                continue
                            elif kind not in {'done', 'error'}:
                                await self.runtime.task_event(client, task_id, lease, event)

                            if kind in {'task_start', 'progress'}:
                                await self.runtime.progress(client, attempt_id, lease, {
                                    'progress': event.get('progress', 0),
                                    'phase': event.get('current_phase', kind),
                                    **({'public_display': event['public_display']}
                                       if 'public_display' in event else {})})
                            elif kind == 'done':
                                terminal_event = event
                                summary = str(event.get('summary') or '')
                                event_control = event.get('control')
                                if isinstance(event_control, dict):
                                    control = dict(event_control)
                                if event.get('status') not in {None, '', 'succeeded'}:
                                    failure = summary or str(event.get('status'))
                            elif kind == 'error':
                                terminal_event = event
                                failure = str(event.get('message') or 'LazyMind SubAgent failed')
                                failure_code = str(event.get('error_code') or 'LAZYMIND_EXECUTION_FAILED')
                if not failure and not lease_lost.is_set() and not self._was_interrupted(terminal_event):
                    try:
                        await self._run_post_step_checks(
                            client, task_id, lease, params, check_artifacts,
                        )
                    except Exception as exc:
                        failure = str(exc)
                        if 'MEDIA_CAPABILITY_DEPENDENCY_MISSING' in failure:
                            post_step_checkpoint = {
                                'workflow_revision': context.get('workflow_revision') or '',
                                'summary': summary, 'artifacts': artifacts, 'control': control,
                                'check_artifacts': check_artifacts,
                            }
                        terminal_event = {
                            'type': 'error', 'status': 'failed', 'message': failure,
                        }
            except Exception as exc:
                failure = str(exc)
                if isinstance(exc, httpx.HTTPStatusError):
                    try:
                        error = exc.response.json().get('error') or {}
                        if isinstance(error, dict) and error.get('message'):
                            failure = f"{error.get('code', 'WORKFLOW_RUNTIME_FAILED')}: {error['message']}"
                    except (ValueError, AttributeError):
                        pass
                terminal_event = {
                    'type': 'error', 'status': 'failed', 'message': failure,
                }
            finally:
                publication_barrier.close()
                stopped.set()
                heartbeat_thread.join(timeout=1)

            if lease_lost.is_set():
                return
            try:
                if self._was_interrupted(terminal_event):
                    pending = control.get('awaiting_input')
                    if pending:
                        await self.runtime.cancel(client, attempt_id, lease, input_required=pending)
                    else:
                        await self.runtime.cancel(client, attempt_id, lease)
                elif failure:
                    failure_options = {}
                    if failure_code != 'LAZYMIND_EXECUTION_FAILED':
                        failure_options['error_code'] = failure_code
                    if post_step_checkpoint is not None:
                        failure_options['post_step_checkpoint'] = post_step_checkpoint
                    await self.runtime.fail(client, attempt_id, lease, failure, **failure_options)
                else:
                    await self.runtime.complete(client, attempt_id, lease, {
                        'summary': summary, 'executor_ref': task_id, 'artifacts': artifacts,
                        **({'control': control} if control else {}),
                    })
            except httpx.HTTPStatusError as exc:
                # A Runtime completion validation error is a terminal execution
                # failure, not a reason to leave the Attempt running until expiry.
                if exc.response.status_code in {401, 409}:
                    return
                failure = str(exc)
                await self.runtime.fail(client, attempt_id, lease, failure)
                terminal_event = {'type': 'error', 'status': 'failed', 'message': failure}
            if terminal_event is not None:
                # Runtime terminal state wins first; the ordinary LazyMind event is
                # then persisted and invokes existing Chat handoff/synthetic hooks.
                await self.runtime.task_event(client, task_id, lease, terminal_event)

    async def _verified_publications(self, frames, context, inputs, workspace, llm_config, lease_lost):
        """Keep one tool's contiguous publication batch together, preserving checkpoints."""
        from .publication_verification import verify_publication
        pending = []
        checked = set(context.get('required_outputs') or []) | set(context.get('visible_outputs') or [])

        async def flush():
            artifacts = [{key: event.get(key) for key in ('slot', 'content_type', 'seq', 'value')}
                         for _, event in pending if event.get('slot') in checked]
            if artifacts:
                receipt = await asyncio.to_thread(
                    verify_publication, context, inputs, artifacts, workspace, llm_config,
                )
                # These receipts are replayed as tool calls after recovery. Keep
                # their IDs within provider limits even for long output names.
                identity = json.dumps([context['attempt_id'], artifacts[0]['slot'], artifacts[0]['seq']])
                call_id = 'publication-' + hashlib.sha256(identity.encode()).hexdigest()[:48]
                calls = {'type': 'tool_calls', 'tool_calls': [{
                    'id': call_id, 'name': 'workflow_verify_publication', 'args': {},
                }]}
                results = {'type': 'tool_results', 'tool_results': [{
                    'tool_call_id': call_id, 'name': 'workflow_verify_publication',
                    'result': json.dumps({'ok': True, 'verification': receipt}, ensure_ascii=False),
                }]}
                results['durable_tool_results'] = results['tool_results']
                if not lease_lost.is_set():
                    for event in (calls, results):
                        yield 'data: ' + json.dumps(event, ensure_ascii=False) + '\n\n'
            if not lease_lost.is_set():
                for frame, _ in pending:
                    yield frame
            pending.clear()

        async with aclosing(frames):
            async for frame in frames:
                event = self._parse_frame(frame)
                if event and event.get('type') == 'artifact':
                    pending.append((frame, event))
                    continue
                if pending:
                    if self._was_interrupted(event) or lease_lost.is_set():
                        pending.clear()
                    else:
                        async for output in flush():
                            yield output
                yield frame
            if pending and not lease_lost.is_set():
                async for output in flush():
                    yield output

    @staticmethod
    def _was_interrupted(event: Optional[Dict[str, Any]]) -> bool:
        return bool(event and event.get('status') in {'interrupted', 'cancelled', 'canceled'})

    @staticmethod
    def _inline_post_step_artifact(
        artifact: Dict[str, Any], params: Dict[str, Any], workspace: str,
    ) -> Optional[Dict[str, Any]]:
        """Keep scalar checks independent of the Host/Core file storage location."""
        slot = str(artifact.get('slot') or '')
        declared_type = (params.get('output_slot_types') or {}).get(slot)
        value = artifact.get('value')
        if (artifact.get('content_type') != 'file' or declared_type not in {'text', 'json'}
                or not isinstance(value, dict) or value.get('type') != declared_type):
            return None
        checks = (params.get('workflow_runtime') or {}).get('post_step_checks') or []
        if not any(
            check.get('step_id') == params.get('step_id')
            and slot in (check.get('arguments') or {}).values()
            for check in checks
        ):
            return None
        raw_path = value.get('path')
        if not isinstance(raw_path, str) or not raw_path.strip():
            raise ValueError(f'post-step check artifact {slot!r} has no local file')
        root = pathlib.Path(workspace).resolve()
        path = pathlib.Path(raw_path)
        path = (path if path.is_absolute() else root / path).resolve(strict=True)
        if not path.is_relative_to(root) or not path.is_file():
            raise ValueError(f'post-step check artifact {slot!r} is outside its task workspace')
        # Read the generated Host-local file, never the uploaded Core path, which
        # may belong to another machine. The published artifact stays a file.
        content = path.read_text(encoding='utf-8')
        scalar = {'data': json.loads(content)} if declared_type == 'json' else {'text': content}
        return {**artifact, 'content_type': declared_type, 'value': scalar}

    @staticmethod
    def _post_step_artifact_value(artifact: Dict[str, Any]) -> Any:
        value = artifact.get('value')
        content_type = str(artifact.get('content_type') or '').strip().lower()
        if content_type == 'text' and isinstance(value, dict):
            if isinstance(value.get('text'), str):
                return value['text']
            if isinstance(value.get('data'), str):
                return value['data']
        if content_type == 'json' and isinstance(value, dict) and 'data' in value:
            return value['data']
        return value

    async def _run_post_step_checks(
        self,
        client: httpx.AsyncClient,
        task_id: str,
        lease: str,
        params: Dict[str, Any],
        artifacts: list[Dict[str, Any]],
    ) -> None:
        """Run pinned deterministic checks without starting another SubAgent.

        The package maps function parameters to bound inputs and current step outputs.
        Chat receives ordinary tool events for the results and failure reasons.
        """
        policy = params.get('workflow_runtime') or {}
        checks = policy.get('post_step_checks') if isinstance(policy, dict) else []
        step_id = str(params.get('step_id') or '').strip()
        applicable = [
            check for check in (checks or [])
            if isinstance(check, dict)
            and str(check.get('step_id') or '').strip() == step_id
        ]
        if not applicable:
            return

        from lazymind.chat.engine.subagent.runner import load_workflow_tools

        names = list(dict.fromkeys(
            str(check.get('tool') or '').strip() for check in applicable
            if str(check.get('tool') or '').strip()
        ))
        tools = load_workflow_tools(params, names)
        values = {
            str(artifact.get('slot') or ''): self._post_step_artifact_value(artifact)
            for artifact in artifacts
            if str(artifact.get('slot') or '')
        }
        for index, check in enumerate(applicable, start=1):
            name = str(check.get('tool') or '').strip()
            function = tools.get(name)
            if function is None:
                raise RuntimeError(
                    f'deterministic post-step check tool is unavailable: {name}'
                )
            mapping = check.get('arguments') or {}
            if not isinstance(mapping, dict):
                raise RuntimeError(
                    f'deterministic post-step check arguments are invalid: {name}'
                )
            arguments: Dict[str, Any] = {}
            for parameter, material in mapping.items():
                material_id = str(material or '').strip()
                if material_id not in values:
                    raise RuntimeError(
                        f'deterministic post-step check input is missing: {material_id}'
                    )
                arguments[str(parameter)] = values[material_id]
            inputs = params.get('remote_inputs') or {}
            for parameter, material in (check.get('input_arguments') or {}).items():
                if parameter in arguments:
                    raise RuntimeError(f'duplicate post-step check argument: {parameter}')
                if material not in inputs:
                    raise RuntimeError(f'deterministic post-step check input is not bound: {material}')
                arguments[parameter] = inputs[material]
            artifacts_argument = str(check.get('artifacts_argument') or '').strip()
            if artifacts_argument:
                if artifacts_argument in arguments:
                    raise RuntimeError(f'duplicate post-step check argument: {artifacts_argument}')
                arguments[artifacts_argument] = artifacts
            call_id = f'post-step-check-{index}'
            await self.runtime.task_event(client, task_id, lease, {
                'type': 'tool_calls',
                'tool_calls': [{
                    'id': call_id, 'name': name, 'args': arguments,
                }],
            })
            try:
                result = function(**arguments)
                if inspect.isawaitable(result):
                    result = await result
            except Exception as exc:
                await self.runtime.task_event(client, task_id, lease, {
                    'type': 'tool_results',
                    'tool_results': [{
                        'id': call_id, 'name': name,
                        'result': {'ok': False, 'value': str(exc)},
                    }],
                })
                raise RuntimeError(str(exc)) from exc
            await self.runtime.task_event(client, task_id, lease, {
                'type': 'tool_results',
                'tool_results': [{
                    'id': call_id, 'name': name,
                    'result': {'ok': True, 'value': result},
                }],
            })

    @staticmethod
    def _input_resource_binding(value: Any) -> bool:
        if isinstance(value, dict):
            return value.get('source_type') == 'input_resource'
        if isinstance(value, list) and value:
            return all(
                isinstance(item, dict) and item.get('source_type') == 'input_resource'
                for item in value
            )
        return False

    @staticmethod
    def _artifact_binding(value: Any) -> bool:
        if isinstance(value, dict):
            return value.get('source_type') == 'artifact'
        if isinstance(value, list) and value:
            return all(
                isinstance(item, dict) and item.get('source_type') == 'artifact'
                for item in value
            )
        return False

    @classmethod
    def _infer_artifact_input_type(cls, binding: Any, items: list[Dict[str, Any]]) -> str:
        """Recover typed artifact envelopes from older Core context responses."""
        if not cls._artifact_binding(binding) or not items:
            return ''
        values = []
        for item in items:
            if str(item.get('mime_type') or '').lower() != 'application/json':
                return ''
            try:
                value = json.loads(base64.b64decode(str(item.get('content_base64') or '')))
            except (ValueError, TypeError, json.JSONDecodeError):
                return ''
            if not isinstance(value, dict):
                return ''
            values.append(value)
        if all(isinstance(value.get('text'), str) for value in values):
            return 'text'
        if all('data' in value for value in values):
            return 'json'
        image_suffixes = {'.jpg', '.jpeg', '.png', '.gif', '.webp', '.bmp', '.tif', '.tiff'}
        paths = [
            value.get('path') or value.get('image_url') or value.get('url')
            for value in values
        ]
        if all(
            isinstance(path, str)
            and pathlib.Path(urlparse(path).path).suffix.lower() in image_suffixes
            for path in paths
        ):
            return 'image'
        return ''

    @classmethod
    def _direct_input_value_slots(cls, context: Dict[str, Any]) -> set[str]:
        input_types = context.get('declared_input_types') or {}
        input_transports = context.get('declared_input_transports') or {}
        bindings = context.get('inputs') or {}
        if not isinstance(input_types, dict) or not isinstance(bindings, dict):
            return set()
        return {
            str(material) for material in bindings
            if str(input_transports.get(str(material)) or 'auto').strip().lower() != 'path'
            if str(input_types.get(str(material)) or '').strip().lower()
            in {'text', 'json', 'image'}
        }

    @staticmethod
    def _resolved_input_transports(
        context: Dict[str, Any], inputs: Dict[str, Any],
    ) -> Dict[str, str]:
        input_types = context.get('declared_input_types') or {}
        declared = context.get('declared_input_transports') or {}
        result: Dict[str, str] = {}
        for material, value in inputs.items():
            material_type = str(input_types.get(str(material)) or '').strip().lower()
            transport = str(declared.get(str(material)) or 'auto').strip().lower()
            if transport != 'auto':
                result[str(material)] = transport
                continue
            if material_type in {'text', 'json'}:
                result[str(material)] = 'value'
                continue
            if material_type == 'image':
                items = value if isinstance(value, list) else [value]
                result[str(material)] = (
                    'reference' if items and all(isinstance(item, dict) for item in items)
                    else 'path'
                )
                continue
            result[str(material)] = 'path'
        return result

    @staticmethod
    def _decode_input_value(item: Dict[str, Any], material_type: str) -> Any:
        content = base64.b64decode(str(item.get('content_base64') or ''))
        try:
            text = content.decode('utf-8')
        except UnicodeDecodeError as exc:
            if material_type == 'image':
                return None
            raise ValueError('scalar Workflow input must be valid UTF-8') from exc
        parsed: Any = None
        parsed_ok = False
        try:
            parsed = json.loads(text)
            parsed_ok = True
        except json.JSONDecodeError:
            pass
        if material_type == 'json':
            if not parsed_ok:
                raise ValueError('json Workflow input must contain valid JSON')
            # Durable JSON artifacts use {"data": ...} as their storage envelope.
            if isinstance(parsed, dict) and 'data' in parsed:
                return parsed['data']
            return parsed
        if material_type == 'text':
            # Durable text artifacts use {"text": ...}; external text resources
            # remain ordinary UTF-8 strings even when their contents look like JSON.
            mime_type = str(item.get('mime_type') or '').lower()
            if mime_type == 'application/json' and isinstance(parsed, dict):
                if isinstance(parsed.get('text'), str):
                    return parsed['text']
                if 'data' in parsed and isinstance(parsed['data'], str):
                    return parsed['data']
            return text
        if material_type == 'image':
            # Public image artifacts are sent by Core as a small JSON reference;
            # uploaded images are binary and must still be materialized locally.
            if isinstance(parsed, dict):
                path = parsed.get('path') or parsed.get('image_url') or parsed.get('url')
                if isinstance(path, str) and path.strip():
                    value = dict(parsed)
                    value['path'] = path.strip()
                    return value
            return None
        return text

    async def _resolve_inputs(self, client: httpx.AsyncClient, attempt: str, lease: str,
                              context: Dict[str, Any], workspace: str) -> Dict[str, Any]:
        result: Dict[str, Any] = {}
        root = pathlib.Path(workspace) / 'inputs'
        direct_slots = self._direct_input_value_slots(context)
        input_types = context.get('declared_input_types') or {}
        input_transports = context.get('declared_input_transports') or {}
        if not isinstance(input_types, dict):
            input_types = {}
        if not isinstance(input_transports, dict):
            input_transports = {}
        bindings = context.get('inputs') or {}
        for material, binding in bindings.items():
            value = await self.runtime.input(client, attempt, lease, str(material))
            is_list = isinstance(value.get('items'), list)
            items = value.get('items') if is_list else [value]
            material_type = str(input_types.get(str(material)) or '').strip().lower()
            inferred_type = ''
            if not material_type:
                inferred_type = self._infer_artifact_input_type(binding, items)
                if inferred_type:
                    material_type = inferred_type
                    input_types[str(material)] = inferred_type
                    context['declared_input_types'] = input_types
            transport = str(input_transports.get(str(material)) or 'auto').strip().lower()
            if transport != 'path' and (
                transport == 'value' or str(material) in direct_slots or inferred_type
            ) and material_type in {'text', 'json'}:
                values = [self._decode_input_value(item, material_type) for item in items]
                result[str(material)] = values if is_list else values[0]
                continue
            if transport != 'path' and material_type == 'image':
                references = [self._decode_input_value(item, material_type) for item in items]
                if all(reference is not None for reference in references):
                    result[str(material)] = references if is_list else references[0]
                    continue
                if transport == 'reference':
                    raise ValueError(
                        f'image Workflow input {material!r} does not contain a durable reference'
                    )
            paths = []
            list_root = root
            if is_list:
                safe_material = re.sub(r'[^0-9A-Za-z_.-]+', '_', str(material)).strip('._') or 'input'
                list_root = root / safe_material
                list_root.mkdir(parents=True, exist_ok=True)
            else:
                list_root.mkdir(parents=True, exist_ok=True)
            for index, item in enumerate(items, start=1):
                if material_type == 'image':
                    image_reference = self._decode_input_value(item, material_type)
                    if image_reference is not None:
                        paths.append(image_reference)
                        continue
                name = pathlib.Path(str(item.get('name') or material)).name or str(material)
                if is_list:
                    name = f'{index:04d}_{name}'
                target = list_root / name
                target.write_bytes(base64.b64decode(str(item.get('content_base64') or '')))
                paths.append(str(target))
            result[str(material)] = paths if is_list else paths[0]
        return result

    async def _persist_files(self, client: httpx.AsyncClient, attempt: str, lease: str,
                             value: Any, content_type: str, workspace: str) -> Any:
        if not isinstance(value, dict) or content_type not in {'file', 'file_list', 'image'}:
            return value
        result = dict(value)
        keys = ['path'] if content_type in {'file', 'image'} else ['paths']
        for key in keys:
            paths = result.get(key)
            scalar = isinstance(paths, str)
            values = [paths] if scalar else paths if isinstance(paths, list) else []
            persisted = []
            for raw in values:
                raw_text = str(raw)
                if raw_text.startswith((
                    'http://', 'https://', '/static-files/', '/api/core/static-files/',
                )):
                    persisted.append(raw_text)
                    continue
                path = pathlib.Path(raw_text)
                if not path.is_absolute():
                    path = pathlib.Path(workspace) / path
                try:
                    resolved = path.resolve(strict=True)
                    resolved.relative_to(pathlib.Path(workspace).resolve())
                    stable_path = await self.runtime.upload_artifact_file(
                        client, attempt, lease, resolved.name, resolved.read_bytes())
                    if content_type == 'image' and scalar:
                        result.setdefault('filename', resolved.name)
                    persisted.append(stable_path)
                except (OSError, ValueError):
                    persisted.append('')
            result[key] = persisted[0] if scalar and persisted else persisted
        return result

    @staticmethod
    def _parse_frame(frame: str) -> Optional[Dict[str, Any]]:
        line = frame.strip()
        if not line or line == 'data: [DONE]':
            return None
        if line.startswith('data:'):
            line = line[5:].strip()
        try:
            value = json.loads(line)
        except ValueError:
            return None
        return value if isinstance(value, dict) else None

    @staticmethod
    def _cancel_subagent(task_id: str) -> None:
        """Use the ordinary LazyMind cancellation channel; no Workflow-only loop."""
        try:
            from lazymind.chat.engine.agent_runtime.cancellation import request_cancel
            request_cancel(task_id)
        except Exception:
            LOG.exception('failed to cancel LazyMind SubAgent task %s', task_id)


_worker_thread: Optional[threading.Thread] = None


def start_remote_workflow_executor() -> None:
    global _worker_thread
    if _worker_thread is not None:
        return
    worker = RemoteWorkflowExecutor()
    _worker_thread = threading.Thread(
        target=lambda: asyncio.run(worker.run_forever()),
        name='lazymind-workflow-executor', daemon=True)
    _worker_thread.start()
