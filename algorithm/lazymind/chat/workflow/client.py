"""LazyMind import compatibility for the public Host-neutral Workflow SDK."""

import asyncio
import base64
import logging
from typing import Any, Dict

import httpx

from lazymind.workflow_sdk import (
    AdvanceRequest,
    StepCommand,
    WorkflowClient,
    WorkflowClientError,
    WorkflowResponse,
)


class RemoteExecutorClient:
    """Async fenced transport used only by the out-of-process Host worker."""

    def __init__(self, base_url: str, executor_id: str, host: str, token: str = ''):
        self.base_url, self.executor_id, self.host, self.token = (
            base_url.rstrip('/'), executor_id, host, token)

    def headers(self, lease: str = '') -> Dict[str, str]:
        headers = {'Workflow-Contract-Version': 'workflow.v1',
                   'X-Workflow-Executor-Id': self.executor_id,
                   'X-Workflow-Host': self.host}
        if self.token:
            headers['Authorization'] = f'Bearer {self.token}'
        if lease:
            headers['X-Workflow-Lease-Token'] = lease
        return headers

    @staticmethod
    def data(response: httpx.Response) -> Dict[str, Any]:
        try:
            response.raise_for_status()
        except httpx.HTTPStatusError as exc:
            # Preserve Core's structured cause in the persisted attempt error.
            # A bare HTTP status hides deterministic input-contract failures.
            try:
                body = response.json()
            except ValueError:
                raise exc
            error = body.get('error') if isinstance(body, dict) else None
            if error is None and isinstance(body, dict) and body.get('code') and body.get('message'):
                error = body
            if isinstance(error, dict) and isinstance(error.get('message'), str):
                code = str(error.get('code') or 'WORKFLOW_REMOTE_ERROR')
                raise httpx.HTTPStatusError(
                    f'{code}: {error["message"]} (HTTP {response.status_code})',
                    request=exc.request, response=response,
                ) from exc
            raise
        body = response.json()
        value = body.get('data', body)
        return value if isinstance(value, dict) else {}

    async def claim(self, client: httpx.AsyncClient) -> httpx.Response:
        return await client.post(self.base_url + '/internal/workflow-attempts:claim', headers=self.headers())

    async def context(self, client: httpx.AsyncClient, attempt: str, lease: str) -> Dict[str, Any]:
        return self.data(await client.get(
            f'{self.base_url}/internal/workflow-attempts/{attempt}/context', headers=self.headers(lease)))

    async def execution_spec(self, client: httpx.AsyncClient, task: str, lease: str) -> Dict[str, Any]:
        return self.data(await client.get(
            f'{self.base_url}/internal/subagent/tasks/{task}/execution-spec', headers=self.headers(lease)))

    async def input(self, client: httpx.AsyncClient, attempt: str, lease: str,
                    material: str) -> Dict[str, Any]:
        return self.data(await client.get(
            f'{self.base_url}/internal/workflow-attempts/{attempt}/inputs/{material}',
            headers=self.headers(lease)))

    async def heartbeat(self, client: httpx.AsyncClient, attempt: str, lease: str) -> httpx.Response:
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:heartbeat',
                                     headers=self.headers(lease), json={'lease_token': lease})
        response.raise_for_status()
        return response

    def heartbeat_sync(self, client: httpx.Client, attempt: str, lease: str) -> httpx.Response:
        response = client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:heartbeat',
                               headers=self.headers(lease), json={'lease_token': lease})
        response.raise_for_status()
        return response

    async def task_event(self, client: httpx.AsyncClient, task: str, lease: str,
                         event: Dict[str, Any]) -> httpx.Response:
        url = f'{self.base_url}/internal/subagent/tasks/{task}/events'
        options = {}
        if event.get('type') in {'done', 'error'}:
            # Core commits the terminal event, then synchronously evaluates the
            # adaptive boundary before acknowledging it. That boundary can contain
            # multiple model calls, each bounded by Core's existing evaluation
            # timeout and budgets. The ordinary 30s event read timeout must not
            # cancel that work halfway through. Keep connect/write/pool limits.
            timeout = httpx.Timeout(client.timeout)
            timeout.read = None
            options['timeout'] = timeout
        for attempt in range(6):
            response = await client.post(
                url, headers=self.headers(lease), json=event, **options,
            )
            if response.status_code != 503 or attempt == 5:
                self.data(response)
                return response
            # Core uses 503 for transient SQLite writer contention. Retrying the
            # same fenced event keeps the workflow Attempt and task projection
            # converged instead of turning a successful tool result into a
            # failed step with a task that still says "running".
            await asyncio.sleep(0.05 * (2 ** attempt))
        raise RuntimeError('unreachable task event retry state')

    async def progress(self, client: httpx.AsyncClient, attempt: str, lease: str,
                       progress: Dict[str, Any]) -> httpx.Response:
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:progress',
                                     headers=self.headers(lease),
                                     json={'lease_token': lease, 'progress': progress})
        response.raise_for_status()
        return response

    async def artifact(self, client: httpx.AsyncClient, attempt: str, lease: str,
                       artifact: Dict[str, Any]) -> httpx.Response:
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}/artifacts',
                                     headers=self.headers(lease), json=artifact)
        response.raise_for_status()
        return response

    async def upload_artifact_file(self, client: httpx.AsyncClient, attempt: str, lease: str,
                                   filename: str, content: bytes) -> str:
        response = await client.post(
            f'{self.base_url}/internal/workflow-attempts/{attempt}/artifact-files',
            headers=self.headers(lease), json={
                'filename': filename,
                'content_base64': base64.b64encode(content).decode('ascii'),
            })
        value = self.data(response)
        return str(value.get('path') or '')

    async def fail(self, client: httpx.AsyncClient, attempt: str, lease: str,
                   message: str, *, error_code: str = 'LAZYMIND_EXECUTION_FAILED',
                   post_step_checkpoint: Dict[str, Any] | None = None) -> httpx.Response:
        payload = {
            'lease_token': lease,
            'error_code': error_code,
            'result': {'error': message, **(
                {'post_step_checkpoint': post_step_checkpoint} if post_step_checkpoint else {}
            )},
        }
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:fail',
                                     headers=self.headers(lease), json=payload)
        response.raise_for_status()
        return response

    async def cancel(self, client: httpx.AsyncClient, attempt: str, lease: str,
                     *, input_required: Dict[str, Any] | None = None) -> httpx.Response:
        payload = {
            'lease_token': lease,
            'error_code': 'WORKFLOW_INPUT_REQUIRED' if input_required else 'WORKFLOW_STOPPED',
            'result': {'input_required': input_required} if input_required else {},
        }
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:cancel',
                                     headers=self.headers(lease), json=payload)
        response.raise_for_status()
        return response

    async def acknowledge_stop(self, client: httpx.AsyncClient, attempt: str, lease: str) -> None:
        # This idempotent receipt is the only proof that the fenced executor has
        # exited. Retain it until Core confirms delivery; never rerun the tools.
        delay = 0.5
        while True:
            try:
                response = await client.post(
                    f'{self.base_url}/internal/workflow-attempts/{attempt}:stop-ack',
                    headers=self.headers(lease), json={'lease_token': lease})
                response.raise_for_status()
                return
            except httpx.HTTPStatusError as exc:
                if exc.response.status_code not in (408, 429) and exc.response.status_code < 500:
                    raise
                logging.getLogger(__name__).warning('stop receipt %s awaiting delivery: %s', attempt, exc)
            except httpx.TransportError as exc:
                logging.getLogger(__name__).warning('stop receipt %s awaiting delivery: %s', attempt, exc)
            await asyncio.sleep(delay)
            delay = min(delay * 2, 30.0)

    async def complete(self, client: httpx.AsyncClient, attempt: str, lease: str,
                       result: Dict[str, Any]) -> httpx.Response:
        response = await client.post(f'{self.base_url}/internal/workflow-attempts/{attempt}:complete',
                                     headers=self.headers(lease),
                                     json={'lease_token': lease, 'result': result})
        response.raise_for_status()
        return response


__all__ = [
    'AdvanceRequest',
    'StepCommand',
    'WorkflowClient',
    'WorkflowClientError',
    'WorkflowResponse',
    'RemoteExecutorClient',
]
