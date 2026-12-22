"""Paratera serves WanX through an asynchronous API, not OpenAI Images."""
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


def generate_wanx(api_key: str, payload: dict) -> list[str]:
    headers = {'Authorization': f'Bearer {api_key}'}
    response = requests.post(f'{BASE_URL}/{ENDPOINT}', headers=headers, json=payload,
                             timeout=30, allow_redirects=False)
    response.raise_for_status()
    output = response.json().get('output') or {}
    task_id = output.get('task_id')
    if not isinstance(task_id, str) or not re.fullmatch(r'[\w-]+', task_id):
        raise RuntimeError('WanX did not return a task ID.')
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        time.sleep(3)
        response = requests.get(f'{BASE_URL}/p003/tasks/{task_id}', headers=headers,
                                timeout=30, allow_redirects=False)
        response.raise_for_status()
        output = response.json().get('output') or {}
        status = output.get('task_status')
        if status in ('PENDING', 'RUNNING'):
            continue
        if status != 'SUCCEEDED':
            raise RuntimeError(f'WanX generation failed: {output.get("code") or status}')
        urls = [item.get('url') for item in output.get('results') or []]
        if not urls or not all(isinstance(url, str) and url.startswith('https://') for url in urls):
            raise RuntimeError('WanX returned no usable image URL.')
        return urls
    raise TimeoutError('WanX generation timed out after 180 seconds.')
