from __future__ import annotations

from typing import Any, Dict

import lazyllm
import requests

from lazymind.config import config as _cfg


class CoreAPIError(RuntimeError):
    """Core request failure that preserves transport metadata for tool recovery."""

    def __init__(self, method: str, url: str, status_code: int, message: Any):
        super().__init__(method, url, status_code, message)
        self.method = method
        self.url = url
        self.status_code = status_code
        self.message = message
        self.details = {
            'method': method,
            'url': url,
            'status_code': status_code,
        }

    def __str__(self) -> str:
        return f'{self.method} {self.url} failed with HTTP {self.status_code}: {self.message}'


def _raise_core_api_error(method: str, url: str, status_code: int, body: Any) -> None:
    message = (
        body.get('msg') or body.get('message') or body.get('text') or body
        if isinstance(body, dict)
        else body
    )
    raise CoreAPIError(method, url, status_code, message)


def _current_user_headers() -> Dict[str, str]:
    agentic_config = lazyllm.globals.get('agentic_config') or {}
    user_id = str(agentic_config.get('user_id') or '').strip()
    headers: Dict[str, str] = {}
    if user_id:
        headers['X-User-Id'] = user_id
    internal_token = str(_cfg['core_internal_token'] or '').strip()
    if internal_token:
        headers['X-LazyMind-Internal-Token'] = internal_token
    return headers


def _write_core_api(
    method: str,
    path: str,
    payload: Dict[str, Any],
    *, user_id: str | None = None,
) -> Dict[str, Any]:
    base_url = str(_cfg['core_api_url'] or '').strip().rstrip('/')
    if not base_url:
        raise RuntimeError("'core_api_url' is required in config.")

    url = f"{base_url}/{path.lstrip('/')}"
    timeout = int(_cfg['core_api_timeout'])
    with requests.sessions.Session() as session:
        session.trust_env = False
        headers = _current_user_headers()
        if user_id is not None:
            headers['X-User-Id'] = user_id
        response = getattr(session, method.lower())(url, json=payload, headers=headers, timeout=timeout)

    try:
        body = response.json()
    except ValueError:
        body = {'text': response.text}

    if not response.ok:
        _raise_core_api_error(method, url, response.status_code, body)

    if isinstance(body, dict) and body.get('code') not in (None, 0):
        msg = body.get('msg') or body.get('message') or body
        raise RuntimeError(f'{method} {url} failed: {msg}')

    return {
        'persisted': 'core_api',
        'url': url,
        'response': body,
    }


def post_core_api(
    path: str,
    payload: Dict[str, Any],
    *, user_id: str | None = None,
) -> Dict[str, Any]:
    return _write_core_api('POST', path, payload, user_id=user_id)


def patch_core_api(
    path: str,
    payload: Dict[str, Any],
    *, user_id: str | None = None,
) -> Dict[str, Any]:
    return _write_core_api('PATCH', path, payload, user_id=user_id)


def get_core_api(path: str, params: Dict[str, Any] | None = None, *, user_id: str | None = None) -> Dict[str, Any]:
    base_url = str(_cfg['core_api_url'] or '').strip().rstrip('/')
    if not base_url:
        raise RuntimeError("'core_api_url' is required in config.")

    url = f"{base_url}/{path.lstrip('/')}"
    timeout = int(_cfg['core_api_timeout'])
    with requests.sessions.Session() as session:
        session.trust_env = False
        headers = _current_user_headers()
        if user_id is not None:
            headers['X-User-Id'] = user_id
        response = session.get(url, params=params, headers=headers, timeout=timeout)

    try:
        body = response.json()
    except ValueError:
        body = {'text': response.text}

    if not response.ok:
        _raise_core_api_error('GET', url, response.status_code, body)

    if isinstance(body, dict) and 'data' in body:
        return body.get('data') or {}
    return body if isinstance(body, dict) else {}


def download_document_file(dataset: str, document: str, destination, *, user_id: str, max_bytes: int) -> None:
    """Stream a document through Core's dataset ACL to a caller-owned temporary file."""
    from urllib.parse import quote

    base = str(_cfg['core_api_url'] or '').rstrip('/')
    url = f'{base}/datasets/{quote(dataset, safe="")}/documents/{quote(document, safe="")}:download'
    headers = {**_current_user_headers(), 'X-User-Id': user_id}
    with requests.Session() as session:
        session.trust_env = False
        with session.get(url, headers=headers, timeout=int(_cfg['core_api_timeout']),
                         stream=True, allow_redirects=False) as response:
            if response.status_code != 200:
                _raise_core_api_error('GET', url, response.status_code, 'Document download failed.')
            total = 0
            for chunk in response.iter_content(64 * 1024):
                total += len(chunk)
                if total > max_bytes:
                    raise ValueError('Document exceeds the visual reading size limit.')
                destination.write(chunk)
