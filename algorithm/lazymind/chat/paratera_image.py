"""Paratera serves WanX through an asynchronous API, not OpenAI Images."""
from __future__ import annotations

import re
import time

import requests

BASE_URL = 'https://llmapi.paratera.com/v1'
ENDPOINT = 'p003/text2image'


def supports_wanx(base_url: str, model: str) -> bool:
    return (base_url.rstrip('/') == BASE_URL
            and model in {'WanX2.1-T2I-Turbo', 'WanX2.1-T2I-Plus'})


def wanx_payload(model: str, prompt: str, size: str, count: int) -> dict:
    return {'model': model, 'input': {'prompt': prompt},
            'parameters': {'size': size.replace('x', '*'), 'n': count}}


def _output(payload: dict) -> dict:
    output = payload.get('output') if isinstance(payload, dict) else None
    return output if isinstance(output, dict) else {}


def wanx_task_id(payload: dict) -> str | None:
    output = _output(payload)
    if output.get('task_status') not in ('PENDING', 'RUNNING', 'SUCCEEDED'):
        return None
    task_id = output.get('task_id')
    return task_id if isinstance(task_id, str) and re.fullmatch(r'[\w-]+', task_id) else None


def generate_wanx(api_key: str, payload: dict) -> list[str]:
    headers = {'Authorization': f'Bearer {api_key}'}
    response = requests.post(f'{BASE_URL}/{ENDPOINT}', headers=headers, json=payload,
                             timeout=30, allow_redirects=False)
    response.raise_for_status()
    task_id = wanx_task_id(response.json())
    if not task_id:
        raise RuntimeError('WanX did not return a valid generation task.')
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        time.sleep(3)
        response = requests.get(f'{BASE_URL}/p003/tasks/{task_id}', headers=headers,
                                timeout=30, allow_redirects=False)
        response.raise_for_status()
        output = _output(response.json())
        status = output.get('task_status')
        if status in ('PENDING', 'RUNNING'):
            continue
        if status != 'SUCCEEDED':
            reason = output.get('code') or status or 'invalid task response'
            raise RuntimeError(f'WanX generation failed: {reason}')
        results = output.get('results')
        if not isinstance(results, list) or not results:
            raise RuntimeError('WanX returned no images.')
        urls = [row.get('url') if isinstance(row, dict) else None for row in results]
        if not all(isinstance(url, str) and url.startswith('https://') for url in urls):
            raise RuntimeError('WanX returned no usable image URL.')
        return urls
    raise TimeoutError('WanX generation timed out after 180 seconds.')
