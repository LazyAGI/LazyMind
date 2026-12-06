"""Host-neutral callable tools for the public Workflow runtime.

Every function is deterministic infrastructure. Only ``advance_step`` may cause
the runtime Supervisor to launch an explicit Workflow SubAgent after acceptance.
"""
from __future__ import annotations

import base64
import hashlib
import json
import logging
import os
import shutil
import tempfile
import types
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional

from pydantic import BaseModel, ConfigDict, Field
import yaml

from lazymind.workflow_sdk import (
    AdvanceRequest, StepCommand, WorkflowClient, WorkflowClientError,
)

LOG = logging.getLogger(__name__)


def _workflow_document(files: Dict[str, Any]) -> Dict[str, Any]:
    encoded = files.get('workflow.yaml')
    if encoded is None:
        return {}
    source = base64.b64decode(encoded) if isinstance(encoded, str) else bytes(encoded)
    document = yaml.safe_load(source.decode('utf-8')) or {}
    return document if isinstance(document, dict) else {}


def workflow_package_input_types(package: Dict[str, Any]) -> Dict[str, str]:
    """Project external material types from a published Workflow package."""
    graph = package.get('compiled_graph') if isinstance(package.get('compiled_graph'), dict) else {}
    material_types = graph.get('material_types')
    producers = graph.get('material_producers')
    if isinstance(material_types, dict) and isinstance(producers, dict):
        return {
            str(material_id): str(material_type or 'text').strip().lower()
            for material_id, material_type in material_types.items()
            if isinstance(producers.get(str(material_id)), dict)
            and producers[str(material_id)].get('kind') == 'external'
        }

    # Revisions published before typed compiled contracts remain readable from
    # their immutable package source. New revisions always use the graph above.
    files = package.get('files') if isinstance(package.get('files'), dict) else {}
    result: Dict[str, str] = {}
    for slot in _workflow_document(files).get('slots') or []:
        if not isinstance(slot, dict):
            continue
        if slot.get('external') is not True and slot.get('producer') != 'external':
            continue
        material_id = str(slot.get('id') or '').strip()
        if material_id:
            result[material_id] = str(slot.get('type') or 'text').strip().lower()
    return result


def materialize_workflow_package(
    workflow_id: str,
    revision_id: str,
    tree_hash: str,
    files: Dict[str, Any],
) -> Path:
    """Materialize one immutable Workflow revision for path-based tool assets.

    Workflow tools may load sibling runtime files relative to ``__file__``.  Executing
    only scripts/*.py from an in-memory pseudo path breaks those tools even though Core
    returned the complete pinned package.  The tree hash makes this cache immutable.
    """
    runtime_root = os.environ.get('LAZYMIND_RUNTIME_ROOT', '').strip()
    identity = json.dumps([workflow_id, revision_id, tree_hash, runtime_root], separators=(',', ':'))
    # Keep the cache root short so bundled relative paths fit on Windows.
    key = hashlib.sha256(identity.encode('utf-8')).hexdigest()[:32]
    root = Path(tempfile.gettempdir()) / 'lm-wf' / key
    root.mkdir(parents=True, exist_ok=True)
    resolved_root = root.resolve()
    for relative, encoded in files.items():
        relative_path = Path(str(relative))
        if relative_path.is_absolute() or '..' in relative_path.parts:
            raise RuntimeError(f'unsafe Workflow package path: {relative!r}')
        target = (root / relative_path).resolve()
        if target != resolved_root and resolved_root not in target.parents:
            raise RuntimeError(f'unsafe Workflow package path: {relative!r}')
        if encoded is None:
            # Core serializes empty blobs as null in the public package map.
            raw = b''
        else:
            raw = base64.b64decode(encoded) if isinstance(encoded, str) else bytes(encoded)
        if target.exists() and target.read_bytes() == raw:
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        temporary = tempfile.NamedTemporaryFile(dir=target.parent, prefix='.wf-', delete=False)
        try:
            with temporary:
                temporary.write(raw)
            os.replace(temporary.name, target)
        finally:
            Path(temporary.name).unlink(missing_ok=True)
    _materialize_installed_dependencies(root, files, runtime_root)
    return root


def _materialize_installed_dependencies(root: Path, files: Dict[str, Any], runtime_root: str) -> None:
    """Bind exact, already installed Node bundles to an immutable package.

    No install scripts, network resolution, workflow IDs or source-checkout paths
    are involved. Copying keeps an in-flight revision independent of host upgrades.
    """
    if not runtime_root:
        return
    installed = Path(runtime_root) / 'deps'
    for name in sorted(files):
        if Path(name).name != 'package-lock.json':
            continue
        directory = (root / name).parent
        manifest = directory / 'package.json'
        if not manifest.is_file() or (directory / 'node_modules').is_dir():
            continue
        prefix = str(Path(name).parent / 'node_modules') + '/'
        if any(path.startswith(prefix) for path in files):
            continue  # A vendored dependency tree belongs to the pinned package.
        lock_bytes, manifest_bytes = (root / name).read_bytes(), manifest.read_bytes()
        lock = json.loads(lock_bytes)
        dependencies = json.loads(manifest_bytes).get('dependencies') or {}
        for bundle in sorted(installed.glob('*/package-lock.json')):
            bundle_manifest = bundle.parent / 'package.json'
            modules = bundle.parent / 'node_modules'
            if (not bundle_manifest.is_file() or not modules.is_dir()
                    or bundle.read_bytes() != lock_bytes or bundle_manifest.read_bytes() != manifest_bytes):
                continue
            for dependency in dependencies:
                package = modules / dependency / 'package.json'
                if not package.resolve().is_relative_to(modules.resolve()):
                    raise RuntimeError(f'Unsafe installed dependency path: {dependency}')
                expected = (lock.get('packages') or {}).get('node_modules/' + dependency, {}).get('version')
                if not expected or not package.is_file() or json.loads(package.read_bytes()).get('version') != expected:
                    raise RuntimeError(f'Installed dependency does not match the pinned lock: {dependency}')
            staging = Path(tempfile.mkdtemp(prefix='.dependencies-', dir=directory))
            try:
                shutil.copytree(modules, staging / 'node_modules', symlinks=False)
                if bundle.read_bytes() != lock_bytes or bundle_manifest.read_bytes() != manifest_bytes:
                    raise RuntimeError('Installed dependency bundle changed during materialization')
                try:
                    os.rename(staging / 'node_modules', directory / 'node_modules')
                except OSError:
                    if not (directory / 'node_modules').is_dir():
                        raise
                    # Another loader atomically installed the same pinned bundle.
            finally:
                shutil.rmtree(staging)
            break


def load_workflow_package_tools(
    package: Dict[str, Any], names: List[str], workflow_id: str, revision_id: str,
    *, package_root: Optional[Path] = None,
) -> Dict[str, Any]:
    """Load named callables from an already validated Workflow package."""
    files = package.get('files') if isinstance(package.get('files'), dict) else {}
    declarations = _workflow_document(files).get('tool_scripts')
    if declarations is not None and not isinstance(declarations, list):
        raise ValueError('Workflow tool_scripts must be a list')
    allowed: Optional[Dict[str, set[str]]] = None
    if isinstance(declarations, list):
        allowed = {}
        owners: Dict[str, str] = {}
        for declaration in declarations:
            if not isinstance(declaration, dict):
                continue
            path = str(declaration.get('path') or '')
            functions = declaration.get('functions')
            if not isinstance(functions, list):
                continue
            for name in functions:
                if not isinstance(name, str):
                    continue
                if name in owners and owners[name] != path:
                    raise ValueError(f'Workflow tool {name!r} is declared in multiple scripts')
                owners[name] = path
                allowed.setdefault(path, set()).add(name)
    if package_root is None:
        package_root = materialize_workflow_package(
            workflow_id, revision_id, str(package.get('tree_hash') or ''), files,
        )
    remaining = set(names)
    resolved: Dict[str, Any] = {}
    for path in sorted(files):
        if not remaining:
            break
        # Published packages may carry their own regression tests. They are
        # package assets, not runtime tool modules, and often rely on a source
        # checkout layout that does not exist for an immutable revision.
        if (
            not path.startswith('scripts/')
            or not path.endswith('.py')
            or any(part in {'tests', '__tests__'} for part in path.split('/')[:-1])
            or Path(path).name.startswith('test_')
            or Path(path).name.endswith('_test.py')
            or Path(path).name == 'conftest.py'
            or '..' in path.split('/')
            or '\\' in path
            or (allowed is not None and not remaining.intersection(allowed.get(path, set())))
        ):
            continue
        encoded = files[path]
        # Core represents an empty blob as null, including legacy __init__.py.
        source = (
            b'' if encoded is None
            else base64.b64decode(encoded) if isinstance(encoded, str) else bytes(encoded)
        )
        module = types.ModuleType(
            f'_lazymind_workflow_{revision_id.replace("-", "_")}_{len(resolved)}'
        )
        module.__file__ = (
            str(package_root / path) if package_root is not None
            else f'{workflow_id}@{revision_id}/{path}'
        )
        # A package chooses its own annotation semantics. Inheriting this loader's
        # future annotations breaks typed tool schemas defined inside the package.
        exec(compile(source.decode('utf-8'), module.__file__, 'exec', dont_inherit=True), module.__dict__)
        for name in tuple(remaining):
            if allowed is not None and name not in allowed[path]:
                continue
            candidate = module.__dict__.get(name)
            if callable(candidate):
                if not str(getattr(candidate, '__doc__', '') or '').strip():
                    candidate.__doc__ = f'Execute the published Workflow tool {name}.'
                resolved[name] = candidate
                remaining.remove(name)
    if remaining:
        LOG.warning('Workflow revision %s does not provide tools %s', revision_id, sorted(remaining))
    return resolved


class StepCommandInput(BaseModel):
    """One Ready Workflow target; command metadata belongs to advance_step."""

    model_config = ConfigDict(extra='forbid')

    step_id: str = Field(description='Exact Ready step_id returned by get_ready_steps.')
    task_id: str = Field(default='', description='Optional caller-generated task id.')
    objective: str = Field(default='', description='Objective for this step execution.')
    user_input: str = Field(default='', description='User input forwarded to the step.')
    runtime_instruction: str = Field(default='', description='Attempt-only execution instruction.')
    partial_indices: Dict[str, List[int]] = Field(
        default_factory=dict, description='Optional slot-to-list-index retry selector.')


class InputResourceRef(BaseModel):
    """Immutable resource reference returned by import_input_resource."""

    model_config = ConfigDict(extra='forbid')

    resource_id: str
    revision: int
    content_hash: str


WORKFLOW_SKILL_NAME = 'workflow-agent-kit'


@dataclass(frozen=True)
class AgentWorkflowToolProjection:
    """Host-neutral Workflow capability projection for model-driven Agents.

    Lifecycle mutation remains available through the public API for UI, human,
    and deterministic Host controllers. This projection only controls which
    capabilities are safe to expose to a model for the current Session state.
    """

    session_id: str = ''
    session_status: str = ''

    def expose(self, tools: List[Callable[..., Any]]) -> List[Callable[..., Any]]:
        has_session = bool(self.session_id.strip())
        status = self.session_status.strip().lower()
        exposed: List[Callable[..., Any]] = []
        for tool in tools:
            name = str(getattr(tool, '__name__', ''))
            # Session creation is atomic in Agent Hosts; direct start and model-
            # initiated stop are controller capabilities, never model tools.
            if name in {'prepare_workflow', 'start_workflow', 'stop_workflow'}:
                continue
            if has_session and _is_workflow_trigger(name):
                continue
            if name == 'resume_workflow' and (not has_session or status != 'stopped'):
                continue
            exposed.append(tool)
        return exposed


def _is_workflow_trigger(name: str) -> bool:
    return name.startswith('trigger_') and name.endswith('_workflow')


def workflow_skills_dir() -> str:
    """Return the shared skill root used by every in-process Host."""
    configured = os.getenv('LAZYMIND_WORKFLOW_SKILLS_DIR', '').strip()
    if configured:
        return configured
    if (Path('/skills') / WORKFLOW_SKILL_NAME / 'SKILL.md').is_file():
        return '/skills'
    root = Path(__file__).resolve().parents[2] / 'skills'
    return str(root)


class HostWorkflowToolkit:
    """Expose the complete public Workflow SDK as Agent-callable functions."""

    def __init__(self, client_factory: Callable[[], WorkflowClient],
                 allowed_workflow_ids: Optional[List[str]] = None,
                 origin_ref: str = ''):
        self._client_factory = client_factory
        self._origin_ref = origin_ref.strip()
        self._allowed_workflow_ids = frozenset(
            value.strip() for value in (allowed_workflow_ids or []) if value.strip()
        )

    def _client(self) -> WorkflowClient:
        return self._client_factory()

    def _require_allowed(self, workflow_id: str) -> None:
        if self._allowed_workflow_ids and workflow_id not in self._allowed_workflow_ids:
            raise WorkflowClientError(
                'WORKFLOW_NOT_SELECTED',
                f"Workflow '{workflow_id}' is not selected for this turn.",
                details={'allowed_workflow_ids': sorted(self._allowed_workflow_ids)},
            )

    def workflow_connection_status(self) -> Dict[str, Any]:
        """Verify public Workflow API discovery and connectivity."""
        return self._client().connection_status()

    def list_workflows(self) -> Dict[str, Any]:
        """List enabled Workflows visible to the current user."""
        result = self._client().list_workflows().result
        if not self._allowed_workflow_ids:
            return result
        workflows = result.get('workflows')
        if not isinstance(workflows, list):
            return result
        return {
            **result,
            'workflows': [
                item for item in workflows
                if isinstance(item, dict)
                and str(item.get('workflow_id') or '') in self._allowed_workflow_ids
            ],
        }

    def get_workflow(self, workflow_id: str, revision_id: str = '') -> Dict[str, Any]:
        """Read one public Workflow package and its pinned revision."""
        self._require_allowed(workflow_id)
        return self._client().get_workflow(workflow_id, revision_id).result

    def prepare_workflow(self, workflow_id: str, input_bindings: Optional[Dict[str, Any]] = None,
                         command_id: str = '', request_context: str = '',
                         workflow_mode: str = '', clarification_values: Optional[Dict[str, Any]] = None,
                         revision_id: str = '') -> Dict[str, Any]:
        """Prepare a Workflow; in LazyMind create its Session and return Ready steps."""
        self._require_allowed(workflow_id)
        if workflow_id == 'ppt-workflow':
            from lazymind.presentation_resources import prefetch
            prefetch()
        client = self._client()
        prepared = client.prepare_workflow(
            workflow_id, input_bindings=input_bindings, command_id=command_id,
            fields={
                **({'origin_ref': self._origin_ref} if self._origin_ref else {}),
                **({'request_context': request_context} if request_context else {}),
                **({'workflow_mode': workflow_mode} if workflow_mode else {}),
                **({'clarification_values': clarification_values} if clarification_values else {}),
                **({'revision_id': revision_id} if revision_id else {}),
            } or None).result
        if not self._origin_ref or prepared.get('status') != 'ready':
            return prepared
        preparation_id = str(prepared.get('id') or prepared.get('preparation_id') or '')
        if not preparation_id:
            raise WorkflowClientError(
                'INVALID_PREPARATION_RESPONSE',
                'ready preparation did not return preparation_id.',
            )
        started = client.start_workflow(preparation_id, '', command_id='').result
        session_id = str(started.get('session_id') or started.get('workflow_session_id') or '')
        if not session_id:
            raise WorkflowClientError(
                'INVALID_START_RESPONSE',
                'started Workflow did not return session_id.',
            )
        ready = client.get_ready_steps(session_id)
        return {
            **prepared,
            **started,
            'preparation_id': preparation_id,
            'session_id': session_id,
            'state_version': ready.get('state_version', started.get('state_version')),
            'ready_steps': ready.get('ready_steps') or [],
            'ready_step_details': ready.get('ready_step_details') or [],
            'approval_by_step': ready.get('approval_by_step') or {},
            'next_action': {
                'tool': 'advance_step',
                'instruction': (
                    'Call advance_step with exactly one returned Ready step ID. Never batch '
                    'multiple IDs or start Workflow SubAgents in parallel. Wait for its '
                    'terminal result before selecting another Ready step. The Host injects '
                    'session, state version, and command identity; do not provide them.'
                ),
            },
        }

    def start_workflow(self, preparation_id: str, session_id: str = '',
                       command_id: str = '') -> Dict[str, Any]:
        """Start a prepared Workflow; omit session_id so the server generates it."""
        return self._client().start_workflow(
            preparation_id, '' if self._origin_ref else session_id,
            command_id=command_id).result

    def get_workflow_state(self, session_id: str) -> Dict[str, Any]:
        """Read the authoritative public projection and state_version."""
        return self._client().get_state(session_id)

    def get_ready_steps(self, session_id: str) -> Dict[str, Any]:
        """Read the current Ready frontier; never infer readiness locally."""
        return self._client().get_ready_steps(session_id)

    def advance_step(self, session_id: str, expected_state_version: int,
                     steps: List[StepCommandInput], command_id: str = '',
                     retry_origin: str = 'automatic', workflow_mode: str = '') -> Dict[str, Any]:
        """Submit Ready targets; command_id is top-level and never belongs inside steps."""
        commands = [StepCommand(**item.model_dump()) if isinstance(item, StepCommandInput)
                    else StepCommand(**item) for item in steps]
        resolved_command_id = command_id or str(uuid.uuid4())
        result = self._client().advance(AdvanceRequest(
            session_id=session_id, expected_state_version=expected_state_version,
            steps=commands,
            command_id=resolved_command_id,
            retry_origin=retry_origin,
            workflow_mode=workflow_mode,
        )).result
        return self.execution_result(result, resolved_command_id)

    @staticmethod
    def execution_result(result: Dict[str, Any], resolved_command_id: str = '') -> Dict[str, Any]:
        """Interpret a synchronous execution receipt consistently across Chat recovery paths."""
        workflow_state = result.get('workflow_state') or {}
        display = workflow_state.get('display') or {}
        if display.get('status') == 'paused':
            # Only the authoritative, acknowledged pause is a user boundary.
            # An interrupted attempt by itself may instead be an execution failure.
            return {
                **result,
                'status': 'paused',
                'outcome': 'workflow_paused',
                'ready_steps': [],
                'retryable_steps': [],
                'next_action': {
                    'tool': None,
                    'instruction': (
                        'The user paused this workflow and all executors have stopped. '
                        'Conclude this Chat turn with the confirmed pause and preserved progress. '
                        'Do not retry, resume, or advance any step until the user explicitly continues.'
                    ),
                },
                'command_id': resolved_command_id,
            }
        adaptive = workflow_state.get('adaptive_run') or {}
        projection = result.get('projection') or {}
        if (adaptive.get('result') in {'partial', 'failed'}
                or (projection.get('completed') and adaptive
                    and (adaptive.get('result') != 'completed' or adaptive.get('acceptance') != 'passed'))):
            return {
                **result, 'status': 'failed', 'outcome': 'workflow_acceptance_failed',
                'adaptive_run': adaptive,
                'next_action': {
                    'tool': None,
                    'instruction': (
                        'Final acceptance did not pass. Report the saved results and acceptance status honestly; '
                        'do not claim completion or retry autonomously. The user may retry explicitly.'
                    ),
                },
                'command_id': resolved_command_id,
            }
        statuses = result.get('attempt_statuses') if isinstance(result, dict) else None
        superseded = {
            str(item.get('task_id') or '') for item in result.get('attempt_results') or []
            if isinstance(item, dict) and item.get('validity') == 'stale'
            and adaptive.get('result') in {'running', 'completed'}
        }
        if isinstance(statuses, dict):
            failed = {
                str(task_id): str(status) for task_id, status in statuses.items()
                if str(status) in {'failed', 'canceled', 'interrupted'} and str(task_id) not in superseded
            }
            if failed:
                projection = result.get('projection') if isinstance(result.get('projection'), dict) else {}
                retryable = result.get('retryable_steps') or projection.get('retryable') or []
                attempt_results = result.get('attempt_results') or []
                failure_reasons = {
                    str(item.get('task_id') or ''): str(item.get('failure_reason') or '').strip()
                    for item in attempt_results
                    if isinstance(item, dict)
                    and str(item.get('task_id') or '') in failed
                    and str(item.get('failure_reason') or '').strip()
                }
                configuration_missing = any(
                    'MEDIA_CAPABILITY_DEPENDENCY_MISSING' in reason
                    for reason in failure_reasons.values()
                )
                if configuration_missing:
                    # Configuration cannot change inside an automatic SubAgent retry.
                    # Hide the runtime retry frontier for this response so Chat reports
                    # the setup action immediately instead of spending the retry budget.
                    retryable = []
                return {
                    **result,
                    'status': 'failed',
                    'outcome': 'step_failed',
                    'failed_attempts': failed,
                    'failure_reasons': failure_reasons,
                    'failure_kind': (
                        'media_capability_dependency_missing'
                        if configuration_missing else 'execution_failed'
                    ),
                    'retryable_steps': retryable,
                    'next_action': {
                        'decision_owner': 'ChatAgent',
                        'instruction': (
                            'Do not advance a downstream step. Never retry a '
                            'media_capability_dependency_missing failure automatically. For other '
                            'failures, decide whether to retry only an '
                            'exact retryable_steps ID. For WORKFLOW_INPUT_CONFLICT, do not retry the verifier '
                            'with unchanged inputs: read current state and input provenance, select the exact '
                            'rewindable producing step, and pass the reported evidence as repair_evidence to '
                            'advance_step. Recompute affected downstream outputs and verify again. Never overwrite '
                            'another step\'s artifacts or silently fix only the final report. '
                            'If automatic_retry_remaining is zero, do '
                            'not retry autonomously; explicitly tell the user that manual retry '
                            'is still available. Report every non-empty failure_reasons value to '
                            'the user in plain language, especially when media generation produced '
                            'no output. If the retryable list is empty, report the failure to the user.'
                        ),
                    },
                    'command_id': resolved_command_id,
                }
        projection = result.get('projection') if isinstance(result.get('projection'), dict) else {}
        ready = result.get('ready_steps') or projection.get('ready') or []
        nodes = projection.get('nodes') if isinstance(projection.get('nodes'), dict) else {}
        ready_details = []
        for step_id in ready:
            node = nodes.get(step_id) if isinstance(nodes.get(step_id), dict) else {}
            mode = str(node.get('mode') or '').strip()
            requires_approval = (
                bool(node.get('requires_approval')) if 'requires_approval' in node
                else mode == 'human'
            )
            ready_details.append({
                'step_id': step_id,
                'mode': mode,
                'requires_approval': requires_approval,
                'default_approval': 'required' if requires_approval else 'not_required',
                'approval_timing': (
                    'after_step_execution' if requires_approval else 'none'
                ),
                'execution_tool': (
                    'advance_step_and_hand_off' if requires_approval else 'advance_step'
                ),
            })
        completed = bool(projection.get('completed'))
        return {
            **result,
            'status': 'completed' if completed else 'active',
            'outcome': 'workflow_completed' if completed else ('workflow_adjusted' if superseded else 'step_succeeded'),
            'superseded_attempts': sorted(superseded),
            'ready_steps': ready,
            'ready_step_details': ready_details,
            'approval_by_step': {
                item['step_id']: item['default_approval'] for item in ready_details
            },
            'next_action': {
                'tool': None if completed else 'advance_step',
                'instruction': (
                    'Workflow is complete; summarize the final result to the user.'
                    if completed else
                    ('Core committed a dynamic adjustment. Superseded attempts are previous versions, '
                     'not execution failures. The workflow remains active; use the returned Ready frontier '
                     'to execute the new revision within the authorized scope. '
                     if superseded else '')
                    + ('Continue in this same ChatAgent turn by selecting exactly one ID from the '
                       'returned ready_steps. Never batch IDs or start Workflow SubAgents in '
                       'parallel; wait for each terminal result before selecting the next step. '
                       'Stop only for a terminal state, required user input, explicit user '
                       'boundary, or a failed step decision. If the next Ready '
                       'Workflow step requires human approval, execute it with advance_step_and_hand_off; '
                       'approval happens after that step runs, for its result, so do not ask whether '
                       'to execute the step.')
                ),
            },
            'command_id': resolved_command_id,
        }

    def stop_workflow(self, session_id: str, command_id: str = '') -> Dict[str, Any]:
        """Explicitly pause one Session; preserve state and never prepare a replacement."""
        resolved_command_id = command_id or str(uuid.uuid4())
        result = self._client().stop_workflow(session_id, resolved_command_id).result
        return {**result, 'command_id': resolved_command_id}

    def resume_workflow(self, session_id: str, command_id: str = '') -> Dict[str, Any]:
        """Resume the same stopped Session; refresh projection before advancing."""
        resolved_command_id = command_id or str(uuid.uuid4())
        result = self._client().resume_workflow(session_id, resolved_command_id).result
        return {**result, 'command_id': resolved_command_id}

    def get_workflow_command(self, command_id: str) -> Dict[str, Any]:
        """Reconcile an uncertain transition using its previously returned command_id."""
        return self._client().get_command(command_id).result

    def import_input_resource(self, name: str, mime_type: str,
                              content_base64: str) -> Dict[str, Any]:
        """Store immutable attachment bytes as a public Workflow Input Resource."""
        return self._client().import_input_resource(
            name, mime_type, base64.b64decode(content_base64)).result

    def read_input_resource(self, resource_id: str) -> Dict[str, Any]:
        """Read an authorized immutable Input Resource, returning base64 content."""
        value = self._client().read_input_resource(resource_id)
        content = value.pop('content', b'')
        value['content_base64'] = base64.b64encode(content).decode('ascii')
        return value

    def list_workflow_inputs(self, session_id: str) -> Dict[str, Any]:
        """List durable Input Resource bindings for a Workflow Session."""
        return self._client().list_workflow_inputs(session_id).result

    def bind_workflow_input(self, session_id: str, material_id: str,
                            resource: InputResourceRef, command_id: str = '') -> Dict[str, Any]:
        """Bind an exact immutable resource revision to a Session material."""
        resolved_command_id = command_id or str(uuid.uuid4())
        value = resource.model_dump() if isinstance(resource, InputResourceRef) else resource
        result = self._client().bind_workflow_input(
            session_id, material_id, value, resolved_command_id).result
        return {**result, 'command_id': resolved_command_id}

    def list_artifacts(self, session_id: str) -> Dict[str, Any]:
        """List selected output Artifact revisions, including deletion tombstones."""
        return self._client().list_artifacts(session_id).result

    def reorder_artifact_pages(self, session_id: str, slot_ids: List[str],
                               order: List[int]) -> Dict[str, Any]:
        """Move aligned lists together using current 1-based visual page positions."""
        if (not order or any(type(page) is not int for page in order)
                or sorted(order) != list(range(1, len(order) + 1))):
            raise ValueError('order must contain every current visual page exactly once')
        client = self._client()
        changes = []
        for slot in sorted(set(slot_ids)):
            state = client.get_slot_order(session_id, slot).result
            indices = state.get('order_list') or []
            if not indices:
                continue
            if len(indices) != len(order):
                raise ValueError(f'{slot} is not aligned with the requested page order')
            changes.append({'slot_id': slot, 'order': [indices[page - 1] for page in order],
                            'version': int(state.get('order_version') or 0)})
        result = client.reorder_slot_orders(session_id, changes).result
        return {**result, 'page_order': order, 'reordered_slots': [item['slot_id'] for item in changes]}

    def read_artifact(self, artifact_id: str) -> Dict[str, Any]:
        """Read one authorized immutable Artifact revision and lineage."""
        return self._client().read_artifact(artifact_id).result

    def patch_artifact(self, artifact_id: str, base_revision: int, value: Any,
                       content_type: str = 'json', caption: str = '',
                       command_id: str = '', base_draft_version: Optional[int] = None) -> Dict[str, Any]:
        """Create a new selected Artifact revision without overwriting history."""
        resolved_command_id = command_id or str(uuid.uuid4())
        options = {'base_draft_version': base_draft_version} if base_draft_version is not None else {}
        result = self._client().patch_artifact(
            artifact_id, base_revision, value, content_type, caption, resolved_command_id, **options).result
        return {**result, 'command_id': resolved_command_id}

    def delete_artifact(self, artifact_id: str, base_revision: int,
                        command_id: str = '') -> Dict[str, Any]:
        """Create a selected deletion tombstone revision; never erase history."""
        resolved_command_id = command_id or str(uuid.uuid4())
        result = self._client().delete_artifact(
            artifact_id, base_revision, resolved_command_id).result
        return {**result, 'command_id': resolved_command_id}

    def list_skills(self) -> Dict[str, Any]:
        """List Skills visible for deterministic Skill-to-Workflow conversion."""
        return self._client().list_skills().result

    def get_skill_conversion_context(self, skill_id: str,
                                     revision_id: str = '') -> Dict[str, Any]:
        """Read the complete immutable Skill snapshot; never summarize with a tool model."""
        return self._client().get_skill_conversion_context(skill_id, revision_id).result

    def create_workflow_draft(self, name: str, files: Dict[str, str], skill_id: str = '',
                              revision_id: str = '', tree_hash: str = '',
                              source_type: str = '', *, idempotency_key: str = '',
                              task_context: Optional[Dict[str, Any]] = None,
                              diagnose: bool = False) -> Dict[str, Any]:
        """Store exact Agent-authored Workflow package files as a draft."""
        result = self._client().create_workflow_draft(
            name, skill_id, revision_id, tree_hash, files, source_type,
            idempotency_key=idempotency_key, task_context=task_context, diagnose=diagnose).result
        return {**result['draft'], **{key: result[key] for key in ('diagnostics', 'diagnostic_error') if key in result}}

    def list_workflow_drafts(self) -> Dict[str, Any]:
        """List Workflow drafts owned by the current user."""
        return self._client().list_workflow_drafts().result

    def get_workflow_draft(self, draft_id: str) -> Dict[str, Any]:
        """Read one Workflow draft and its exact package files."""
        return self._client().get_workflow_draft(draft_id).result

    def delete_workflow_draft(self, draft_id: str) -> Dict[str, Any]:
        """Delete an unpublished Workflow draft; published revisions are unaffected."""
        return self._client().delete_workflow_draft(draft_id).result

    def update_workflow_draft_file(self, draft_id: str, path: str, content: str,
                                   expected_version: int) -> Dict[str, Any]:
        """Store one exact Agent-authored file with optimistic version checking."""
        result = self._client().update_workflow_draft_file(
            draft_id, path, content, expected_version).result
        return result['draft']

    def update_workflow_draft_files(self, draft_id: str, files: Dict[str, str], expected_version: int,
                                    *, diagnose: bool = True, request_update: str = '',
                                    task_context: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
        """Save the package patch and diagnose the exact saved version once."""
        result = self._client().update_workflow_draft_files(
            draft_id, files, expected_version, diagnose=diagnose, request_update=request_update,
            **({'task_context': task_context} if task_context is not None else {})).result
        return {**result['draft'], **{key: result[key] for key in ('diagnostics', 'diagnostic_error') if key in result}}

    def start_workflow_draft(self, draft_id: str, expected_version: int, request_context: str,
                             workflow_mode: str, input_bindings: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
        """Execute a local draft without adding it to the published catalog."""
        started = self._client().start_workflow_draft(
            draft_id, expected_version, self._origin_ref, request_context, workflow_mode, input_bindings).result
        ready = self.get_ready_steps(str(started['session_id']))
        return {**started, **ready}

    def validate_workflow_draft(self, draft_id: str) -> Dict[str, Any]:
        """Run the deterministic Workflow compiler; never repair with an internal model."""
        return self._client().validate_workflow_draft(draft_id).result

    def get_workflow_diagnostics(self, draft_id: str) -> Dict[str, Any]:
        """Read deterministic graph, package, capability, and script diagnostics."""
        return self._client().get_workflow_diagnostics(draft_id).result

    def publish_workflow(self, draft_id: str) -> Dict[str, Any]:
        """Publish a draft only after deterministic diagnostics are valid."""
        return self._client().publish_workflow(draft_id).result

    def list_workflow_versions(self, workflow_ref: str) -> Dict[str, Any]:
        """List immutable published revisions for one Workflow."""
        return self._client().list_workflow_versions(workflow_ref).result

    def archive_workflow(self, workflow_ref: str) -> Dict[str, Any]:
        """Archive a published Workflow while preserving immutable history."""
        return self._client().archive_workflow(workflow_ref).result

    def restore_workflow(self, workflow_ref: str) -> Dict[str, Any]:
        """Restore an archived Workflow without changing its revisions."""
        return self._client().restore_workflow(workflow_ref).result

    def tools(self) -> List[Callable[..., Any]]:
        """Return the complete common tool set in stable lifecycle order."""
        tools = [
            self.workflow_connection_status, self.list_workflows, self.get_workflow,
            self.prepare_workflow, self.start_workflow,
            self.get_workflow_state, self.get_ready_steps, self.advance_step,
            self.stop_workflow, self.resume_workflow, self.get_workflow_command,
            self.import_input_resource, self.read_input_resource,
            self.list_workflow_inputs, self.bind_workflow_input,
            self.list_artifacts, self.read_artifact, self.patch_artifact,
            self.delete_artifact, self.list_skills, self.get_skill_conversion_context,
            self.create_workflow_draft, self.list_workflow_drafts,
            self.get_workflow_draft, self.delete_workflow_draft,
            self.update_workflow_draft_file, self.update_workflow_draft_files,
            self.validate_workflow_draft, self.get_workflow_diagnostics,
            self.publish_workflow, self.list_workflow_versions,
            self.archive_workflow, self.restore_workflow,
        ]
        if self._origin_ref:
            tools.remove(self.start_workflow)
        return tools
