from __future__ import annotations

import errno
import hashlib
import json
from pathlib import Path
import time
import uuid
from collections import Counter
from contextlib import contextmanager, nullcontext
from dataclasses import dataclass, replace
from typing import Any

import lazyllm
from lazyllm.common import HandledException
from lazyllm.tools.agent import (
    HostFileAccess,
    PreparedToolCall,
    ToolExecutionBatch,
    ToolExecutionDisposition,
    ToolExecutionRecord,
    ToolExecutionError,
)
from lazyllm.tools.agent.toolError import tool_failure
from .workspace_authorization import WorkspaceAuthorization
from .workspace_policy import WorkspaceAuthorizationPolicy
from lazyllm.tools.agent import AuthorizationDecision
from lazymind.chat.engine.tools.host_access_guard import host_access_scope
from lazymind.chat.engine.tools.workspace_context import (
    ToolResolutionContext, WorkspaceContext,
    tool_resolution_scope, workspace_permission_scope, thaw,
)
from .cancellation import UserCancelledError
from .skill_errors import classify_skill_failure

from lazymind.chat.engine.agent_runtime.env_redaction import redact_session_env_arguments
from .telemetry import append_event, emit_tool_call, emit_tool_result


_EXPANDED_BUDGET_TOOLS = {
    'advance_step',
    'advance_ready_steps',
    'advance_step_and_hand_off',
    'resume_and_rerun_step',
    'create_workflow_draft',
    'create_subagent',
}
_MAX_TOOL_LOG_CHARS = 800
_RESULT_LOG_KEYS = (
    'target', 'display_name', 'kind', 'file_id', 'offset', 'end_line',
    'total_lines', 'eof', 'next_offset', 'limit', 'pattern', 'total',
    'truncated', 'status', 'filename', 'corpus', 'skipped', 'channels',
)
_REPEATED_CALL_THRESHOLD = 2


def _requires_expanded_budget(tool_name: str) -> bool:
    return tool_name in _EXPANDED_BUDGET_TOOLS or tool_name.startswith('trigger_')


def _tool_call_session_id() -> str:
    cfg = lazyllm.globals.get('agentic_config') or {}
    if isinstance(cfg, dict) and cfg.get('session_id'):
        return str(cfg['session_id'])
    try:
        return str(getattr(lazyllm.globals, '_sid', '') or '')
    except Exception:
        return ''


def _compact_json(value: Any, limit: int = _MAX_TOOL_LOG_CHARS) -> str:
    try:
        text = json.dumps(value, ensure_ascii=False, default=str)
    except Exception:
        text = str(value)
    if len(text) > limit:
        return text[:limit] + f'...<{len(text) - limit} more chars>'
    return text


def _stable_digest(value: Any) -> str | None:
    try:
        normalized = json.dumps(
            thaw(value),
            ensure_ascii=False,
            sort_keys=True,
            separators=(',', ':'),
        )
    except (TypeError, ValueError):
        return None
    return hashlib.sha256(normalized.encode('utf-8')).hexdigest()


def _summarize_tool_result(result: Any) -> dict[str, Any]:
    summary: dict[str, Any] = {}
    if not isinstance(result, dict):
        summary['result_type'] = type(result).__name__
        return summary
    if 'ok' in result:
        summary['ok'] = result.get('ok')
    for key in ('error_type', 'dependency', 'exit_code'):
        if key in result:
            summary[key] = str(result[key])[:240]
    msg = result.get('msg')
    if msg:
        summary['msg'] = str(msg)[:240]
    value = result.get('value') if 'value' in result else result
    if not isinstance(value, dict):
        return summary
    if 'success' in value:
        summary['success'] = value.get('success')
    error = value.get('error')
    if isinstance(error, dict) and error.get('reason'):
        summary['error'] = str(error.get('reason'))[:240]
    payload = value.get('result') if isinstance(value.get('result'), dict) else value
    if not isinstance(payload, dict):
        return summary
    for key in _RESULT_LOG_KEYS:
        if key in payload and payload[key] is not None:
            summary[key] = payload[key]
    matches = payload.get('matches')
    if isinstance(matches, list):
        summary['match_count'] = len(matches)
    footer = payload.get('footer')
    if isinstance(footer, str) and footer.strip():
        summary['footer'] = footer.strip()[:240]
    return summary


def _format_log_fields(fields: dict[str, Any]) -> str:
    parts: list[str] = []
    for key, value in fields.items():
        if value is None:
            continue
        rendered = _compact_json(value, 240) if isinstance(value, (dict, list)) else str(value)
        parts.append(f'[{key}={rendered}]')
    return ' '.join(parts)


def _log_tool_call(event: str, name: str, **fields: Any) -> None:
    extras = _format_log_fields(fields)
    suffix = f' {extras}' if extras else ''
    lazyllm.LOG.info(
        f'[ToolCall] [sid={_tool_call_session_id()}] [event={event}] [name={name}]{suffix}'
    )


@dataclass(frozen=True)
class _FailureBatchDecision:
    pending_indices: tuple[int, ...]
    blocked_results: dict[int, Any]
    duplicate_sources: dict[int, int]


class ToolCallQuota:
    """Cap how many times a tool may execute in one agent run."""

    def __init__(self, call_limits: dict[str, int] | None = None, observer=None):
        self._observer = observer
        self._limits = {str(name): int(limit) for name, limit in (call_limits or {}).items()}
        self._counts: Counter = Counter()
        self._publish_budget()

    def _publish_budget(self):
        if self._observer is not None:
            names = set(self._counts) | {name for name in self._limits if not name.endswith('*')}
            self._observer({name: {'limit': limit, 'used': self._counts[name],
                                   'remaining': max(0, limit - self._counts[name])}
                            for name in sorted(names) if (limit := self._limit_for(name)) is not None})

    def _limit_for(self, name: str) -> int | None:
        if name in self._limits:
            return self._limits[name]
        for pattern, limit in self._limits.items():
            if pattern.endswith('*') and name.startswith(pattern[:-1]):
                return limit
        return None

    def decide(self, prepared_calls: list[PreparedToolCall]) -> dict[int, Any]:
        blocked: dict[int, Any] = {}
        pending = Counter()
        for index, prepared in enumerate(prepared_calls):
            if not prepared.ready:
                continue
            name = prepared.tool_name
            limit = self._limit_for(name)
            if limit is None:
                continue
            projected = self._counts[name] + pending[name] + 1
            if projected > limit:
                blocked[index] = FailureRetryPolicy._blocked(
                    name,
                    f'{name} exceeded the per-step call cap ({limit}). '
                    'Use the locator/path already returned; do not page or re-validate in a loop.',
                )
                continue
            pending[name] += 1
        return blocked

    def observe(self, records: list[ToolExecutionRecord]) -> None:
        for record in records:
            if record.disposition is ToolExecutionDisposition.EXECUTED:
                self._counts[record.tool_name] += 1
        self._publish_budget()


class FailureRetryPolicy:
    """Preserve configured hard failure budgets independently of repeat notices."""

    def __init__(self, failure_limits: dict[str, int] | None = None):
        self._failure_limits = dict(failure_limits or {})
        self._consecutive_failures: dict[str, int] = {}
        self._failed_signatures: set[str] = set()

    @staticmethod
    def _failed(result: Any) -> bool:
        return (isinstance(result, dict) and result.get('ok') is False
                and not result.get('needs_configuration'))

    @staticmethod
    def _signature(prepared: PreparedToolCall) -> str:
        arguments = prepared.validated_arguments
        if arguments is None:
            arguments = prepared.arguments
        digest = _stable_digest(arguments) or str(arguments)
        return f'{prepared.tool_name}:{digest}'

    @staticmethod
    def _blocked(name: str, message: str) -> dict[str, Any]:
        return tool_failure(f'[Repeated Tool Failure] {name}: {message}')

    def decide(
        self,
        prepared_calls: list[PreparedToolCall],
        independent_indices: set[int] | None = None,
    ) -> _FailureBatchDecision:
        pending_indices = []
        blocked_results: dict[int, Any] = {}
        duplicate_sources: dict[int, int] = {}
        pending_signatures: dict[str, int] = {}
        for index, prepared in enumerate(prepared_calls):
            name = prepared.tool_name
            limit = self._failure_limits.get(name)
            if limit is None or not prepared.ready:
                pending_indices.append(index)
                continue
            signature = self._signature(prepared)
            if signature in self._failed_signatures:
                blocked_results[index] = self._blocked(
                    name,
                    'this exact call already failed; do not retry it with the same arguments.',
                )
                continue
            failures = self._consecutive_failures.get(name, 0)
            if failures >= limit:
                blocked_results[index] = self._blocked(
                    name,
                    f'{failures} consecutive attempts failed. Use another grounded source or '
                    'explain that the evidence is unavailable.',
                )
                continue
            if index not in (independent_indices or ()):
                if signature in pending_signatures:
                    duplicate_sources[index] = pending_signatures[signature]
                    continue
                pending_signatures[signature] = index
            pending_indices.append(index)
        return _FailureBatchDecision(
            pending_indices=tuple(pending_indices),
            blocked_results=blocked_results,
            duplicate_sources=duplicate_sources,
        )

    def observe(self, records: list[ToolExecutionRecord]) -> None:
        for record in records:
            name = record.tool_name
            if (
                name not in self._failure_limits
                or record.disposition is not ToolExecutionDisposition.EXECUTED
            ):
                continue
            signature = self._signature(record.prepared)
            if self._failed(record.result):
                self._consecutive_failures[name] = self._consecutive_failures.get(name, 0) + 1
                self._failed_signatures.add(signature)
            else:
                self._consecutive_failures[name] = 0
                prefix = f'{name}:'
                self._failed_signatures = {
                    item for item in self._failed_signatures if not item.startswith(prefix)
                }


class ExactRepeatMonitor:
    """Emit soft runtime context for exact repeated observations."""

    def __init__(self, threshold: int = _REPEATED_CALL_THRESHOLD):
        self._threshold = max(2, int(threshold))
        self._seen = Counter()
        self._notice_delivered = False
        self._pending_repeat_notice = False
        self._batch_count = 0
        self.stop_requested = False
        self._spill_windows = {}

    def reset(self) -> None:
        self._spill_windows.clear()
        self._seen.clear()
        self._notice_delivered = False
        self._pending_repeat_notice = False
        self._reset_batch()

    def _reset_batch(self) -> None:
        self._batch_count = 0
        self.stop_requested = False

    @staticmethod
    def _record_fingerprint(record: ToolExecutionRecord, defaults=None):
        arguments = record.validated_arguments
        if arguments is None:
            arguments = record.arguments
        arguments = thaw(arguments)
        if defaults and isinstance(arguments, dict):
            arguments = {**defaults, **arguments}
        arguments_digest = _stable_digest(arguments)
        result_digest = _stable_digest(record.result)
        if arguments_digest is None or result_digest is None:
            return None
        return record.tool_name, arguments_digest, result_digest

    def after_tool_batch(self, records, parameter_defaults=None) -> str | None:
        records = list(records)
        notices = self._spill_notices(records)
        generic = self._after_generic_batch(records, parameter_defaults or {})
        if generic:
            notices.insert(0, generic)
        return '\n\n'.join(notices) or None

    def _spill_notices(self, records):
        notices = []
        for record in records:
            if record.tool_name != 'read_file_resource' or record.disposition is not ToolExecutionDisposition.EXECUTED:
                continue
            args = thaw(record.validated_arguments or record.arguments)
            result = thaw(record.result)
            if isinstance(result, str):
                try:
                    result = json.loads(result)
                except (ValueError, TypeError):
                    continue
            if not isinstance(args, dict) or not isinstance(result, dict) or result.get('ok') is False:
                continue
            result = result.get('value', result)
            target = args.get('target', '')
            if not isinstance(target, str) or not target.startswith('workspace://tool_spills/'):
                continue
            if (not isinstance(result, dict) or not isinstance(result.get('eof'), bool)
                    or not isinstance(result.get('offset'), int)):
                continue
            key = _stable_digest([target, args.get('offset') or 1, args.get('limit') or 2000,
                                  args.get('turn'), result])
            if key is None:
                continue
            self._spill_windows[key] = self._spill_windows.get(key, 0) + 1
            if len(self._spill_windows) > 256:
                del self._spill_windows[next(iter(self._spill_windows))]
            if self._spill_windows[key] < 2:
                continue
            detail = {'target': target, 'offset': result['offset'], 'end_line': result.get('end_line'),
                      'eof': result['eof'], 'next_offset': result.get('next_offset')}
            continuation = ''
            if not result['eof'] and isinstance(result.get('next_offset'), int):
                continuation = ' If more evidence is needed, call read_file_resource with ' + json.dumps(
                    {'target': target, 'offset': result['next_offset'], 'limit': args.get('limit') or 2000,
                     'turn': args.get('turn')}, ensure_ascii=False) + '.'
            notices.append('[Internal runtime notice] The same cached window was returned again: '
                           + json.dumps(detail, ensure_ascii=False) + '.' + continuation
                           + ' turn selects an attachment conversation turn, not a page. Re-reading may be '
                           'intentional after compaction; otherwise use the returned evidence or continue. '
                           'No unread range is implied to have been read.')
        return notices

    def notice_delivered(self) -> None:
        if self._pending_repeat_notice:
            self._notice_delivered = True
            self._pending_repeat_notice = False

    def context_compacted(self) -> None:
        self.reset()

    @staticmethod
    def _eligible(record) -> bool:
        if record.disposition is not ToolExecutionDisposition.EXECUTED or record.polling:
            return False
        result = thaw(record.result)
        if isinstance(result, dict):
            if result.get('ok') is False or result.get('needs_approval') or result.get('needs_configuration'):
                return False
            result = result.get('value', result)
        if isinstance(result, dict):
            return (result.get('success') is not False and not result.get('error') and not result.get('isError')
                    and result.get('status') not in {'error', 'failed', 'denied', 'pending', 'unavailable'}
                    and result.get('exit_code', result.get('returncode', 0)) in (0, None))
        return True

    def _after_generic_batch(self, records, parameter_defaults) -> str | None:
        eligible = [record for record in records if not record.polling and record.disposition in {
            ToolExecutionDisposition.EXECUTED, ToolExecutionDisposition.PREPARATION_FAILED}]
        fingerprints = [self._record_fingerprint(record, parameter_defaults.get(record.tool_name))
                        for record in eligible]
        all_seen = (bool(records) and len(eligible) == len(records) and all(self._eligible(r) for r in records)
                    and all(fp is not None and self._seen[fp] for fp in fingerprints))
        if all_seen and self._notice_delivered:
            self._batch_count += 1
            self.stop_requested = self._batch_count >= 2
        else:
            self._reset_batch()
        repeated = []
        for record, fingerprint in zip(eligible, fingerprints):
            if fingerprint is None:
                continue
            self._seen[fingerprint] += 1
            if self._seen[fingerprint] >= self._threshold:
                repeated.append(record.tool_name)
        if not repeated:
            self._pending_repeat_notice = False
            return None
        self._pending_repeat_notice = True
        append_event('exact_repeat_detected', streak=self._batch_count,
                     batch_ids=[record.call_id for record in records], tool_names=repeated)
        return ('[Internal runtime notice] Identical tool arguments returned an already seen result again. '
                'Use existing hits for targeted reading or obtain specifically missing context. '
                'If no useful evidence remains available, answer now and state the verification gaps. '
                'Do not repeat unchanged searches. Reasonable re-reading remains allowed.')


class OneShotNoticeBuffer:
    """Hold at most one model-only notice until the next tool-result turn."""

    def __init__(self):
        self.clear()

    def publish(self, notice: str | None, batch_ids=()) -> None:
        self._notice = notice.strip() if isinstance(notice, str) else ''
        self._batch_ids = tuple(str(item) for item in batch_ids) if self._notice else ()

    def take(self) -> str | None:
        notice, batch_ids = self._notice, self._batch_ids
        self.clear()
        if not notice:
            return None
        append_event('repeat_notice_delivered', batch_ids=list(batch_ids))
        return notice

    def clear(self) -> None:
        self._notice = ''
        self._batch_ids = ()


DEFAULT_ARGUMENT_REPAIR_LIMIT = 3
ARGUMENT_RETRY_EXHAUSTED = 'TOOL_ARGUMENT_RETRY_EXHAUSTED'


class ToolArgumentRetryExhausted(HandledException):
    """Stop a real agent run after its bounded input-repair attempts fail."""

    code = ARGUMENT_RETRY_EXHAUSTED


def _explicit_argument_error(record: ToolExecutionRecord) -> bool:
    return (isinstance(record.result, dict) and record.result.get('ok') is False
            and str(record.result.get('value', '')).startswith('ARTIFACT_ARGUMENT_INVALID:'))


class ToolExecutionMiddleware:
    """Coordinate cancellation, failure policy, telemetry, and one prepared execution."""

    def __init__(self, manager: Any, failure_policy: FailureRetryPolicy | None = None,
                 expanded_round_limit: int | None = None, cancel_check: Any = None,
                 repeat_monitor: ExactRepeatMonitor | None = None,
                 notice_buffer: OneShotNoticeBuffer | None = None,
                 call_quota: ToolCallQuota | None = None,
                 argument_limits: dict[str, int] | None = None,
                 authorization_gate: Any = None,
                 workspace_permission=None, tool_context: ToolResolutionContext | None = None,
                 trusted_opaque_tools=(), knowledge_management=None, directory_runtime=None):
        self._manager = manager
        self._directory_runtime = directory_runtime
        self._failure_policy = failure_policy or FailureRetryPolicy()
        self._call_quota = call_quota or ToolCallQuota()
        self._argument_limits = {
            'save_artifacts': DEFAULT_ARGUMENT_REPAIR_LIMIT,
            'patch_artifact': DEFAULT_ARGUMENT_REPAIR_LIMIT,
            **(argument_limits or {}),
        }
        self._argument_failures: Counter = Counter()
        self.argument_failure = ''
        self._expanded_round_limit = expanded_round_limit
        self._cancel_check = cancel_check
        self._repeat_monitor = repeat_monitor
        self._notice_buffer = notice_buffer
        self._authorization_gate = authorization_gate
        self._knowledge_management = knowledge_management
        # Capture once at run construction; no workspace authorization reads live globals later.
        self._workspace_permission = workspace_permission or WorkspaceContext.from_config({})
        self._tool_context = tool_context or ToolResolutionContext()
        self._trusted_opaque_tool_ids = frozenset(id(tool) for tool in trusted_opaque_tools)
        self._run_grants: set[str] = set()

    def __getattr__(self, name: str) -> Any:
        return getattr(self._manager, name)

    def _opaque_tool_is_trusted(self, tool_name: str) -> bool:
        tool = self.tools_info.get(tool_name)
        return tool is not None and id(tool) in self._trusted_opaque_tool_ids

    @contextmanager
    def _execution_scope(self, permission, coordinator, prepared):
        management = (self._knowledge_management.execution_context(prepared)
                      if self._knowledge_management is not None else nullcontext())
        # Business confirmation applies to all dispatch paths, including trusted Work.
        with self._workspace_execution_scope(permission, coordinator, prepared), management:
            yield

    @contextmanager
    def _workspace_execution_scope(self, permission, coordinator, prepared):
        if permission.workflow_full_trust:
            with (tool_resolution_scope(self._tool_context),
                  workspace_permission_scope(permission), host_access_scope(None)):
                yield
            return
        execution = (
            coordinator.execution_context(prepared)
            if coordinator is not None and coordinator.manages(prepared.index)
            else workspace_permission_scope(permission)
        )
        with tool_resolution_scope(self._tool_context), execution:
            yield

    def _expand_round_limit(self, tool_name: str) -> None:
        if not _requires_expanded_budget(tool_name):
            return
        workspace = lazyllm.locals.get('_lazyllm_agent', {}).get('workspace')
        if (
            isinstance(workspace, dict)
            and self._expanded_round_limit is not None
            and workspace.get('_react_round_limit') != self._expanded_round_limit
        ):
            workspace['_react_round_limit'] = self._expanded_round_limit
            lazyllm.LOG.info(
                f'ChatAgent used tool={tool_name}; automatically expanding '
                f'tool round limit to {self._expanded_round_limit}.'
            )

    def restore_argument_results(self, results):
        for item in results:
            result = item.get('result')
            if isinstance(result, str):
                try:
                    result = json.loads(result)
                except (TypeError, ValueError):
                    continue
            self._observe_argument_result(str(item.get('name') or ''), result, None)

    def _observe_argument_result(self, name, result, allowed_tool_names):
        if name not in self._argument_limits or name not in self.tools_info:
            return
        if allowed_tool_names is not None and name not in allowed_tool_names:
            return
        if not isinstance(result, dict):
            return
        detail = str(result.get('value', ''))
        invalid = result.get('ok') is False and detail.startswith((
            'Invalid arguments:', 'Invalid tool arguments.', 'Tool call format is invalid',
            'ARTIFACT_ARGUMENT_INVALID:',
        ))
        if invalid:
            self._argument_failures[name] += 1
            if self._argument_failures[name] >= self._argument_limits[name]:
                self.argument_failure = (
                    f'{ARGUMENT_RETRY_EXHAUSTED}: {name}: '
                    f'{self._argument_failures[name]} consecutive invalid submissions. {detail}'
                )
        elif result.get('ok') is True:
            self._argument_failures[name] = 0

    def _workflow_input_path_error(self, prepared):
        """Reject nonexistent managed input locators before invoking a tool.

        Do not repair or guess a path, validate output destinations, or refund
        an executed tool. Only Host-bound input files define this contract.
        """
        files = self._tool_context.workflow_input_files
        if not files or not prepared.ready:
            return None
        for intent in prepared.host_files:
            if intent.operation != 'read':
                continue
            path = Path(intent.path)
            candidates = sorted(name for name in files if Path(name).name == path.name)
            if not candidates or path.exists():
                continue
            return tool_failure(
                'Invalid arguments: declared read references a nonexistent Workflow input path. '
                'Copy the exact bound input locator; no tool execution occurred. '
                'Bound files with this filename: ' + json.dumps(candidates, ensure_ascii=False)
            )
        return None

    def execute_with_records(self, tools: Any, verbose: bool = False,
                             allowed_tool_names: set[str] | None = None):
        del verbose
        if self.argument_failure:
            raise ToolArgumentRetryExhausted(self.argument_failure)
        if self._cancel_check is not None:
            self._cancel_check(None)
        prepared_calls: list[PreparedToolCall] = []
        input_path_errors: set[int] = set()
        decision: _FailureBatchDecision | None = None
        authorization_reasons: dict[int, str] = {}
        started_at = 0.0
        invocation_id = uuid.uuid4().hex
        permission = self._workspace_permission
        workspace_active = permission.active and not permission.workflow_full_trust
        coordinator = (None if permission.workflow_full_trust else
                       WorkspaceAuthorization(permission, self._cancel_check, self._run_grants))
        with tool_resolution_scope(self._tool_context), workspace_permission_scope(permission):
            prepared_batch = self._manager.prepare_tool_calls(
                tools, allowed_tool_names=allowed_tool_names,
                working_directory=permission.cwd or None,
                authorization_policy=WorkspaceAuthorizationPolicy(
                    permission, self._run_grants, self._opaque_tool_is_trusted) if permission.local_runtime else None,
            )

        def select(prepared):
            nonlocal prepared_calls, decision, authorization_reasons, started_at
            prepared_calls = list(prepared)
            workspace_indices = {
                index for index, item in enumerate(prepared_calls)
                if workspace_active and item.ready and item.host_file_access is HostFileAccess.DECLARED
                and item.host_files
            }
            decision = self._failure_policy.decide(prepared_calls, workspace_indices)
            blocked = dict(decision.blocked_results)
            pending = list(decision.pending_indices)
            for index in tuple(pending):
                error = self._workflow_input_path_error(prepared_calls[index])
                if error is not None:
                    name = prepared_calls[index].tool_name
                    self._argument_limits.setdefault(name, DEFAULT_ARGUMENT_REPAIR_LIMIT)
                    self._observe_argument_result(name, error, allowed_tool_names)
                    input_path_errors.add(index)
                    blocked[index] = error
                    pending.remove(index)
            quota_calls = [replace(item, validated_arguments=None) if index in input_path_errors else item
                           for index, item in enumerate(prepared_calls)]
            for index, result in self._call_quota.decide(quota_calls).items():
                if index not in blocked:
                    blocked[index] = result
                    if index in pending:
                        pending.remove(index)
            approval_indices = set()
            authorization_reasons = {}
            authorization_unavailable = False

            def block(index, unavailable=False):
                blocked[index] = tool_failure(
                    'workspace authorization unavailable' if unavailable else 'workspace authorization denied'
                )
                authorization_reasons[index] = (
                    'authorization_unavailable' if unavailable else 'authorization_denied'
                )
                if index in pending:
                    pending.remove(index)

            for index in tuple(pending):
                item = prepared_calls[index]
                if not item.ready:
                    continue
                if permission.workflow_full_trust:
                    continue
                try:
                    outcome = self._authorization_gate(item) if self._authorization_gate is not None else 'allow'
                    if item.authorization is AuthorizationDecision.DENY:
                        outcome = 'deny'
                    if outcome not in (True, 'allow', 'allowed'):
                        unavailable = outcome not in (False, 'deny', 'denied', 'rejected')
                        authorization_unavailable |= unavailable and workspace_active
                        block(index, unavailable)
                    elif item.authorization is AuthorizationDecision.ASK:
                        approval_indices.add(index)
                        coordinator.prepare_host(item)
                    elif item.host_files:
                        coordinator.prepare_guard(item)
                except UserCancelledError:
                    raise
                except Exception as exc:
                    invalid_path = (
                        isinstance(exc, ToolExecutionError) and str(exc) == 'path_invalid'
                    ) or (
                        isinstance(exc, OSError)
                        and (exc.errno in (errno.EINVAL, errno.ENAMETOOLONG)
                             or getattr(exc, 'winerror', None) in (123, 161, 206))
                    )
                    if invalid_path:
                        blocked[index] = tool_failure('path_invalid: invalid file path')
                        authorization_reasons[index] = 'path_invalid'
                        approval_indices.discard(index)
                        if index in pending:
                            pending.remove(index)
                        lazyllm.LOG.warning(
                            f'Host path preparation failed: type={type(exc).__name__} '
                            f'errno={getattr(exc, "errno", None)} '
                            f'winerror={getattr(exc, "winerror", None)}'
                        )
                        continue
                    # Core errors may contain paths/credentials. Expose only the
                    # stable authorization failure, and fail the entire barrier.
                    authorization_unavailable |= workspace_active
                    block(index, True)
            if coordinator is not None and not authorization_unavailable:
                try:
                    coordinator.submit()
                    allowed = coordinator.wait()
                    for index in approval_indices.intersection(pending):
                        if index not in allowed:
                            block(index)
                except UserCancelledError:
                    raise
                except Exception:
                    authorization_unavailable = True
            if authorization_unavailable:
                for index in tuple(pending):
                    block(index, True)
            decision = _FailureBatchDecision(tuple(pending), blocked, decision.duplicate_sources)
            for index, item in enumerate(prepared_calls):
                if index in decision.pending_indices and item.ready:
                    self._expand_round_limit(item.tool_name)
                arguments = redact_session_env_arguments(item.tool_name, item.arguments)
                if index in decision.blocked_results:
                    blocked_reason = authorization_reasons.get(index, 'failure_retry_policy')
                    emit_tool_call(item.tool_call, blocked=True, reason=blocked_reason)
                    _log_tool_call(
                        'blocked', item.tool_name,
                        reason=blocked_reason, args=arguments,
                    )
                    append_event(
                        'authorization_blocked' if index in authorization_reasons else 'failure_retry_blocked',
                        name=item.tool_name, call_id=f'{invocation_id}:{item.index}:{item.call_id}',
                    )
                elif index in decision.duplicate_sources:
                    emit_tool_call(item.tool_call, blocked=True, reason='duplicate_merged')
                    _log_tool_call('merged', item.tool_name, reason='duplicate_in_batch', args=arguments)
                else:
                    emit_tool_call(item.tool_call)
                    _log_tool_call('start', item.tool_name, args=arguments)
            started_at = time.perf_counter()
            return tuple(decision.pending_indices)

        try:
            indices = select(prepared_batch)
            guarded_batch = any(prepared_batch[index].tool_name in self._argument_limits for index in indices)
            if guarded_batch:
                # End each window at a protected call. Observe its result before
                # launching subsequent work, while the manager retains resource
                # conflict scheduling and parallelism within the window.
                executed_records = []
                blocked = dict(decision.blocked_results)
                windows = []
                window = []
                for index in indices:
                    window.append(index)
                    if prepared_batch[index].tool_name in self._argument_limits:
                        windows.append(tuple(window))
                        window = []
                if window:
                    windows.append(tuple(window))
                for window in windows:
                    if self.argument_failure:
                        for index in window:
                            blocked[index] = tool_failure(self.argument_failure)
                        continue
                    if self._cancel_check is not None:
                        self._cancel_check(None)
                    batch = self._manager.execute_prepared(
                        prepared_batch, selected_indices=window,
                        approved_indices=tuple(index for index in window
                                               if prepared_batch[index].ready
                                               and prepared_batch[index].authorization is AuthorizationDecision.ASK),
                        execution_context=lambda item: self._execution_scope(permission, coordinator, item),
                    )
                    selected = set(window)
                    for record in batch.records:
                        if record.index in selected:
                            self._observe_argument_result(record.tool_name, record.result, allowed_tool_names)
                            executed_records.append(record)
                decision = replace(decision, blocked_results=blocked)
                executed_batch = ToolExecutionBatch(
                    results=lazyllm.package([record.result for record in executed_records]),
                    records=tuple(executed_records), duration_ms=0,
                )
            else:
                executed_batch = self._manager.execute_prepared(
                    prepared_batch, selected_indices=indices,
                    approved_indices=tuple(index for index in indices
                                           if prepared_batch[index].ready
                                           and prepared_batch[index].authorization is AuthorizationDecision.ASK),
                    execution_context=lambda item: self._execution_scope(permission, coordinator, item),
                )

        finally:
            if coordinator is not None:
                coordinator.close()
        if decision is None:
            self._capture_documents(executed_batch.records)
            return executed_batch
        elapsed = time.perf_counter() - started_at
        results: list[Any] = [None] * len(prepared_calls)
        records: list[ToolExecutionRecord | None] = [None] * len(prepared_calls)
        executed = zip(executed_batch.results, executed_batch.records)
        for result, record in executed:
            if record.index in decision.blocked_results or record.index in decision.duplicate_sources:
                continue
            # ToolsManager wraps a returned image error as a successful invocation.
            # Expose the image tool's failure to retry policy and workflow completion.
            if (record.tool_name in {'image_generator', 'image_editor', 'ppt_generate_background_images'}
                    and isinstance(result, dict) and result.get('ok') is True
                    and isinstance(result.get('value'), dict) and result['value'].get('ok') is False):
                result = result['value']
                record = replace(record, result=result)
            if (record.disposition is ToolExecutionDisposition.EXECUTED
                    and record.tool_name in {'run_script', 'run_skill_script'}
                    and self._opaque_tool_is_trusted(record.tool_name)):
                result = classify_skill_failure(result)
                record = replace(record, result=result)
            if self._knowledge_management is not None:
                result = self._knowledge_management.record_result(record.prepared, result)
                record = replace(record, result=result)
            states = coordinator.execution_states if coordinator is not None else {}
            workspace_started = states.get(record.index)
            if record.index in states and record.prepared.ready:
                record = ToolExecutionRecord(
                    record.prepared,
                    result,
                    disposition=(ToolExecutionDisposition.EXECUTED
                                 if workspace_started else ToolExecutionDisposition.SKIPPED),
                    reason=('approval_operation' if record.index in coordinator.by_call
                            else 'host_file_operation'),
                )
            results[record.index] = result
            records[record.index] = record
            emit_tool_result(prepared_calls[record.index].tool_call, result)
            _log_tool_call(
                'done',
                prepared_calls[record.index].tool_name,
                elapsed=f'{elapsed:.3f}s',
                **_summarize_tool_result(result),
            )
        for index, result in decision.blocked_results.items():
            results[index] = result
            records[index] = ToolExecutionRecord(
                prepared_calls[index],
                result,
                disposition=ToolExecutionDisposition.SKIPPED,
                reason=authorization_reasons.get(index, 'policy_blocked'),
            )
            emit_tool_result(prepared_calls[index].tool_call, result)
        for index, source_index in decision.duplicate_sources.items():
            result = results[source_index]
            results[index] = result
            records[index] = ToolExecutionRecord(
                prepared_calls[index],
                result,
                disposition=ToolExecutionDisposition.SKIPPED,
                reason='deduplicated',
            )
            emit_tool_result(prepared_calls[index].tool_call, result)
        completed_records = [record for record in records if record is not None]
        self._capture_documents(completed_records)
        if not guarded_batch:
            for record in completed_records:
                if record.index not in input_path_errors:
                    self._observe_argument_result(record.tool_name, record.result, allowed_tool_names)
        # Input repair has its own budget; execution failures retain their old policy.
        self._failure_policy.observe([r for r in completed_records if not _explicit_argument_error(r)])
        self._call_quota.observe(completed_records)
        batch = ToolExecutionBatch(
            results=lazyllm.package(results),
            records=tuple(completed_records),
            duration_ms=round(max(0.0, elapsed * 1000.0)),
        )
        if self._repeat_monitor is not None and self._notice_buffer is not None:
            defaults = {}
            for record in completed_records:
                tool = self.tools_info.get(record.tool_name)
                schema = getattr(tool, '_params_schema', None)
                if schema is not None:
                    defaults[record.tool_name] = {
                        key: field.default for key, field in schema.model_fields.items()
                        if not field.is_required() and field.default_factory is None}
            notice = self._repeat_monitor.after_tool_batch(completed_records, defaults)
            self._notice_buffer.publish(notice, [record.call_id for record in completed_records])
        return batch

    def _capture_documents(self, records):
        if self._directory_runtime is not None:
            try:
                self._directory_runtime.observe(records)
            except Exception as exc:  # Observation must not alter successful tool execution.
                self._directory_runtime.failed = True
                lazyllm.LOG.warning('Document collection failed: %s', type(exc).__name__)

    def __call__(self, tools: Any, verbose: bool = False,
                 allowed_tool_names: set[str] | None = None) -> Any:
        return self.execute_with_records(
            tools,
            verbose=verbose,
            allowed_tool_names=allowed_tool_names,
        ).stamped_results()
