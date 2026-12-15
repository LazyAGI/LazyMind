"""Workflow API routes.

Routes:
    POST /api/writer/documents:sync      Persist a LazyMind WriterDocument edit.
    POST /api/writer/documents:convert   Convert Writer document content.
    POST /api/document/actions:invoke    Invoke a shared built-in document action.
    POST /api/document:inspect           Inspect Markdown or Writer IR content.
    POST /api/document:normalize-generated Normalize generated Markdown headings.
    GET  /api/document/providers         List registered document providers.
    POST /api/subagent/tasks:cancel      LazyMind task cancellation callback.
"""
from __future__ import annotations

import base64
import inspect
import json
import logging
import os
import platform
import shutil
import sys
import tempfile
from pathlib import Path
from typing import Any, Dict, List, Literal, Optional

import httpx
import yaml
from fastapi import APIRouter, HTTPException, Response
from pydantic import BaseModel, Field, ValidationError

from lazymind.chat.engine.tool_auth import inject_tool_config
from lazyllm.tools.writer.data_models import WriterDocument
from lazyllm.tools.writer.utils import convert_writer_content
from lazyllm.tools.writer.utils.pandoc import PandocError
from lazymind.document_tools import (
    DocumentActionError,
    inspect_document,
    invoke_document_action,
    list_document_providers,
    sync_writer_documents,
)
from lazymind.document_tools.artifacts import normalize_generated_markdown
from lazymind.config import config
from lazymind.model_config import inject_model_config
from lazymind.workflow_sdk import WorkflowClient
from lazymind.workflow_toolkit import load_workflow_package_tools

router = APIRouter()
logger = logging.getLogger(__name__)


def _env_flag_enabled(*names: str) -> bool:
    return any((os.environ.get(name) or '').strip().lower() == 'true' for name in names)


def _resolve_executable(command: str) -> Optional[str]:
    command = (command or '').strip()
    if not command:
        return None
    candidate = Path(command)
    return str(candidate) if candidate.is_file() else shutil.which(command)


def _local_platform_target() -> tuple[str, str]:
    target_platform = (
        'windows'
        if sys.platform == 'win32'
        else ('darwin' if sys.platform == 'darwin' else 'linux')
    )
    machine = platform.machine().strip().lower()
    target_arch = 'x64' if machine in {'amd64', 'x86_64'} else ('arm64' if machine in {'arm64', 'aarch64'} else machine)
    return target_platform, target_arch


def _local_editable_ppt_deps_dir(export_cli: Path) -> Path:
    deps_env = (os.environ.get('LAZYMIND_PPT_EXPORT_DEPS') or '').strip()
    return Path(deps_env) if deps_env else export_cli.parent


def _local_editable_pptx_installed() -> bool:
    export_cli = Path((os.environ.get('LAZYMIND_PPT_EXPORT_CLI') or '').strip())
    if not export_cli.is_file():
        return False
    install_dir = _local_editable_ppt_deps_dir(export_cli)
    node_modules = export_cli.parent / 'node_modules'
    if not (node_modules / 'pptxgenjs').is_dir() and (install_dir / 'node_modules' / 'pptxgenjs').is_dir():
        node_modules = install_dir / 'node_modules'
    manifest_path = install_dir / 'bundle-manifest.json'
    if (
        not manifest_path.is_file()
        or not (node_modules / 'pptxgenjs').is_dir()
        or not (node_modules / 'playwright').is_dir()
    ):
        return False
    try:
        manifest = json.loads(manifest_path.read_text(encoding='utf-8'))
    except (OSError, json.JSONDecodeError):
        return False
    target_platform, target_arch = _local_platform_target()
    if manifest.get('platform') != target_platform or manifest.get('arch') != target_arch:
        return False
    if not _resolve_executable(os.environ.get('LAZYMIND_PPT_EXPORT_NODE') or 'node'):
        return False
    browsers_dir = Path(
        (os.environ.get('PLAYWRIGHT_BROWSERS_PATH') or '').strip() or str(install_dir / 'browsers')
    )
    patterns = (
        'chromium_headless_shell-*/**/chrome-headless-shell',
        'chromium_headless_shell-*/**/chrome-headless-shell.exe',
        'chromium_headless_shell-*/**/headless_shell',
        'chromium-*/**/chrome',
        'chromium-*/**/chrome.exe',
        'chromium-*/**/Chromium',
    )
    return browsers_dir.is_dir() and any(
        candidate.is_file() for pattern in patterns for candidate in browsers_dir.glob(pattern)
    )


def editable_pptx_enabled() -> bool:
    if (os.environ.get('LAZYMIND_RUNTIME_MODE') or '').strip().lower() == 'local':
        return _local_editable_pptx_installed()
    return _env_flag_enabled('LAZYMIND_OUTPUT_EDITABLE_PPT', 'OUTPUT_EDITABLE_PPT')


class TaskCancelRequest(BaseModel):
    task_id: Optional[str] = None
    conversation_id: Optional[str] = None
    history_id: Optional[str] = None
    attempt_id: Optional[str] = None
    lease_token: Optional[str] = None


class TaskCancelResponse(BaseModel):
    ok: bool
    executor_stopped: Optional[bool] = None


class WorkflowDriverRequest(BaseModel):
    workflow_id: str
    step_id: str
    step_result: str
    acceptance: str = ''
    driver_prompt: str = ''
    session_id: Optional[str] = None
    history_files_per_turn: Optional[Dict[str, List[str]]] = None
    llm_config: Optional[Dict[str, Any]] = None
    workflow_artifacts_summary: Optional[str] = None


class WorkflowDriverResponse(BaseModel):
    message: str


class WriterDocumentSyncRequest(BaseModel):
    source_document: WriterDocument
    revised_document: WriterDocument
    tool_config: Dict[str, Any] = Field(default_factory=dict)


class WriterDocumentConvertRequest(BaseModel):
    source_format: Literal['markdown', 'lmd', 'writer_document']
    target_format: Literal['markdown', 'lmd', 'latex']
    content: str
    document_id: str = 'writer-document'
    language: Literal['zh-CN', 'en-US'] | None = None
    materialized_numbering: bool = True


class PptExportPage(BaseModel):
    html: str
    notes: str = ''


class PptExportRequest(BaseModel):
    pages: List[PptExportPage] = Field(default_factory=list)
    content_base64: Optional[str] = None
    filename: Optional[str] = None
    embed_fonts: bool = True
    table_overflow: Literal['paginate', 'preserve', 'strict'] = 'paginate'


def _writer_artifact(result: dict, key: Optional[str] = None) -> str:
    path = result.get('artifact_path') if key is None else (
        (result.get('metadata') or {}).get('artifact_paths') or {}
    ).get(key)
    if not path:
        raise ValueError(f'Writer tool did not return artifact {key or "primary"!r}.')
    return path


class WorkflowActionInvokeRequest(BaseModel):
    workflow_id: str
    revision_id: str
    tree_hash: str = ''
    user_id: str = ''
    action: str
    phase: Literal['preview', 'execute']
    slot: str
    artifact: Any = None
    arguments: Dict[str, Any] = Field(default_factory=dict)
    artifact_store: str = ''
    llm_config: Optional[Dict[str, Any]] = None
    generation_responses: Optional[list[Dict[str, Any]]] = None
    tool_config: Optional[Dict[str, Any]] = None


class DocumentActionInvokeRequest(BaseModel):
    reference: str
    phase: Literal['preview', 'execute']
    artifact: Any = None
    arguments: Dict[str, Any] = Field(default_factory=dict)
    artifact_store: str = ''
    llm_config: Optional[Dict[str, Any]] = None
    tool_config: Optional[Dict[str, Any]] = None


class DocumentInspectRequest(BaseModel):
    artifact: Any
    document_schema: str = Field(default='', alias='schema')


class GeneratedMarkdownRequest(BaseModel):
    text: str


@router.post(
    '/api/writer/documents:sync',
    summary='Deprecated: persist an edited bound WriterDocument',
    deprecated=True,
)
def sync_writer_document(request: WriterDocumentSyncRequest) -> dict:
    if not request.tool_config:
        raise HTTPException(status_code=400, detail='A provider credential is required.')

    try:
        inject_tool_config(request.tool_config)
        return sync_writer_documents(request.source_document, request.revised_document)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        raise HTTPException(status_code=502, detail=str(exc)) from exc


_PANDOC_HTTP_STATUS = {
    'PANDOC_NOT_FOUND': 503,
    'PANDOC_NOT_EXECUTABLE': 503,
    'PANDOC_VERSION_UNSUPPORTED': 503,
    'PANDOC_TIMEOUT': 504,
    'PANDOC_INPUT_TOO_LARGE': 413,
    'PANDOC_OUTPUT_TOO_LARGE': 413,
    'PANDOC_TEMPLATE_INVALID': 500,
    'PANDOC_FILTER_FAILED': 500,
    'PANDOC_CONVERSION_FAILED': 422,
}


def _pandoc_http_detail(exc: PandocError) -> Dict[str, Any]:
    # Diagnostics can contain local paths or excerpts from user input. Expose and
    # log only stable, non-sensitive fields at this API boundary.
    safe_detail_keys = {
        'actual_version', 'input_bytes', 'language', 'max_input_bytes',
        'max_output_bytes', 'output_bytes', 'required_version', 'stage',
        'timeout_seconds',
    }
    detail: Dict[str, Any] = {'code': exc.code, 'message': str(exc)}
    detail.update({key: value for key, value in exc.details.items() if key in safe_detail_keys})
    return detail


@router.post('/api/writer/documents:convert', summary='Convert Writer document content')
def convert_writer_document(request: WriterDocumentConvertRequest) -> Response:
    try:
        converted = convert_writer_content(
            request.content,
            request.source_format,
            request.target_format,
            document_id=request.document_id,
            language=request.language,
            materialized_numbering=request.materialized_numbering,
        )
    except PandocError as exc:
        logger.warning(
            'Pandoc conversion failed: code=%s details=%s',
            exc.code,
            {key: value for key, value in _pandoc_http_detail(exc).items() if key != 'message'},
        )
        raise HTTPException(
            status_code=_PANDOC_HTTP_STATUS.get(exc.code, 500),
            detail=_pandoc_http_detail(exc),
        ) from exc
    except (TypeError, ValueError) as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc
    media_type = {
        'markdown': 'text/markdown; charset=utf-8',
        'lmd': 'application/vnd.lazymind.writer+json; charset=utf-8',
        'latex': 'application/x-tex; charset=utf-8',
    }[request.target_format]
    return Response(content=converted.encode('utf-8'), media_type=media_type)


@router.post('/api/document/actions:invoke', summary='Invoke a built-in document action')
def invoke_builtin_document_action(
    request: DocumentActionInvokeRequest,
) -> Dict[str, Any]:
    try:
        inject_model_config(request.llm_config or {})
        inject_tool_config(request.tool_config or {})
        result = invoke_document_action(
            request.reference,
            request.phase,
            request.arguments,
            artifact=request.artifact,
            artifact_store=request.artifact_store,
        )
        return {'result': result}
    except DocumentActionError as exc:
        detail: Dict[str, Any] = {
            'code': exc.error_code,
            'message': str(exc),
            'retryable': exc.retryable,
        }
        detail.update(exc.details)
        raise HTTPException(status_code=exc.status_code, detail=detail) from exc


@router.post('/api/document:inspect', summary='Inspect a document artifact')
def inspect_document_artifact(request: DocumentInspectRequest) -> Dict[str, Any]:
    try:
        return inspect_document(request.artifact, request.document_schema)
    except ValueError as exc:
        raise HTTPException(status_code=422, detail=str(exc)) from exc


@router.post('/api/document:normalize-generated', summary='Normalize generated Markdown headings')
def normalize_generated_document(request: GeneratedMarkdownRequest) -> Dict[str, str]:
    return {'text': normalize_generated_markdown(request.text)}


@router.get('/api/document/providers', summary='List document providers')
def document_providers() -> Dict[str, Any]:
    return {'providers': list_document_providers()}


def _action_definition(
    request: WorkflowActionInvokeRequest,
) -> tuple[Dict[str, Any], Dict[str, Any]]:
    package = WorkflowClient(
        str(config['core_api_url']).rstrip('/'), request.user_id,
        host='lazymind', transport=httpx,
    ).get_workflow(request.workflow_id, request.revision_id).result
    if str(package.get('revision_id') or '') != request.revision_id:
        raise HTTPException(status_code=409, detail='workflow revision changed')
    if request.tree_hash and str(package.get('tree_hash') or '') != request.tree_hash:
        raise HTTPException(status_code=409, detail='workflow tree hash changed')
    files = package.get('files') if isinstance(package.get('files'), dict) else {}
    encoded = files.get('workflow.yaml')
    if not encoded:
        raise HTTPException(status_code=404, detail='workflow definition not found')
    raw = base64.b64decode(encoded) if isinstance(encoded, str) else bytes(encoded)
    document = yaml.safe_load(raw.decode('utf-8')) or {}
    # Portable conversion is a shared, read-only document capability for every
    # workflow, including pinned packages created before the copy UI existed.
    if request.action == 'convert_document' and request.arguments.get('output_format') in {
        'markdown', 'latex', 'text',
    }:
        return {
            'slots': [request.slot],
            'preview_tool': 'builtin:document.convert_document.v1',
            'execute_tool': 'builtin:document.convert_document.v1',
        }, package
    actions = document.get('artifact_actions') or {}
    definition = actions.get(request.action) if isinstance(actions, dict) else None
    if not isinstance(definition, dict):
        raise HTTPException(status_code=404, detail='artifact action not found')
    return definition, package


@router.post('/api/workflow/actions:invoke', summary='Invoke a Workflow-owned artifact action')
def invoke_workflow_action(request: WorkflowActionInvokeRequest) -> Dict[str, Any]:
    definition, package = _action_definition(request)
    if request.slot not in (definition.get('slots') or []):
        raise HTTPException(status_code=400, detail='action is not enabled for this slot')
    tool_name = str(definition.get(f'{request.phase}_tool') or '')
    if not tool_name:
        raise HTTPException(status_code=422, detail={
            'code': 'DOCUMENT_ACTION_UNAVAILABLE',
            'message': f'Action {request.action!r} does not support {request.phase!r}.',
        })
    kwargs = dict(request.arguments)
    reserved = {'artifact', 'artifact_store', 'slot', 'context'} & kwargs.keys()
    if reserved:
        raise HTTPException(status_code=422, detail={
            'code': 'WORKFLOW_ACTION_INVALID',
            'message': f'reserved arguments: {sorted(reserved)}',
        })
    try:
        inject_model_config(request.llm_config or {})
        inject_tool_config(request.tool_config or {})
        if tool_name.startswith('builtin:'):
            result = invoke_document_action(
                tool_name, request.phase, kwargs,
                artifact=request.artifact,
                artifact_store=request.artifact_store,
                slot=request.slot,
                action=request.action,
            )
            return {'result': result}
        try:
            tools = load_workflow_package_tools(
                package, [tool_name], request.workflow_id, request.revision_id,
            )
        except Exception as exc:
            raise HTTPException(
                status_code=500, detail='artifact action tool is unavailable'
            ) from exc
        tool = tools.get(tool_name)
        if tool is None:
            raise HTTPException(
                status_code=500, detail='artifact action tool is unavailable'
            )
        parameters = inspect.signature(tool).parameters
        if 'artifact' in parameters:
            kwargs['artifact'] = request.artifact
        if 'artifact_store' in parameters:
            kwargs['artifact_store'] = request.artifact_store
        if 'slot' in parameters:
            kwargs['slot'] = request.slot
        from lazymind.chat.workflow.action_generation import generation_scope, GenerationRequired
        try:
            with generation_scope(request.generation_responses):
                return {'result': tool(**kwargs)}
        except GenerationRequired as pending:
            return {'result': {'status': 'needs_generation', 'generation_request': pending.request}}
    except HTTPException:
        raise
    except DocumentActionError as exc:
        print(
            f'Workflow document action error: workflow={request.workflow_id} '
            f'action={request.action} phase={request.phase}; '
            f'code={exc.error_code}; error={str(exc)!r}; details={exc.details!r}',
            flush=True,
        )
        detail: Dict[str, Any] = {
            'code': exc.error_code,
            'message': str(exc),
            'retryable': exc.retryable,
        }
        detail.update(exc.details)
        raise HTTPException(status_code=exc.status_code, detail=detail) from exc
    except PandocError as exc:
        raise HTTPException(
            status_code=_PANDOC_HTTP_STATUS.get(exc.code, 500),
            detail=_pandoc_http_detail(exc),
        ) from exc
    except ValueError as exc:
        code = str(getattr(exc, 'error_code', 'WORKFLOW_ACTION_INVALID'))
        logger.warning('Workflow artifact action rejected: workflow=%s action=%s phase=%s code=%s reason=%s',
                       request.workflow_id, request.action, request.phase, code, str(exc))
        detail: Dict[str, Any] = {'code': code, 'message': str(exc)}
        detail.update(getattr(exc, 'details', {}) or {})
        status = 409 if code in {'SELECTION_AMBIGUOUS', 'SELECTION_STALE'} else 422
        raise HTTPException(status_code=status, detail=detail) from exc
    except TypeError as exc:
        logger.warning('Workflow artifact action arguments rejected: workflow=%s action=%s phase=%s reason=%s',
                       request.workflow_id, request.action, request.phase, str(exc))
        raise HTTPException(
            status_code=422,
            detail={'code': 'WORKFLOW_ACTION_INVALID', 'message': str(exc)},
        ) from exc
    except Exception as exc:
        print(
            f'Workflow artifact action failed: workflow={request.workflow_id} '
            f'action={request.action} phase={request.phase}; error={exc!r}',
            flush=True,
        )
        logger.exception(
            'Workflow artifact action failed: workflow=%s action=%s phase=%s',
            request.workflow_id, request.action, request.phase,
        )
        raise HTTPException(
            status_code=502,
            detail={'code': 'WORKFLOW_ACTION_FAILED', 'message': str(exc)},
        ) from exc


@router.post('/api/workflow/driver', response_model=WorkflowDriverResponse,
             summary='Evaluate a terminal Workflow attempt')
async def workflow_driver(req: WorkflowDriverRequest) -> WorkflowDriverResponse:
    from lazymind.chat.workflow.driver_agent import DriverEvaluationError, evaluate_step

    try:
        result = evaluate_step(
            workflow_id=req.workflow_id, step_id=req.step_id, step_result=req.step_result,
            acceptance=req.acceptance, driver_prompt=req.driver_prompt,
            session_id=req.session_id,
            user_files=[p for paths in (req.history_files_per_turn or {}).values() for p in paths] or None,
            llm_config=req.llm_config,
            workflow_artifacts_summary=req.workflow_artifacts_summary,
        )
    except DriverEvaluationError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc
    return WorkflowDriverResponse(message=result['message'])


@router.post('/api/workflow/task-cancel', response_model=TaskCancelResponse, response_model_exclude_none=True,
             summary='Cancel a running SubAgent task')
async def task_cancel(req: TaskCancelRequest) -> TaskCancelResponse:
    """Enqueue a cancel signal for a running SubAgent ReAct loop.

    Called by the Go EventLoop when the user stops chat generation.
    The signal is written into the FileSystemQueue(klass='cancel') scoped
    to the task's sid, causing the ReAct stop_condition to raise CancelledError.

    Supports two identification modes:
    - task_id: direct task/session ID (original SubAgent path)
    - conversation_id: looks up the active chat session from _active_sessions
    """
    from lazymind.chat.service.chat_service import _active_sessions, _active_turn_sessions
    from lazymind.chat.engine.agent_runtime.cancellation import request_cancel
    from lazymind.chat.engine.agent_runtime.steering import steering_registry
    try:
        sid: Optional[str] = None
        if req.conversation_id:
            sid = (_active_turn_sessions.get((req.conversation_id, req.history_id))
                   if req.history_id else _active_sessions.get(req.conversation_id))
        elif req.task_id:
            sid = req.task_id

        if not sid:
            # In router mode the parent process receives Core callbacks while
            # the active chat session (and steering inbox) lives in exactly one
            # child worker. Fan the cancellation out to the current workers;
            # non-owners answer ``ok: false`` and the owner closes steering
            # acceptance before interrupting its ReAct loop.
            if (
                req.conversation_id
                and config['enable_router']
                and not config['router_child_proxied_only']
            ):
                from lazymind.router.core.registry import get_global_registry

                workers = await get_global_registry().list_active_instances()
                urls = sorted({worker.url.rstrip('/') for worker in workers})
                headers = {
                    'X-LazyMind-Internal-Token': str(config['core_internal_token'] or ''),
                }
                async with httpx.AsyncClient(timeout=5.0, trust_env=False, headers=headers) as client:
                    for url in urls:
                        try:
                            response = await client.post(
                                f'{url}/api/workflow/task-cancel',
                                json=req.model_dump(),
                            )
                            body = response.json()
                        except (httpx.HTTPError, ValueError):
                            continue
                        if response.status_code == 200 and body.get('ok') is True:
                            return TaskCancelResponse(ok=True)
            return TaskCancelResponse(ok=False)

        if req.conversation_id:
            steering_registry.stop_accepting_for_session(req.conversation_id, sid)
        request_cancel(sid)
        if req.task_id and req.attempt_id and req.lease_token:
            # Only the parent process owns the Workflow Executor, including in
            # router mode. Model workers cannot confirm this attempt's exit.
            from lazymind.chat.workflow.remote_executor import workflow_attempt_is_running

            return TaskCancelResponse(ok=True, executor_stopped=not workflow_attempt_is_running(
                req.attempt_id, req.lease_token))
    except Exception as exc:
        raise HTTPException(status_code=500, detail=str(exc))
    return TaskCancelResponse(ok=True)


@router.get('/api/workflow/ppt/capabilities', summary='PPT export capability flags')
async def ppt_export_capabilities() -> dict:
    enabled = editable_pptx_enabled()
    return {
        'editable_pptx': enabled,
        'mode': 'editable' if enabled else 'raster',
        'dependency_missing': not enabled,
    }


async def _final_pptx_response(source: Path, filename: str):
    """The HTTP adapter has no executing model: preserve bytes, never invent approval."""
    import asyncio
    from fastapi.responses import FileResponse
    from starlette.background import BackgroundTask
    from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview

    session = DeliveryReview(source, source.parent / 'final-review')
    review = await asyncio.to_thread(session.run)
    temp_file = tempfile.NamedTemporaryFile(suffix='.pptx', delete=False)
    temp_path = Path(temp_file.name)
    temp_file.close()
    try:
        shutil.copy2(session.selected, temp_path)
    except BaseException:
        temp_path.unlink(missing_ok=True)
        raise
    filename = Path(filename).name.strip() or 'presentation.pptx'
    if not filename.lower().endswith('.pptx'):
        filename += '.pptx'
    headers = {
        'X-LazyMind-Pptx-Quality': review['quality_status'],
        'X-LazyMind-Pptx-Sha256': review['final_sha256'],
        'X-LazyMind-Pptx-Review-Cost': json.dumps(review['cost'], separators=(',', ':')),
    }
    return FileResponse(
        path=str(temp_path), status_code=422 if review['quality_status'] == 'needs_revision' else 200,
        headers=headers, filename=filename,
        media_type='application/vnd.openxmlformats-officedocument.presentationml.presentation',
        background=BackgroundTask(temp_path.unlink, missing_ok=True),
    )


@router.post('/api/workflow/ppt/export', summary='Export or check the final PPTX and report review status')
async def export_ppt_from_html(req: PptExportRequest):
    """Write preview HTML into a temporary deck and invoke the configured exporter."""
    import asyncio
    import re
    import subprocess
    import urllib.error
    import urllib.request
    import uuid

    if req.content_base64 is not None:
        from lazymind.chat.workflow.external_ppt_tools import ppt_inspect_pptx, ExternalToolError
        try:
            if req.pages:
                raise ValueError('Supply either final PPTX bytes or HTML pages, not both')
            ppt_inspect_pptx(req.content_base64)
            with tempfile.TemporaryDirectory(prefix='pptx-final-export-') as directory:
                source = Path(directory) / 'presentation.pptx'
                source.write_bytes(base64.b64decode(req.content_base64, validate=True))
                return await _final_pptx_response(source, Path(req.filename or 'presentation.pptx').name)
        except (ExternalToolError, ValueError) as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc

    if not editable_pptx_enabled():
        local = (os.environ.get('LAZYMIND_RUNTIME_MODE') or '').strip().lower() == 'local'
        detail = (
            'Editable PPTX export dependency is not installed in the local runtime.'
            if local else
            'Editable PPTX export is disabled. Deploy with LAZYMIND_OUTPUT_EDITABLE_PPT=true, '
            'or use browser raster export.'
        )
        raise HTTPException(status_code=501, detail=detail)

    pages = [page for page in (req.pages or []) if (page.html or '').strip()]
    if not pages:
        raise HTTPException(status_code=400, detail='pages with html are required')

    def sanitize_html(raw: str) -> str:
        value = (raw or '').strip()
        value = re.sub(r'(?is)<think\b[^>]*>[\s\S]*?</think>', '', value).strip()
        value = re.sub(r'(?is)^<think\b[^>]*>[\s\S]*?(?=<!doctype|<html\b|```)', '', value).strip()
        fence = re.search(r'(?is)```(?:html)?\s*\n([\s\S]*?)```', value)
        if fence:
            value = fence.group(1).strip()
        document = re.search(r'(?is)(<!doctype\s+html\b[\s\S]*?</html>|<html\b[\s\S]*?</html>)', value)
        return document.group(1).strip() if document else value

    def export_error_for_log(detail: str) -> str:
        detail = re.sub(r'''(?i)data:[^\s"'<>]+''', 'data:[redacted]', detail)
        detail = re.sub(r'''(?i)(https?://[^\s"'<>?]+)\?[^\s"'<>]+''', r'\1?[redacted]', detail)
        return detail.strip()[-4000:]

    workspace = Path(os.environ.get('LAZYMIND_SUBAGENT_WORKSPACE') or '/data/subagent')
    job_id = f'ppt_export_{uuid.uuid4().hex[:12]}'
    deck_dir = workspace / '.ppt_on_demand' / job_id
    pages_dir = deck_dir / 'pages'
    pages_dir.mkdir(parents=True, exist_ok=True)
    for index, page in enumerate(pages, start=1):
        (pages_dir / f'page_{index:03d}.html').write_text(sanitize_html(page.html), encoding='utf-8')
        if page.notes.strip():
            (pages_dir / f'page_{index:03d}.notes.txt').write_text(page.notes.strip(), encoding='utf-8')
    (deck_dir / 'task_pack.json').write_text(
        json.dumps({'deck_id': job_id, 'deck_dir': str(deck_dir)}, ensure_ascii=False), encoding='utf-8'
    )
    (deck_dir / 'review.md').write_text('# on-demand export\n', encoding='utf-8')

    export_cli = (os.environ.get('LAZYMIND_PPT_EXPORT_CLI') or '').strip()
    export_node = _resolve_executable(os.environ.get('LAZYMIND_PPT_EXPORT_NODE') or 'node')
    if export_cli and export_node and Path(export_cli).is_file():
        options: Dict[str, Any] = {}
        if os.name == 'nt':
            options['creationflags'] = subprocess.CREATE_NO_WINDOW
        export_env = os.environ.copy()
        export_env['LAZYMIND_FONT_SUBSET_PYTHON'] = sys.executable
        if export_env.get('LAZYMIND_NODE_RUN_AS_NODE', '').strip().lower() == 'true':
            export_env['ELECTRON_RUN_AS_NODE'] = '1'
        args = [export_node, export_cli, '--deck-dir', str(deck_dir), '--force']
        args.extend(['--table-overflow', req.table_overflow])
        if not req.embed_fonts:
            args.append('--no-embed-fonts')
        process = await asyncio.create_subprocess_exec(
            *args,
            stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE,
            env=export_env, **options,
        )
        stdout, stderr = await process.communicate()
        raw = stdout.decode('utf-8', errors='replace')
        if process.returncode != 0:
            detail = stderr.decode('utf-8', errors='replace') or raw
            logger.error('PPTX export failed: job=%s pages=%d exit_code=%s error=%s',
                         job_id, len(pages), process.returncode, export_error_for_log(detail))
            shutil.rmtree(deck_dir, ignore_errors=True)
            raise HTTPException(
                status_code=422 if 'PPTX_READABILITY:' in detail else 502,
                detail=f'ppt-export failed: {detail[-1500:]}',
            )
    else:
        export_base = (
            os.environ.get('LAZYMIND_PPT_EXPORT_URL') or os.environ.get('PPT_EXPORT_URL')
            or 'http://ppt-export:8099'
        ).rstrip('/')
        url = f'{export_base}/export'
        export_body: Dict[str, Any] = {'deck_dir': str(deck_dir), 'table_overflow': req.table_overflow}
        if not req.embed_fonts:
            export_body['embed_fonts'] = False
        request = urllib.request.Request(
            url, data=json.dumps(export_body).encode('utf-8'),
            headers={'Content-Type': 'application/json'}, method='POST',
        )
        try:
            with urllib.request.urlopen(request, timeout=1200) as response:
                raw = response.read().decode('utf-8', errors='replace')
        except urllib.error.HTTPError as exc:
            detail = exc.read().decode('utf-8', errors='replace') if exc.fp else str(exc)
            logger.error('PPTX export failed: job=%s pages=%d upstream_status=%s', job_id, len(pages), exc.code)
            shutil.rmtree(deck_dir, ignore_errors=True)
            raise HTTPException(
                status_code=422 if 'PPTX_READABILITY:' in detail else 502,
                detail=f'ppt-export failed: {detail[:1500]}',
            ) from exc
        except Exception as exc:
            shutil.rmtree(deck_dir, ignore_errors=True)
            raise HTTPException(status_code=503, detail=f'ppt-export unreachable at {url}: {exc}') from exc

    try:
        payload = json.loads(raw) if raw else {}
    except json.JSONDecodeError:
        payload = {}
    ok = isinstance(payload, dict) and (payload.get('status') == 'ok' or payload.get('success') is True)
    if ok and not req.embed_fonts and payload.get('fontEmbeddingEnabled') is not False:
        shutil.rmtree(deck_dir, ignore_errors=True)
        raise HTTPException(
            status_code=502, detail='The installed PPTX exporter does not support exporting without embedded fonts.',
        )
    pptx_path = deck_dir / f'{job_id}.pptx'
    if not pptx_path.exists():
        candidates = list(deck_dir.glob('*.pptx'))
        pptx_path = candidates[0] if candidates else pptx_path
    if not ok or not pptx_path.exists():
        detail = (
            str(payload.get('error') or payload.get('detail') or payload.get('reason') or '')
            if isinstance(payload, dict)
            else ''
        )
        logger.error('PPTX export produced no file: job=%s pages=%d exporter_ok=%s error=%s',
                     job_id, len(pages), ok, export_error_for_log(detail))
        shutil.rmtree(deck_dir, ignore_errors=True)
        raise HTTPException(
            status_code=422 if 'PPTX_READABILITY:' in detail else 502,
            detail=detail or 'PPTX not produced',
        )

    filename = Path((req.filename or f'{job_id}.pptx').strip()).name
    if not filename.lower().endswith('.pptx'):
        filename += '.pptx'
    try:
        response = await _final_pptx_response(pptx_path, filename)
        response.headers.update({
            'X-Pptx-Readability-Choice': 'available' if payload.get('readabilityChoiceAvailable') else 'none',
            'X-Pptx-Continuation-Pages': str(payload.get('continuationPages', 0)),
        })
        return response
    finally:
        shutil.rmtree(deck_dir, ignore_errors=True)


class WorkflowOptimizeRequest(BaseModel):
    timeout_seconds: float = Field(default=295, gt=0, le=300, allow_inf_nan=False)
    assessment_only: bool = False
    evaluation_wait_supported: bool = False
    reuse: List[Dict[str, Any]] = Field(default_factory=list, max_length=8)
    mechanism_version: int = 0
    experiments: List[Dict[str, Any]] = Field(default_factory=list)
    execution: Optional[Dict[str, Any]] = None
    references: List[Dict[str, Any]] = Field(default_factory=list)
    requirements: List[Dict[str, str]] = Field(default_factory=list)
    comparison: Optional[Dict[str, Any]] = None
    criteria: List[Dict[str, str]] = Field(default_factory=list)
    workflow_mode: str = 'dynamic'
    runtime: str = ''
    session_id: str
    step_id: str
    result: str
    intent: str
    workflow_yaml: str
    state_yaml: str
    artifacts: str
    history: List[str] = Field(default_factory=list)
    llm_config: Optional[Dict[str, Any]] = None


@router.post('/api/workflow/optimize', summary='Evaluate a conversation workflow amendment')
async def workflow_optimize(req: WorkflowOptimizeRequest):
    import asyncio
    from lazyllm.module.llms.onlinemodule.base.model_outcome import ModelCallError
    from lazymind.chat.workflow.adaptive_optimizer import optimize_workflow
    from lazymind.chat.workflow.adaptive_evidence import AdaptiveEvidenceUnavailable
    from lazymind.vision_model import VisionModelUnavailable
    from lazyllm.module.llms.onlinemodule.base.model_request import _ModelCallDeadlineExceeded
    from lazymind.chat.workflow.evaluation_budget import evaluation_budget, EvaluationTimeout, remaining_seconds

    def evaluate():
        with evaluation_budget(req.timeout_seconds):
            result = optimize_workflow(req.model_dump(exclude={'timeout_seconds'}))
            remaining_seconds(1)
            return result

    try:
        return await asyncio.to_thread(evaluate)
    except (EvaluationTimeout, _ModelCallDeadlineExceeded) as exc:
        raise HTTPException(status_code=504, detail={
            'code': 'WORKFLOW_OPTIMIZER_TIMEOUT',
            'message': 'Workflow evaluation exhausted its evidence/model budget',
        }) from exc
    except (AdaptiveEvidenceUnavailable, VisionModelUnavailable) as exc:
        logger.warning('Workflow evidence could not be inspected for %s: %s', req.session_id, exc)
        raise HTTPException(status_code=422, detail={
            'code': 'WORKFLOW_OPTIMIZER_EVIDENCE_UNAVAILABLE',
            'message': str(exc),
        }) from exc
    except ModelCallError as exc:
        failure = exc.terminal.failure
        logger.warning('Workflow model failed for %s: %s', req.session_id,
                       failure.public_dict() if failure else 'unclassified')
        raise HTTPException(status_code=503, detail={
            'code': 'WORKFLOW_OPTIMIZER_MODEL_FAILED',
            'failure': failure.public_dict() if failure else {},
        }) from exc
    except ValidationError as exc:
        failures = [{'path': error['loc'], 'type': error['type'], 'message': error['msg']}
                    for error in exc.errors(include_input=False, include_context=False, include_url=False)]
        logger.warning('Workflow optimization returned invalid output for %s: %s', req.session_id, failures)
        raise HTTPException(status_code=422, detail={
            'code': 'WORKFLOW_OPTIMIZER_INVALID_OUTPUT',
            'message': 'Optimizer output did not satisfy the workflow schema',
        }) from exc
    except Exception as exc:
        logger.exception('Workflow optimization failed for %s', req.session_id)
        raise HTTPException(status_code=503, detail='Workflow optimization failed') from exc
