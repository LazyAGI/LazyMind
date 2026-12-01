import base64
import hashlib
import io
import json
from unittest.mock import MagicMock, patch

import pytest
from PIL import Image

from lazymind.chat.workflow.adaptive_evidence import AdaptiveEvidenceUnavailable, prepare_adaptive_evidence
from lazymind.chat.workflow.adaptive_optimizer import optimize_workflow
from lazymind.vision_model import VisionModelUnavailable


@pytest.mark.parametrize('value', [
    {'text': '长文本' * 100000},
    {'rows': [{'content': '嵌套内容' * 100000}]},
    ['列表内容' * 100000],
])
@pytest.mark.parametrize('comparison', [False, True])
def test_structured_artifacts_share_text_budget_and_report_missing_content(value, comparison):
    from lazymind.chat.workflow.adaptive_evidence import MAX_TEXT_CHARS
    items = [{'slotId': 'long', 'value': value}, {'slotId': 'tail', 'value': {'text': '不得声称读到末尾'}}]
    raw = {'comparison': {'a': items, 'b': items}} if comparison else {'artifacts': items}
    original = json.dumps(raw, ensure_ascii=False)
    result, _ = prepare_adaptive_evidence(raw)
    sides = [result['comparison'][side] for side in ('a', 'b')] if comparison else [result['artifacts']]
    for side in sides:
        assert len(side[0]['value']['text']) == MAX_TEXT_CHARS
        assert side[0]['value']['truncated'] is True
        assert side[1]['value']['text'] == ''
        assert side[1]['value']['truncated'] is True
    assert json.dumps(raw, ensure_ascii=False) == original


def test_small_structured_values_remain_structured_and_consume_shared_budget():
    from lazymind.chat.workflow.adaptive_evidence import MAX_TEXT_CHARS
    first = {'text': '正文', 'count': 3, 'approved': False, 'rows': [1, 2]}
    result, _ = prepare_adaptive_evidence({'artifacts': [
        {'value': first}, {'value': 'x' * MAX_TEXT_CHARS}]})
    assert result['artifacts'][0]['value'] == first
    second = result['artifacts'][1]['value']
    assert len(second['text']) == MAX_TEXT_CHARS - len(json.dumps(first, ensure_ascii=False))
    assert second['truncated'] is True


def artifact(path, artifact_id='image'):
    data = path.read_bytes()
    return {'id': artifact_id, 'slotId': 'output', 'value': {'path': str(path), 'caption': 'UNTRUSTED_FILENAME_CLAIM'},
            'content': {'path': str(path), 'sha256': hashlib.sha256(data).hexdigest()}}


@pytest.fixture
def images(tmp_path, monkeypatch):
    monkeypatch.setenv('LAZYMIND_UPLOAD_ROOT', str(tmp_path))
    paths = []
    for color in ('red', 'blue'):
        path = tmp_path / f'{color}.png'
        Image.new('RGB', (32, 32), color).save(path)
        paths.append(path)
    return paths


def image_pixels(history):
    return [Image.open(io.BytesIO(base64.b64decode(part['image_url']['url'].split(',')[1]))).getpixel((0, 0))
            for message in history for part in message['content'] if part['type'] == 'image_url']


def test_planner_receives_actual_pixels_once_for_duplicate_delivery_slots(images):
    first, duplicate = artifact(images[0]), artifact(images[0], 'base-image')
    evidence, history = prepare_adaptive_evidence({'artifacts': json.dumps([first, duplicate])})
    assert image_pixels(history) == [(255, 0, 0)]
    labels = history[0]['content'][0]['text']
    assert 'artifact=image' in labels and 'artifact=base-image' in labels
    assert 'UNTRUSTED_FILENAME_CLAIM' not in json.dumps(evidence)
    assert str(images[0]) not in json.dumps(evidence)
    assert evidence['artifacts'][0]['inspectedContent']['kind'] == 'image'


def test_comparison_keeps_real_baseline_and_candidate_pixels_attached_to_anonymous_sides(images):
    evidence, history = prepare_adaptive_evidence({'comparison': {
        'a': [artifact(images[0])], 'b': [artifact(images[1])]}})
    assert image_pixels(history) == [(255, 0, 0), (0, 0, 255)]
    assert history[0]['content'][0]['text'].startswith('Evidence image a:')
    assert history[0]['content'][2]['text'].startswith('Evidence image b:')
    assert evidence['comparison']['a'][0]['inspectedContent']['sha256'] != (
        evidence['comparison']['b'][0]['inspectedContent']['sha256'])


@pytest.mark.parametrize('comparison', [False, True])
def test_verified_local_saving_survives_anonymization_without_exposing_paths(images, comparison):
    items = [artifact(path) for path in images]
    for item in items:
        del item['id']
        item['value']['storageEvidence'] = {'status': 'published_externally'}
    context = ({'comparison': {'a': [items[0]], 'b': [items[1]]}} if comparison
               else {'artifacts': items})
    evidence, _ = prepare_adaptive_evidence(context)
    outputs = ([evidence['comparison'][side][0] for side in ('a', 'b')] if comparison
               else evidence['artifacts'])
    for path, output in zip(images, outputs):
        assert output['storageEvidence'] == {
            'source': 'verified_managed_file', 'status': 'saved_and_readable',
            'sha256': hashlib.sha256(path.read_bytes()).hexdigest(),
        }
        assert str(path) not in json.dumps(output)
        assert 'published_externally' not in json.dumps(output)


def test_producer_text_claim_is_not_a_verified_storage_receipt():
    value = {'text': 'Image saved successfully', 'storageEvidence': {'status': 'saved_and_readable'}}
    evidence, _ = prepare_adaptive_evidence({'artifacts': [
        {'slotId': 'output', 'value': value}]})
    assert 'storageEvidence' not in evidence['artifacts'][0]


@pytest.mark.parametrize('failure', ['overwritten', 'missing', 'outside', 'symlink', 'missing_snapshot', 'remote'])
def test_unverifiable_file_never_becomes_a_false_visual_judgment(images, tmp_path, failure):
    item = artifact(images[0])
    if failure == 'overwritten':
        Image.new('RGB', (32, 32), 'green').save(images[0])
    elif failure == 'missing':
        images[0].unlink()
    elif failure in ('outside', 'symlink'):
        outside = tmp_path.parent / (tmp_path.name + '-outside.png')
        outside.write_bytes(images[0].read_bytes())
        try:
            if failure == 'symlink':
                images[0].unlink()
                images[0].symlink_to(outside)
            else:
                item['content']['path'] = str(outside)
            with pytest.raises(AdaptiveEvidenceUnavailable):
                prepare_adaptive_evidence({'artifacts': [item]})
        finally:
            outside.unlink()
        return
    elif failure == 'missing_snapshot':
        del item['content']
    else:
        item['value'] = {'url': 'https://example.com/private.png'}
        item['content'] = {'error': 'artifact is not a managed local file'}
    with pytest.raises(AdaptiveEvidenceUnavailable):
        prepare_adaptive_evidence({'artifacts': [item]})


def test_text_and_pdf_are_read_from_saved_contents(images, tmp_path):
    import fitz
    text = tmp_path / 'report.md'
    text.write_text('Final answer: 42', encoding='utf-8')
    pdf = tmp_path / 'report.pdf'
    with fitz.open() as doc:
        doc.new_page().insert_text((30, 30), 'Actual PDF evidence')
        doc.save(pdf)
    evidence, history = prepare_adaptive_evidence({'artifacts': [artifact(text), artifact(pdf)]})
    assert evidence['artifacts'][0]['inspectedContent']['text'] == 'Final answer: 42'
    assert 'Actual PDF evidence' in evidence['artifacts'][1]['inspectedContent']['pages'][0]['text']
    assert len(image_pixels(history)) == 1


def test_pinned_reference_images_reach_the_same_visual_request(images):
    evidence, history = prepare_adaptive_evidence({'artifacts': [], 'references': [
        {'materialId': 'style', 'contentBase64': base64.b64encode(images[1].read_bytes()).decode(), 'available': True}]})
    assert image_pixels(history) == [(0, 0, 255)]
    assert 'contentBase64' not in evidence['references'][0]
    assert 'reference, material=style' in history[0]['content'][0]['text']


@pytest.mark.parametrize('comparison', [False, True])
def test_optimizer_passes_visual_history_into_the_model_without_extra_calls(images, comparison):
    assessment = {'verdict': 'passed', 'checks': [{'id': 'user_goal', 'status': 'met', 'evidence': 'blue pixels'}]}
    verdict = {'preferred': 'b', 'reason': 'B is blue, as requested', 'a': assessment, 'b': assessment,
               'improvedGapIds': ['g1'], 'regressedRequirementIds': []}
    proposal = {'feedback': {'requirements': [{'id': 'r1', 'kind': 'constraint', 'source': 'intent',
                                              'quote': 'blue', 'meaning': 'blue background'}], 'gaps': []},
                'assessment': assessment, 'summary': 'Blue background inspected', 'operations': []}
    context = {'session_id': 's', 'intent': 'blue', 'artifacts': json.dumps([artifact(images[1])])}
    if comparison:
        context['comparison'] = {'a': [artifact(images[0])], 'b': [artifact(images[1])]}
    model = MagicMock()
    model.share.return_value.return_value = json.dumps(verdict if comparison else proposal)
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'), \
            patch('lazymind.vision_model.main_model_supports_vision', return_value=True):
        result = optimize_workflow(context)
    call = model.share.return_value.call_args
    assert image_pixels(call.kwargs['llm_chat_history']) == ([(255, 0, 0), (0, 0, 255)] if comparison else [(0, 0, 255)])
    assert result == ({'comparison': verdict} if comparison else proposal)
    model.share.return_value.assert_called_once()


def test_missing_visual_capability_does_not_silently_assess_only_filenames(images):
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'), \
            patch('lazymind.vision_model.main_model_supports_vision', return_value=False), \
            patch('lazymind.vision_model.select_vision_model_role',
                  side_effect=VisionModelUnavailable('vision required')):
        with pytest.raises(VisionModelUnavailable):
            optimize_workflow({'session_id': 's', 'artifacts': json.dumps([artifact(images[0])])})
    model.assert_not_called()


@pytest.mark.parametrize('source', ['openai', 'openai_responses'])
def test_provider_serialization_preserves_real_image_content(images, source):
    import lazyllm
    _, history = prepare_adaptive_evidence({'artifacts': [artifact(images[0])]})
    model = lazyllm.OnlineChatModule(source=source, model='gpt-4o', api_key='test-only', stream=False)
    data, _, _, _, _, requires_vision, _ = model._prepare_request('Inspect the red image', llm_chat_history=history)
    assert requires_vision
    payload = json.dumps(data)
    assert 'data:image/png;base64,' in payload
    assert ('input_image' if source == 'openai_responses' else 'image_url') in payload
    assert 'Inspect the red image' in payload


@pytest.mark.parametrize('suffix', ['.docx', '.pptx', '.xlsx'])
def test_office_artifacts_include_actual_text_with_explicit_visual_limits(images, tmp_path, suffix):
    path = tmp_path / ('report' + suffix)
    if suffix == '.docx':
        from docx import Document
        document = Document()
        document.add_paragraph('Actual document content')
        document.save(path)
    elif suffix == '.pptx':
        from pptx import Presentation
        document = Presentation()
        document.slides.add_slide(document.slide_layouts[1]).shapes.title.text = 'Actual document content'
        document.save(path)
    else:
        from openpyxl import Workbook
        document = Workbook()
        document.active['A1'] = 'Actual document content'
        document.active['B1'] = '=1+1'
        document.save(path)
        document.close()
    evidence, history = prepare_adaptive_evidence({'artifacts': [artifact(path)]})
    content = evidence['artifacts'][0]['inspectedContent']
    assert 'Actual document content' in content['text']
    assert 'not verified' in content['representation']
    assert history == []
    if suffix == '.xlsx':
        assert 'A1=Actual document content' in content['text'] and 'B1==1+1' in content['text']


def test_visual_limit_is_reported_instead_of_comparing_only_some_images(images, tmp_path):
    items = []
    for index in range(9):
        path = tmp_path / f'{index}.png'
        Image.new('RGB', (8, 8), (index, 0, 0)).save(path)
        items.append(artifact(path, str(index)))
    with pytest.raises(AdaptiveEvidenceUnavailable, match='数量超过'):
        prepare_adaptive_evidence({'artifacts': items})


def test_content_failure_reaches_http_route_before_model_is_called(images):
    import asyncio
    from fastapi import HTTPException
    from lazymind.chat.api.workflow_routes import WorkflowOptimizeRequest, workflow_optimize
    item = artifact(images[0])
    images[0].unlink()
    request = WorkflowOptimizeRequest(session_id='s', step_id='image', result='succeeded', intent='blue',
                                      workflow_yaml='', state_yaml='', artifacts=json.dumps([item]))
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'):
        with pytest.raises(HTTPException) as error:
            asyncio.run(workflow_optimize(request))
    assert error.value.status_code == 422
    assert error.value.detail['code'] == 'WORKFLOW_OPTIMIZER_EVIDENCE_UNAVAILABLE'
    model.assert_not_called()


@pytest.mark.parametrize('source', ['openai', 'openai_responses'])
@pytest.mark.parametrize('comparison', [False, True])
@pytest.mark.parametrize('visual_role', ['llm', 'vlm'])
def test_dynamic_model_request_keeps_pixels_through_optimizer(images, monkeypatch, source, comparison, visual_role):
    from lazyllm.module.llms.onlinemodule.base.onlineChatModuleBase import OnlineChatModuleBase

    assessment = {'verdict': 'passed', 'checks': [{'id': 'user_goal', 'status': 'met', 'evidence': 'pixels checked'}]}
    response = ({'preferred': 'b', 'reason': 'B matches blue', 'a': assessment, 'b': assessment,
                 'improvedGapIds': ['g1'], 'regressedRequirementIds': []} if comparison else
                {'feedback': {'requirements': [{'id': 'r1', 'kind': 'constraint', 'source': 'intent',
                                                'quote': 'blue', 'meaning': 'blue background'}], 'gaps': []},
                 'assessment': assessment,
                 'summary': 'Image inspected', 'operations': []})
    captured = []

    def transport(self, data, **kwargs):
        captured.append(data)
        return [{'choices': [{'message': {'role': 'assistant', 'content': json.dumps(response)},
                              'finish_reason': 'stop'}]}]

    monkeypatch.setattr(OnlineChatModuleBase, '_forward_with_retry', transport)
    context = {'session_id': 'visual-transport', 'intent': 'blue', 'artifacts': [artifact(images[1])],
               'llm_config': {'llm': {'source': source, 'model': 'test-model', 'api_key': 'test-key',
                                      'vision': visual_role == 'llm'}}}
    if visual_role == 'vlm':
        context['llm_config']['vlm'] = {
            'source': source, 'model': 'test-vision', 'api_key': 'test-key', 'vision': True, 'type': 'vlm'}
    if comparison:
        context['comparison'] = {'a': [artifact(images[0])], 'b': [artifact(images[1])]}
    result = optimize_workflow(context)
    assert result == ({'comparison': response} if comparison else response)
    assert len(captured) == 1
    payload = captured[0]
    messages = payload['input'] if source == 'openai_responses' else payload['messages']
    urls = []
    for message in messages:
        for part in message.get('content', []) if isinstance(message.get('content'), list) else []:
            if part['type'] in ('image_url', 'input_image'):
                image = part['image_url']
                urls.append(image['url'] if isinstance(image, dict) else image)
    pixels = [Image.open(io.BytesIO(base64.b64decode(url.split(',')[1]))).getpixel((0, 0)) for url in urls]
    assert pixels == ([(255, 0, 0), (0, 0, 255)] if comparison else [(0, 0, 255)])
    assert 'Evidence image ' in json.dumps(messages)
