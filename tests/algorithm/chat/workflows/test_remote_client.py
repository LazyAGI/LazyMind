import json

import httpx
import pytest

from lazymind.chat.workflow.client import RemoteExecutorClient


@pytest.mark.asyncio
async def test_remote_executor_client_sends_identity_lease_and_version_headers():
    requests = []

    async def handle(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        if request.url.path.endswith(':claim'):
            return httpx.Response(200, json={'data': {'attempt_id': 'a1', 'lease_token': 'l1'}})
        return httpx.Response(200, json={'data': {'accepted': True}})

    runtime = RemoteExecutorClient('http://core', 'executor-1', 'lazymind', 'secret')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        assert RemoteExecutorClient.data(await runtime.claim(client))['attempt_id'] == 'a1'
        await runtime.context(client, 'a1', 'l1')
        await runtime.execution_spec(client, 'task-1', 'l1')
        await runtime.input(client, 'a1', 'l1', 'brief')
        await runtime.heartbeat(client, 'a1', 'l1')
        await runtime.progress(client, 'a1', 'l1', {'progress': 20})
        await runtime.task_event(client, 'task-1', 'l1', {'type': 'text', 'text': 'hello'})
        await runtime.artifact(client, 'a1', 'l1', {'slot': 'report', 'value': {'text': 'ok'}})
        await runtime.complete(client, 'a1', 'l1', {'summary': 'done'})
        await runtime.fail(client, 'a1', 'l1', 'failed')
        await runtime.cancel(client, 'a1', 'l1')

    assert [request.url.path for request in requests] == [
        '/internal/workflow-attempts:claim',
        '/internal/workflow-attempts/a1/context',
        '/internal/subagent/tasks/task-1/execution-spec',
        '/internal/workflow-attempts/a1/inputs/brief',
        '/internal/workflow-attempts/a1:heartbeat',
        '/internal/workflow-attempts/a1:progress',
        '/internal/subagent/tasks/task-1/events',
        '/internal/workflow-attempts/a1/artifacts',
        '/internal/workflow-attempts/a1:complete',
        '/internal/workflow-attempts/a1:fail',
        '/internal/workflow-attempts/a1:cancel',
    ]
    for request in requests:
        assert request.headers['workflow-contract-version'] == 'workflow.v1'
        assert request.headers['x-workflow-executor-id'] == 'executor-1'
        assert request.headers['x-workflow-host'] == 'lazymind'
        assert request.headers['authorization'] == 'Bearer secret'
    for request in requests[1:]:
        assert request.headers['x-workflow-lease-token'] == 'l1'
    assert json.loads(requests[5].content)['lease_token'] == 'l1'
    assert json.loads(requests[8].content)['result']['summary'] == 'done'


def test_remote_executor_client_rejects_http_errors():
    response = httpx.Response(409, request=httpx.Request('GET', 'http://core/context'))
    with pytest.raises(httpx.HTTPStatusError):
        RemoteExecutorClient.data(response)


@pytest.mark.asyncio
async def test_remote_executor_pause_preserves_question_in_cancelled_attempt():
    requests = []

    async def handle(request):
        requests.append(request)
        return httpx.Response(200, json={'data': {'accepted': True}})
    pending = {'question': '请确认修订范围', 'request_sha256': 'a' * 64}
    runtime = RemoteExecutorClient('http://core', 'executor-1', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        await runtime.cancel(client, 'attempt', 'lease', input_required=pending)
    assert json.loads(requests[0].content) == {
        'lease_token': 'lease', 'error_code': 'WORKFLOW_INPUT_REQUIRED',
        'result': {'input_required': pending},
    }


@pytest.mark.asyncio
async def test_remote_executor_failure_persists_checkpoint_with_error():
    checkpoint = {
        'workflow_revision': 'revision-1',
        'summary': 'analyzed',
        'artifacts': [{'slot': 'workflow_routing', 'content_type': 'text',
                       'seq': 1, 'value': {'text': 'WORKFLOW: EDIT_UPLOAD'}}],
        'control': {'next_step': 'collect_materials'},
    }
    requests = []

    async def handle(request):
        requests.append(request)
        return httpx.Response(200, json={'data': {'accepted': True}})

    runtime = RemoteExecutorClient('http://core', 'executor-1', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        await runtime.fail(client, 'attempt-1', 'lease-1',
                           'MEDIA_CAPABILITY_DEPENDENCY_MISSING {}',
                           post_step_checkpoint=checkpoint)
    payload = json.loads(requests[0].content)
    assert payload['lease_token'] == 'lease-1'
    assert payload['result'] == {
        'error': 'MEDIA_CAPABILITY_DEPENDENCY_MISSING {}',
        'post_step_checkpoint': checkpoint,
    }


@pytest.mark.asyncio
async def test_terminal_ack_waits_for_core_evaluation_without_changing_other_rpc_timeouts():
    requests = []

    async def handle(request):
        requests.append(request)
        return httpx.Response(200, json={'data': {'accepted': True}})

    runtime = RemoteExecutorClient('http://core', 'executor', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle), timeout=30.0) as client:
        for event in [{'type': 'text', 'text': 'working'},
                      {'type': 'done', 'status': 'succeeded'},
                      {'type': 'error', 'status': 'failed'}]:
            await runtime.task_event(client, 'task', 'lease', event)
        await runtime.complete(client, 'attempt', 'lease', {'summary': 'done'})
        assert client.timeout.read == 30.0
    assert [request.extensions['timeout']['read'] for request in requests] == [30.0, None, None, 30.0]
    for request in requests:
        assert request.extensions['timeout']['connect'] == 30.0
        assert request.extensions['timeout']['write'] == 30.0
        assert request.extensions['timeout']['pool'] == 30.0


@pytest.mark.asyncio
async def test_terminal_ack_errors_still_propagate_without_reexecuting_the_task():
    calls = []

    async def handle(request):
        calls.append(request)
        return httpx.Response(409, json={'error': {'code': 'LEASE_LOST'}})

    runtime = RemoteExecutorClient('http://core', 'executor', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        with pytest.raises(httpx.HTTPStatusError):
            await runtime.task_event(client, 'task', 'lease', {'type': 'done', 'status': 'succeeded'})
    assert len(calls) == 1


@pytest.mark.asyncio
@pytest.mark.parametrize('status,code,message', [
    (409, 2006111, 'Task execution has already ended'),
    (400, 2003110, 'Task event could not be accepted'),
    (500, 2006112, 'Task event could not be saved'),
])
async def test_task_event_preserves_cause_without_retrying_nontransient_errors(status, code, message):
    calls = []

    async def handle(request):
        calls.append(request)
        return httpx.Response(status, json={'code': code, 'message': message})

    runtime = RemoteExecutorClient('http://core', 'executor', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        with pytest.raises(httpx.HTTPStatusError, match=str(code)):
            await runtime.task_event(client, 'task', 'lease', {'type': 'done', 'status': 'succeeded'})
    assert len(calls) == 1


@pytest.mark.asyncio
async def test_task_event_replays_same_event_only_for_storage_contention(monkeypatch):
    from unittest.mock import AsyncMock
    monkeypatch.setattr('lazymind.chat.workflow.client.asyncio.sleep', AsyncMock())
    calls = []

    async def handle(request):
        calls.append(request)
        return (httpx.Response(503, json={'code': 2006110, 'message': 'Task event storage is busy'})
                if len(calls) == 1 else httpx.Response(200, json={'data': {'accepted': True}}))

    runtime = RemoteExecutorClient('http://core', 'executor', 'lazymind')
    async with httpx.AsyncClient(transport=httpx.MockTransport(handle)) as client:
        await runtime.task_event(client, 'task', 'lease', {'type': 'done', 'status': 'succeeded'})
    assert len(calls) == 2
    assert calls[0].content == calls[1].content
    assert calls[0].headers['X-Workflow-Lease-Token'] == calls[1].headers['X-Workflow-Lease-Token']
