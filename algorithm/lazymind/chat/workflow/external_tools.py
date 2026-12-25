"""Pinned-package selection of audited external Workflow tool adapters.

Package Python is never executed here. Declaring a tool does not authorize code
execution: a matching server adapter and an exact supported binding are required.
"""
from __future__ import annotations

import base64
import hashlib
import inspect
from pathlib import PurePosixPath
from typing import Any, get_type_hints

from pydantic import BaseModel, ConfigDict, Field, ValidationError, create_model
import yaml

from . import external_pdf_tools, external_ppt_tools, external_ppt_review, smoke_tools
from . import paper_tools as paper_adapter
from . import external_image_tools as image_adapter
from .paper_tools import PAPER_BINDING
from .external_ppt_tools import ExternalToolError
from .external_tool_context import external_package_scope


PPT_BINDING = '''"""Audited external PPT primitives; this binding is not an agent executor."""
from lazymind.chat.workflow.external_ppt_tools import (
    ppt_export_html,
    ppt_inspect_pptx,
    ppt_render_html,
)
'''
_REGISTRY = {
    name: ('scripts/external_tools.py', PPT_BINDING, getattr(external_ppt_tools, name))
    for name in ('ppt_export_html', 'ppt_inspect_pptx', 'ppt_render_html')
}
PPT_REVIEW_BINDING = '''"""Final PPTX review; the external host owns model responses."""
from lazymind.chat.workflow.external_ppt_review import ppt_review_pptx

__all__ = ['ppt_review_pptx']
'''
_REGISTRY['ppt_review_pptx'] = ('scripts/external_ppt_review_tools.py', PPT_REVIEW_BINDING,
                                external_ppt_review.ppt_review_pptx)
PDF_BINDING = '''"""Audited model-free PDF operations; source bytes come from pinned inputs."""
from lazymind.chat.workflow.external_pdf_tools import pdf_extract_images, pdf_read_text
'''
GENERATION_BINDING = '''"""Shared native PPT preparation; the external host supplies model responses."""
from lazymind.chat.workflow.external_ppt_tools import ppt_compute_timing, ppt_order_papers, ppt_prepare_page
'''
_REGISTRY.update({
    name: ('scripts/external_pdf_tools.py', PDF_BINDING, getattr(external_pdf_tools, name))
    for name in ('pdf_read_text', 'pdf_extract_images')
})
_REGISTRY.update({
    name: ('scripts/external_generation_tools.py', GENERATION_BINDING, getattr(external_ppt_tools, name))
    for name in ('ppt_prepare_page', 'ppt_compute_timing', 'ppt_order_papers')
})

NATIVE_TEXT_BINDING = '''"""Editable native text decks for external PPT workflow execution."""
from lazymind.chat.workflow.external_ppt_tools import ppt_build_native_text
'''
_REGISTRY['ppt_build_native_text'] = (
    'scripts/external_native_tools.py', NATIVE_TEXT_BINDING, external_ppt_tools.ppt_build_native_text,
)

MAX_PACKAGE_BYTES = 64 * 1024 * 1024

_REGISTRY.update({
    name: ('scripts/external_image_tools.py', image_adapter.IMAGE_BINDING, getattr(image_adapter, name))
    for name in image_adapter.TOOL_STEPS
})
_REGISTRY['meme_add_caption'] = (
    'scripts/caption_tools.py',
    'from lazymind.chat.engine.tools.infra.image_workflow_support import meme_add_caption  # noqa: F401\n',
    image_adapter.meme_add_caption,
)

SMOKE_BINDING = '''"""Shared deterministic tools for the Workflow smoke test."""
from lazymind.chat.workflow.smoke_tools import smoke_generate, smoke_update, smoke_verify
'''
_REGISTRY.update({
    'smoke_generate': ('scripts/tools.py', SMOKE_BINDING, smoke_tools.portable_smoke_generate),
    'smoke_update': ('scripts/tools.py', SMOKE_BINDING, smoke_tools.portable_smoke_update),
    'smoke_verify': ('scripts/tools.py', SMOKE_BINDING, smoke_tools.smoke_verify),
})


class ExternalToolRequest(BaseModel):
    model_config = ConfigDict(extra='forbid')

    workflow_id: str = Field(min_length=1)
    revision_id: str = Field(min_length=1)
    tree_hash: str = Field(pattern=r'^[0-9a-f]{64}$')
    step_id: str = Field(min_length=1)
    package: dict[str, Any]


class ExternalToolCallRequest(ExternalToolRequest):
    tool_name: str = Field(min_length=1)
    arguments: dict[str, Any] = Field(default_factory=dict)
    trusted_context: dict[str, Any] | None = None


def package_tree_hash(files: dict[str, bytes]) -> str:
    digest = hashlib.sha256()
    for name in sorted(files):
        digest.update(name.encode() + b'\0' + hashlib.sha256(files[name]).hexdigest().encode() + b'\n')
    return digest.hexdigest()


def _decode_package(request: ExternalToolRequest) -> dict[str, bytes]:
    encoded = request.package.get('files')
    if not isinstance(encoded, dict) or not encoded or len(encoded) > 10000:
        raise ExternalToolError('INVALID_PACKAGE', 'A complete pinned package is required.')
    if request.package.get('tree_hash', request.tree_hash) != request.tree_hash:
        raise ExternalToolError('INVALID_PACKAGE', 'Package revision identity does not match.')
    files, size = {}, 0
    for name, content in encoded.items():
        if (not isinstance(name, str) or not name or '\\' in name or '\0' in name
                or PurePosixPath(name).is_absolute() or '..' in PurePosixPath(name).parts
                or str(PurePosixPath(name)) != name):
            raise ExternalToolError('INVALID_PACKAGE', 'Unsafe package path.')
        if content is not None and (not isinstance(content, str) or len(content) > MAX_PACKAGE_BYTES * 4 // 3 + 4):
            raise ExternalToolError('INVALID_PACKAGE', 'Package file exceeds the transfer limit.')
        try:
            raw = b'' if content is None else base64.b64decode(content, validate=True)
        except ValueError as exc:
            raise ExternalToolError('INVALID_PACKAGE', 'Invalid package file encoding.') from exc
        size += len(raw)
        if size > MAX_PACKAGE_BYTES:
            raise ExternalToolError('INVALID_PACKAGE', 'Package exceeds the 64 MiB limit.')
        files[name] = raw
    if package_tree_hash(files) != request.tree_hash:
        raise ExternalToolError('INVALID_PACKAGE', 'Package content does not match the pinned tree hash.')
    return files


def _selected(request: ExternalToolRequest, *, listing: bool = False, files=None) -> dict[str, Any]:
    files = _decode_package(request) if files is None else files
    try:
        workflow = yaml.safe_load(files['workflow.yaml'])
        runtime = workflow['runtime']
        if 'external_execution' in runtime:
            raise ValueError('unsupported execution policy')
        execution = runtime['execution']
        if str(execution['version']) != '1':
            raise ValueError('unsupported version')
        step = execution['steps'][request.step_id]
        tools = step.get('tools') or []
        declarations = workflow.get('tool_scripts') or []
    except (AttributeError, KeyError, TypeError, ValueError, yaml.YAMLError) as exc:
        raise ExternalToolError('INVALID_PACKAGE', 'The pinned step has no supported execution tool contract.') from exc
    if not isinstance(tools, list) or not isinstance(declarations, list):
        raise ExternalToolError('INVALID_PACKAGE', 'Tool declarations must be lists.')
    owners: dict[str, str] = {}
    for declaration in declarations:
        if not isinstance(declaration, dict):
            raise ExternalToolError('INVALID_PACKAGE', 'Invalid package tool declaration.')
        functions = declaration.get('functions') or []
        if not isinstance(functions, list) or any(not isinstance(name, str) for name in functions):
            raise ExternalToolError('INVALID_PACKAGE', 'Package functions must be explicit names.')
        for name in functions:
            if name in owners:
                raise ExternalToolError('INVALID_PACKAGE', 'Duplicate package tool declaration.')
            owners[name] = declaration.get('path')
    selected = {}
    for tool in tools:
        if not isinstance(tool, dict) or tool.get('source') != 'package':
            # Global capabilities have a separate authenticated service adapter.
            continue
        name = tool.get('name')
        if not isinstance(name, str):
            raise ExternalToolError('INVALID_PACKAGE', 'Invalid external tool name.')
        entry = _REGISTRY.get(name)
        is_paper = name in paper_adapter.TOOL_NAMES
        if is_paper:
            paper_adapter.validate_step(request.step_id, step)
            entry = ('scripts/agent_tools.py', PAPER_BINDING, None)
        if entry is None:
            if listing or name != getattr(request, 'tool_name', None):
                # Core serves its separately audited data adapters from the same
                # pinned declaration. They must not hide Python's own catalog.
                continue
            raise ExternalToolError('TOOL_ADAPTER_UNAVAILABLE',
                                    f'Package tool {name!r} needs an explicit LazyMind service adapter.')
        path, binding, function = entry
        valid_binding = files.get(path) == binding.encode()
        if is_paper and name != 'paper_save_section':
            valid_binding = valid_binding or files.get(path) == paper_adapter.PREVIOUS_PAPER_BINDING.encode()
        if is_paper and name not in {'paper_import_sources', 'paper_save_section'}:
            valid_binding = valid_binding or files.get(path) == paper_adapter.LEGACY_PAPER_BINDING.encode()
        if owners.get(name) != path or not valid_binding:
            raise ExternalToolError('TOOL_NOT_ALLOWED', 'The package tool binding is not an audited service adapter.')
        if is_paper and not listing and name != getattr(request, 'tool_name', None):
            continue
        selected[name] = paper_adapter.load(name) if is_paper else function
    return selected


def _arguments_model(function):
    hints = get_type_hints(function, include_extras=True)
    fields = {}
    for name, parameter in inspect.signature(function).parameters.items():
        default = ... if parameter.default is inspect.Parameter.empty else parameter.default
        fields[name] = (hints.get(name, Any), default)
    return create_model(f'{function.__name__}_Arguments', __config__=ConfigDict(extra='forbid', strict=True), **fields)


def list_external_tools(request: ExternalToolRequest) -> dict[str, Any]:
    return {'tools': [
        {'name': name, 'description': inspect.getdoc(function) or name, 'available': True,
         'input_schema': _arguments_model(function).model_json_schema()}
        for name, function in _selected(request, listing=True).items()
    ]}


def call_external_tool(request: ExternalToolCallRequest) -> dict[str, Any]:
    files = _decode_package(request)
    function = _selected(request, files=files).get(request.tool_name)
    if function is None:
        raise ExternalToolError('TOOL_NOT_ALLOWED', 'This tool is not available to the pinned external step.')
    raw_arguments = dict(request.arguments)
    try:
        arguments = _arguments_model(function).model_validate(raw_arguments).model_dump()
    except ValidationError as exc:
        # Report field locations without echoing source text, credentials or the input object.
        issues = exc.errors(include_url=False, include_context=False, include_input=False)[:5]
        detail = '; '.join('.'.join(str(part) for part in item['loc']) + ': ' + item['msg'][:160]
                           for item in issues)
        raise ExternalToolError('INVALID_ARGUMENT', 'Arguments do not match the declared tool schema: '
                                + detail + '. Correct these fields and call again.', public=True) from exc
    if request.tool_name in paper_adapter.TOOL_NAMES:
        return paper_adapter.call(request, function, arguments)
    if request.tool_name in image_adapter.TOOL_STEPS:
        return image_adapter.call(request, function, arguments)
    with external_package_scope(files):
        try:
            return {'result': function(**arguments)}
        except smoke_tools.SmokeValidationError as exc:
            raise ExternalToolError('INVALID_ARGUMENT', str(exc), public=True) from exc
