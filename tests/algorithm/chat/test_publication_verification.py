import hashlib
import json
import threading
from pathlib import Path
from unittest.mock import MagicMock

import pytest

from lazymind.chat.workflow.publication_verification import verify_publication
from lazymind.chat.workflow.remote_executor import RemoteWorkflowExecutor


@pytest.mark.parametrize('source_count,output_count', [(8, 1), (8, 8), (9, 1), (1, 9)])
def test_publication_keeps_old_and_new_image_sets_complete(monkeypatch, tmp_path, source_count, output_count):
    from PIL import Image
    from lazymind.chat.workflow.adaptive_evidence import AdaptiveEvidenceUnavailable

    files = []
    for index in range(source_count + output_count):
        path = tmp_path / f'{index}.png'
        Image.new('RGB', (16, 16), (index, 0, 0)).save(path)
        files.append(str(path))
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({
        'coverage': [{'source': 'Old images', 'output': 'New images', 'status': 'met'}],
        'omissions': [], 'visual': 'Both complete sets inspected'})
    monkeypatch.setattr('lazyllm.AutoModel', lambda **_: model)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda _: None)
    monkeypatch.setattr('lazymind.vision_model.main_model_supports_vision', lambda: True)
    outputs = [{'slot': 'page', 'seq': i + 1, 'value': file}
               for i, file in enumerate(files[source_count:])]
    context = {'workflow_revision': 'r', 'step_id': 'revise', 'attempt_id': 'a'}
    if max(source_count, output_count) > 8:
        with pytest.raises(AdaptiveEvidenceUnavailable, match='图片数量'):
            verify_publication(context, {'prior': files[:source_count]}, outputs, str(tmp_path), {})
        model.share.return_value.assert_not_called()
        return
    receipt = verify_publication(context, {'prior': files[:source_count]}, outputs, str(tmp_path), {})
    assert len(receipt['inputs']) == source_count and len(receipt['outputs']) == output_count
    call = model.share.return_value
    call.assert_called_once()
    content = call.call_args.kwargs['llm_chat_history'][0]['content']
    assert sum(item['type'] == 'image_url' for item in content) == source_count + output_count
    prompt = call.call_args.args[0]
    for path in files:
        assert hashlib.sha256(Path(path).read_bytes()).hexdigest() in prompt


@pytest.mark.parametrize('mutate', [False, True])
def test_verifier_reads_real_bytes_and_rejects_changes(monkeypatch, tmp_path, mutate):
    source = tmp_path / 'source.txt'
    source.write_text('24 people, 4 tables, 6 per table')
    output = tmp_path / 'output.txt'
    output.write_text('4 × 6 = 24')
    model = MagicMock()

    def answer(prompt, **kwargs):
        assert '24 people, 4 tables, 6 per table' in prompt and '4 × 6 = 24' in prompt
        if mutate:
            output.write_text('incorrect newer output')
        return json.dumps({'coverage': [{'source': '4 tables × 6', 'output': 'output: 24', 'status': 'met'}],
                           'omissions': [], 'visual': 'No rendered pixels; visual review not performed.'})

    model.share.return_value.side_effect = answer
    monkeypatch.setattr('lazyllm.AutoModel', lambda **kwargs: model)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda _: None)
    context = {'workflow_revision': 'pinned', 'step_id': 'calculate', 'attempt_id': 'attempt',
               'acceptance_criteria': ['Verify arithmetic before publication.']}
    artifacts = [{'slot': 'output', 'seq': 1, 'value': {'path': str(output)}}]
    if mutate:
        with pytest.raises(ValueError, match='changed during verification'):
            verify_publication(context, {'source': str(source)}, artifacts, str(tmp_path), {})
    else:
        receipt = verify_publication(context, {'source': str(source)}, artifacts, str(tmp_path), {})
        assert receipt['outputs'][0]['sha256'] == hashlib.sha256(output.read_bytes()).hexdigest()
        assert receipt['coverage'][0]['status'] == 'met'


@pytest.mark.asyncio
@pytest.mark.parametrize('stop', [False, True])
async def test_batch_verified_before_publication_and_stop_discards_pending(monkeypatch, stop):
    calls = []
    events = []
    worker = RemoteWorkflowExecutor()

    def verify(context, inputs, artifacts, workspace, llm_config):
        assert events == []
        calls.append(artifacts)
        return {'coverage': []}

    monkeypatch.setattr('lazymind.chat.workflow.publication_verification.verify_publication', verify)

    async def stream():
        for slot in ('first', 'second', 'optional'):
            yield 'data: ' + json.dumps({'type': 'artifact', 'slot': slot, 'seq': 1, 'value': slot})
        yield 'data: ' + json.dumps({'type': 'done', 'status': 'interrupted' if stop else 'succeeded'})

    context = {'attempt_id': 'attempt', 'required_outputs': ['first'], 'visible_outputs': ['second']}
    async for frame in worker._verified_publications(stream(), context, {}, '', {}, threading.Event()):
        events.append(worker._parse_frame(frame))
    if stop:
        assert not calls and [e['type'] for e in events] == ['done']
    else:
        assert len(calls) == 1 and [a['slot'] for a in calls[0]] == ['first', 'second']
        assert [e['type'] for e in events] == ['tool_calls', 'tool_results', 'artifact', 'artifact', 'artifact', 'done']


@pytest.mark.asyncio
async def test_lost_lease_during_verification_cannot_publish(monkeypatch):
    lost = threading.Event()
    worker = RemoteWorkflowExecutor()

    def verify(*args):
        lost.set()
        return {}

    monkeypatch.setattr('lazymind.chat.workflow.publication_verification.verify_publication', verify)

    async def stream():
        yield 'data: {"type":"artifact","slot":"output","seq":1,"value":"new"}'
        yield 'data: {"type":"done","status":"succeeded"}'

    frames = [worker._parse_frame(x) async for x in worker._verified_publications(
        stream(), {'attempt_id': 'attempt', 'required_outputs': ['output']}, {}, '', {}, lost)]
    assert [f['type'] for f in frames] == ['done']


@pytest.mark.asyncio
async def test_publication_receipt_ids_are_bounded_and_replayable(monkeypatch):
    monkeypatch.setattr('lazymind.chat.workflow.publication_verification.verify_publication', lambda *args: {})
    worker = RemoteWorkflowExecutor()

    async def receipt(attempt, slot, seq):
        async def stream():
            yield 'data: ' + json.dumps({'type': 'artifact', 'slot': slot, 'seq': seq, 'value': 'saved'})
            yield 'data: {"type":"done","status":"succeeded"}'

        frames = [worker._parse_frame(x) async for x in worker._verified_publications(
            stream(), {'attempt_id': attempt, 'required_outputs': [slot]}, {}, '', {}, threading.Event())]
        call_id = frames[0]['tool_calls'][0]['id']
        assert len(call_id) <= 64
        assert frames[1]['tool_results'][0]['tool_call_id'] == call_id
        assert frames[1]['durable_tool_results'][0]['tool_call_id'] == call_id
        return call_id

    attempt = 'pss_' + 'a' * 32
    original = await receipt(attempt, 'workspace_state', 1)
    assert original == await receipt(attempt, 'workspace_state', 1)
    assert len({original, await receipt(attempt, 'stage_manifest', 1),
                await receipt(attempt, 'workspace_state', 2),
                await receipt('pss_' + 'b' * 32, 'workspace_state', 1),
                await receipt(attempt, 'output_' + 'long' * 100, 1)}) == 5


@pytest.mark.parametrize('visual', [False, True])
def test_independent_publication_prepares_html_pixels_before_its_single_call(monkeypatch, tmp_path, visual):
    import io
    from PIL import Image

    png = io.BytesIO()
    Image.new('RGB', (32, 32), 'blue').save(png, format='PNG')
    render = MagicMock()
    model = MagicMock()
    verdict = {'coverage': [{'source': '4 x 6', 'output': '24', 'status': 'met'}], 'omissions': [],
               'visual': 'Pixels checked' if visual else 'Visual appearance has not been checked'}
    model.share.return_value.return_value = json.dumps(verdict)

    def before_model(_, *, screenshots, downloads):
        assert screenshots is True
        assert downloads is False
        model.share.return_value.assert_not_called()
        return png.getvalue(), {'status': 'not_requested', 'inspected': 0, 'items': []}

    render.side_effect = before_model
    monkeypatch.setattr('lazyllm.AutoModel', lambda **_: model)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda _: None)
    monkeypatch.setattr('lazymind.vision_model.main_model_supports_vision', lambda: True)
    monkeypatch.setattr('lazymind.chat.workflow.adaptive_evidence._render_html', render)
    context = {'workflow_revision': 'r', 'step_id': 'write', 'attempt_id': 'a',
               'user_request': 'Check arithmetic totals.',
               'acceptance_criteria': ['No overlapping text in the layout.'] if visual else ['Totals are correct.']}
    result = verify_publication(context, {},
                                [{'slot': 'html', 'seq': 1, 'value': '<html><body>24</body></html>'}], str(tmp_path), {})
    assert result['coverage'] == verdict['coverage']
    assert result['visual'] == verdict['visual']
    model.share.return_value.assert_called_once()
    assert bool(model.share.return_value.call_args.kwargs.get('llm_chat_history')) is visual
    assert render.call_count == int(visual)


def test_required_visual_failure_prevents_judgment_and_publication(monkeypatch, tmp_path):
    from lazymind.chat.workflow.adaptive_evidence import AdaptiveEvidenceUnavailable

    model = MagicMock()
    monkeypatch.setattr('lazyllm.AutoModel', lambda **_: model)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda _: None)
    monkeypatch.setattr('lazymind.chat.workflow.adaptive_evidence._render_html',
                        MagicMock(side_effect=AdaptiveEvidenceUnavailable('renderer unavailable')))
    with pytest.raises(AdaptiveEvidenceUnavailable, match='renderer unavailable'):
        verify_publication({'workflow_revision': 'r', 'step_id': 'write', 'attempt_id': 'a',
                            'acceptance_criteria': ['Check the visual layout.']}, {},
                           [{'slot': 'html', 'seq': 1, 'value': '<html></html>'}], str(tmp_path), {})
    model.share.return_value.assert_not_called()
