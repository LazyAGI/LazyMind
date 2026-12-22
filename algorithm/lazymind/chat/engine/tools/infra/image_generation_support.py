from __future__ import annotations

import os
import re
import shutil
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional

import lazyllm
import requests
from lazyllm import AutoModel
from lazyllm.components.formatter import decode_query_with_filepaths, encode_query_with_filepaths
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.paratera_image import generate_wanx, supports_wanx, wanx_payload
from lazymind.model_config import get_model_role_runtime_identity
from lazymind.chat.engine.tools.host_file_resolution import stage_input_file

from lazymind.chat.service.utils import register_image_url, resolve_local_image_path
from lazymind.chat.service.utils.static_file_url import (
    _upload_root,
    basename_from_path,
    static_file_url_from_any,
)

_DEFAULT_IMAGE_SIZE = '1024x1024'
_DEFAULT_BATCH_SIZE = 1
_IMAGE_SUFFIXES = ('.png', '.jpg', '.jpeg', '.webp', '.gif', '.bmp')
_UPLOAD_SUBDIR = 'ai_generated'
_REMOTE_IMAGE_UA = 'Mozilla/5.0 (compatible; LazyMind/1.0; image-download)'


def _image_url_registry() -> dict[str, Any]:
    agentic_config = lazyllm.globals.get('agentic_config') or {}
    citation_state = agentic_config.get('citation_state')
    if isinstance(citation_state, dict):
        return citation_state
    return {}


def resolve_tool_image_path(path_or_ref: str) -> str:
    raw = str(path_or_ref or '').strip()
    if not raw:
        return ''
    if os.path.isabs(raw) and not raw.startswith(('/static-files/', '/var/lib/lazymind/uploads/')):
        return os.path.realpath(raw)
    registry = _image_url_registry().get('_image_url_registry') or {}
    mapped = registry.get(raw)
    if mapped:
        return resolve_local_image_path(str(mapped)) or resolve_local_image_path(raw)
    return resolve_local_image_path(raw)


def _agentic_priority() -> int:
    agentic_config = lazyllm.globals.get('agentic_config') or {}
    return int(agentic_config.get('priority', 0) or 0)


def _parse_generated_files(result: Any) -> List[str]:
    decoded = decode_query_with_filepaths(result)
    if not isinstance(decoded, dict):
        return []
    files = decoded.get('files') or []
    return [str(item).strip() for item in files if str(item or '').strip()]


def _relocate_generated_image_to_upload(source_path: str) -> str:
    dest_dir = Path(_upload_root()).resolve() / _UPLOAD_SUBDIR
    dest_dir.mkdir(parents=True, exist_ok=True)
    src = Path(source_path)
    suffix = src.suffix if src.suffix.lower() in _IMAGE_SUFFIXES else '.png'
    dest = dest_dir / f'{uuid.uuid4().hex}{suffix}'
    shutil.move(str(src), str(dest))
    return str(dest)


def _relocate_generated_images(paths: List[str]) -> List[str]:
    return [_relocate_generated_image_to_upload(path) for path in paths]


def _build_image_payload(local_path: str, *, label: str) -> Dict[str, str]:
    signed = static_file_url_from_any(local_path)
    payload = {'local_path': local_path}
    if signed:
        payload['image_url'] = signed
        file_label = label or basename_from_path(signed) or 'generated image'
        payload['image_markdown'] = f'![{file_label}]({signed})'
    return payload


def _register_generated_image_paths(local_paths: List[str]) -> None:
    citation_state = _image_url_registry()
    if not isinstance(citation_state, dict):
        return
    for path in local_paths:
        register_image_url(citation_state, path)


def _download_remote_image_to_upload(url: str, *, allow_redirects: bool = True) -> str:
    """Download an external image into uploads so image_editor can read it locally.

    Wikimedia and some CDNs return 403 to bare server requests without User-Agent.
    Browsers and validate_image_ref succeed; lazyllm URL fetch does not unless we
    materialize the file first.
    """
    raw = str(url or '').strip()
    if not raw.startswith(('http://', 'https://')):
        raise ToolExecutionError(f'Not a remote image URL: {raw!r}')
    headers = {'User-Agent': _REMOTE_IMAGE_UA}
    resp = requests.get(
        raw,
        headers=headers,
        timeout=60,
        allow_redirects=allow_redirects,
        stream=True,
    )
    resp.raise_for_status()
    content_type = str(resp.headers.get('Content-Type') or '').lower()
    if content_type and not content_type.startswith('image/'):
        raise ToolExecutionError(
            f'Remote URL is not an image: content-type={content_type}.'
        )
    dest_dir = Path(_upload_root()).resolve() / _UPLOAD_SUBDIR
    dest_dir.mkdir(parents=True, exist_ok=True)
    suffix = '.jpg'
    if 'png' in content_type:
        suffix = '.png'
    elif 'webp' in content_type:
        suffix = '.webp'
    elif 'gif' in content_type:
        suffix = '.gif'
    dest = dest_dir / f'{uuid.uuid4().hex}{suffix}'
    with open(dest, 'wb') as fh:
        for chunk in resp.iter_content(1024 * 64):
            if chunk:
                fh.write(chunk)
    return str(dest.resolve())


def _resolve_source_image_paths(urls: List[str]) -> List[str]:
    candidates = [str(item).strip() for item in urls if str(item or '').strip()]
    if not candidates:
        raise ToolExecutionError(
            'At least one source image URL is required for image editing.'
        )

    resolved: List[str] = []
    seen: set[str] = set()
    for raw in candidates:
        local_path = resolve_tool_image_path(raw)
        if not local_path:
            continue
        if local_path.startswith(('http://', 'https://')):
            local_path = _download_remote_image_to_upload(local_path)
        if local_path and local_path not in seen:
            seen.add(local_path)
            resolved.append(stage_input_file(local_path))
    if not resolved:
        raise ToolExecutionError(
            'No valid source image files could be resolved.'
        )
    return resolved


def _wanx_generator(config: dict):
    from .web_search_support import validate_public_http_url

    def generate(prompt: str, *, image_size: str, batch_size: int, **kwargs) -> str:
        payload = wanx_payload(config['model'], prompt, image_size, batch_size)
        urls = generate_wanx(config['api_key'], payload)
        try:
            paths = [_download_remote_image_to_upload(validate_public_http_url(url), allow_redirects=False)
                     for url in urls]
        except requests.RequestException:
            # Signed download URLs must not surface in tool errors.
            raise ToolExecutionError('Failed to download the generated WanX image.') from None
        return encode_query_with_filepaths(None, paths)

    return generate


def run_image_model(
    role: str,
    prompt: str,
    *,
    files: Optional[List[str]] = None,
    image_size: str = _DEFAULT_IMAGE_SIZE,
    batch_size: int = _DEFAULT_BATCH_SIZE,
) -> Dict[str, Any]:
    identity = get_model_role_runtime_identity(role)
    if role == 'image_generator' and identity['source'] == 'openai':
        name = identity['model']
        if name in {'gpt-image-2.5-flare', 'gpt-image-2.5-sunburst'} and image_size != 'auto':
            dimensions = re.fullmatch(r'([0-9]+)x([0-9]+)', str(image_size))
            width, height = map(int, dimensions.groups()) if dimensions else (0, 0)
            if (not width or not height or width % 16 or height % 16 or max(width, height) > 3840
                    or max(width, height) > 3 * min(width, height)
                    or not 655360 <= width * height <= 8294400):
                return _image_failure(
                    f'{name}: invalid size={image_size}. Width and height must be multiples of 16, '
                    'at most 3840, aspect ratio at most 3:1, and total pixels 655360–8294400. '
                    'Use 1024x1024 for a square image; resize the generated image separately if needed.',
                    retryable=False, param='size',
                )
    try:
        config = (lazyllm.globals.get('lazymind_request_model_config') or {}).get(role) or {}
        if (role == 'image_generator' and not files and identity['source'] == 'openai'
                and isinstance(config, dict) and config.get('api_key')
                and config.get('model') == identity['model']
                and supports_wanx(config.get('base_url') or '', identity['model'])):
            model = _wanx_generator(config)
        else:
            model = AutoModel(model=role)
        return run_image_model_instance(
            model, prompt, files=files, image_size=image_size, batch_size=batch_size,
        )
    except Exception as exc:
        # ModuleBase wraps supplier exceptions; the HTTP response remains on the
        # original exception. Preserve its diagnosis instead of the generic wrapper.
        cause, seen = exc, set()
        while cause is not None and id(cause) not in seen:
            seen.add(id(cause))
            if isinstance(cause, requests.HTTPError) and cause.response is not None:
                response = cause.response
                try:
                    payload = response.json()
                except ValueError:
                    payload = {}
                error = payload.get('error', payload) if isinstance(payload, dict) else None
                fields = [error] if isinstance(error, str) else []
                if isinstance(error, dict):
                    fields = [f'{key}={error[key]}' for key in ('code', 'type', 'param', 'message', 'msg', 'detail')
                              if isinstance(error.get(key), (str, int)) and error[key] != '']
                detail = '; '.join(fields)
                if not detail:
                    detail = (f'{response.reason or "Request rejected"}; provider returned no error details '
                              f'(model={identity["model"]}, size={image_size})')
                elif prompt.strip():
                    detail = detail.replace(prompt.strip(), '[prompt]')
                # A provider can echo a credential in an error message.
                if response.request is not None:
                    for key, value in response.request.headers.items():
                        if key.lower() in {'authorization', 'x-api-key', 'api-key'} and value:
                            detail = detail.replace(value, '[redacted]')
                            detail = detail.replace(value.removeprefix('Bearer '), '[redacted]')
                detail = re.sub(r'\bsk-[A-Za-z0-9_-]+', '[redacted]', detail)
                param = error.get('param') if isinstance(error, dict) else None
                return _image_failure(
                    f'{role} failed (HTTP {response.status_code}): {detail[:2000]}',
                    retryable=not (400 <= response.status_code < 500 and response.status_code not in {408, 409, 429}),
                    http_status=response.status_code, param=param if param in ('size', 'image_size') else None,
                )
            cause = cause.__cause__ or cause.__context__
        raise


def _image_failure(message: str, *, retryable: bool, **metadata: Any) -> Dict[str, Any]:
    return {'ok': False, 'value': message, 'retryable': retryable, **metadata}


def run_image_model_instance(
    model: Any,
    prompt: str,
    *,
    files: Optional[List[str]] = None,
    image_size: str = _DEFAULT_IMAGE_SIZE,
    batch_size: int = _DEFAULT_BATCH_SIZE,
    metadata: Optional[Dict[str, Any]] = None,
    model_call_options: Optional[Dict[str, Any]] = None,
) -> Dict[str, Any]:
    """Run a concrete image model and normalize its output for LazyMind."""
    text = str(prompt or '').strip()
    if not text:
        raise ToolExecutionError('prompt is required')

    size = str(image_size or _DEFAULT_IMAGE_SIZE).strip() or _DEFAULT_IMAGE_SIZE
    if not isinstance(batch_size, int) or isinstance(batch_size, bool) or batch_size < 1:
        raise ToolExecutionError('batch_size must be a positive integer')
    count = batch_size

    call_kwargs: Dict[str, Any] = {
        'image_size': size,
        'batch_size': count,
        'priority': _agentic_priority(),
    }
    if files:
        call_kwargs['files'] = files
    if model_call_options:
        call_kwargs.update(model_call_options)

    raw = model(text, stream_output=False, **call_kwargs)
    temp_paths = _parse_generated_files(raw)
    if not temp_paths:
        raise ToolExecutionError(
            'Model returned no generated image files.'
        )
    paths = _relocate_generated_images(temp_paths)
    _register_generated_image_paths(paths)
    images = [_build_image_payload(path, label=basename_from_path(path)) for path in paths]
    primary = images[0]
    payload = {
        'prompt': text,
        'image_size': size,
        'batch_size': count,
        'images': images,
        **primary,
    }
    if metadata:
        payload.update(metadata)
    return payload
