"""Final-format screenshots, host-model replay and lossless local repair."""
import base64
import hashlib
import io
import json
from pathlib import Path
from zipfile import ZipFile

import lazyllm
from PIL import Image
from pptx import Presentation
from pptx.util import Inches
import pytest
import yaml

from lazymind.chat.workflow.external_ppt_review import ppt_review_pptx
from lazymind.chat.workflow.external_tools import (
    ExternalToolRequest, PPT_REVIEW_BINDING, list_external_tools, package_tree_hash,
)
from lazymind.chat.engine.tools.file_resources import pptx_visual_review as visual


@pytest.fixture
def deck():
    prs = Presentation()
    for number in range(2):
        slide = prs.slides.add_slide(prs.slide_layouts[6])
        slide.shapes.add_textbox(Inches(1), Inches(1), Inches(4), Inches(1)).text = f'Keep text {number}'
        slide.notes_slide.notes_text_frame.text = f'Keep notes {number}'
    output = io.BytesIO()
    prs.save(output)
    return base64.b64encode(output.getvalue()).decode()


@pytest.fixture
def renderer(monkeypatch):
    def render(source, directory):
        directory.mkdir(parents=True, exist_ok=True)
        images = []
        # A deterministic stand-in for Office. It consumes the actual candidate
        # and changes pixels when its geometry changes; provider calls are forbidden.
        for number, slide in enumerate(Presentation(source).slides, 1):
            shape = slide.shapes[0]
            image = directory / f'page-{number:03d}.png'
            color = 'white' if shape.top == Inches(1) else 'blue'
            Image.new('RGB', (32, 18), color).save(image)
            images.append(image)
        return images
    monkeypatch.setattr(visual, 'render_pages', render)
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **kw: pytest.fail('host owns all model requests'))
    return render


def respond(source, pending, responses, text, **kwargs):
    responses.append({'request_hash': pending['generation_request']['request_hash'], 'text': json.dumps(text)})
    return ppt_review_pptx(source, responses, **kwargs)


def finding(problem=True):
    return {'pages': [{'page': number, 'issues': ([{
        'shape_ids': [2], 'problem': 'Paragraph covers the next block', 'fix': 'Move it down',
    }] if problem and number == 1 else [])} for number in (1, 2)]}


def test_final_pptx_review_is_declared_in_the_actual_external_step():
    root = Path(__file__).resolve().parents[4]
    workflow = yaml.safe_load((root / 'workflows/ppt-workflow/workflow.yaml').read_text())
    binding = 'scripts/external_ppt_review_tools.py'
    assert (root / 'workflows/ppt-workflow' / binding).read_text() == PPT_REVIEW_BINDING
    files = {binding: PPT_REVIEW_BINDING.encode()}
    manifest = {'runtime': workflow['runtime'], 'tool_scripts': workflow['tool_scripts']}
    files['workflow.yaml'] = yaml.safe_dump(manifest).encode()
    digest = package_tree_hash(files)
    request = ExternalToolRequest(workflow_id='ppt-workflow', revision_id='revision', tree_hash=digest,
                                  step_id='generate_ppt', package={
                                      'files': {name: base64.b64encode(raw).decode() for name, raw in files.items()},
                                  })
    # Supply the other declared bindings too: the real catalog checks all audited
    # package tools before exposing the new tool, preserving the existing boundary.
    from lazymind.chat.workflow.external_tools import PPT_BINDING, GENERATION_BINDING, NATIVE_TEXT_BINDING
    files.update({'scripts/external_tools.py': PPT_BINDING.encode(),
                  'scripts/external_native_tools.py': NATIVE_TEXT_BINDING.encode(),
                  'scripts/external_generation_tools.py': GENERATION_BINDING.encode()})
    request.tree_hash = package_tree_hash(files)
    request.package['files'] = {name: base64.b64encode(raw).decode() for name, raw in files.items()}
    catalog = {item['name']: item for item in list_external_tools(request)['tools']}
    assert 'ppt_review_pptx' in catalog
    assert catalog['ppt_review_pptx']['input_schema']['required'] == ['content_base64']


@pytest.mark.parametrize('entry', ['ppt_build_native_text', 'ppt_export_html'])
def test_external_builders_return_retained_bytes_without_inventing_pixel_approval(deck, renderer, monkeypatch, entry):
    from lazymind.chat.engine.tools.file_resources import native_presentation
    from lazymind.chat.workflow import external_ppt_tools as tools

    raw = base64.b64decode(deck)
    monkeypatch.setattr(native_presentation, 'build_native_pptx',
                        lambda slides, output, **kwargs: output.write_bytes(raw))
    monkeypatch.setattr(tools, '_cli', lambda: ('node', Path('/installed/export.mjs')))

    def export(command, timeout):
        root = Path(command[command.index('--deck-dir') + 1])
        (root / 'result.pptx').write_bytes(raw)
        return {'failed': 0}

    monkeypatch.setattr(tools, '_run', export)
    result = (tools.ppt_build_native_text([{'title': 'Keep', 'bullets': []}] * 2) if entry == 'ppt_build_native_text'
              else tools.ppt_export_html([{'html': '<html><body>Keep</body></html>'}] * 2))
    assert result['ok'] is False and result['quality_status'] == 'unavailable'
    assert result['max_repairs'] == 2 and result['cost']['model_requests'] == 0
    assert result['cost']['render_calls'] == 1
    assert result['final_sha256'] == hashlib.sha256(raw).hexdigest()
    assert base64.b64decode(result['files'][0]['content_base64']) == raw


def test_review_repair_and_rereview_bind_final_bytes_and_preserve_other_parts(deck, renderer):
    replies = []
    first = ppt_review_pptx(deck)
    assert first['status'] == 'generation_required' and first['quality_status'] == 'pending'
    assert all(item['mime_type'] == 'image/png' for item in first['files'])
    assert [item['sha256'] for item in first['files']] == [
        item['sha256'] for item in first['generation_request']['evidence_files']]
    repair = respond(deck, first, replies, finding())
    candidate = respond(deck, repair, replies, {'moves': [{
        'page': 1, 'shape_id': 2, 'expected_box': [1, 1, 4, 1], 'box': [1, 2, 4, 1],
    }]})
    assert candidate['status'] == 'generation_required'
    assert candidate['files'][0]['sha256'] != first['files'][0]['sha256']
    final = respond(deck, candidate, replies, finding(False))
    assert final['quality_status'] == 'passed' and final['repair_adopted']
    output = base64.b64decode(final['files'][0]['content_base64'])
    assert final['final_sha256'] == hashlib.sha256(output).hexdigest()
    assert final['source_sha256'] == hashlib.sha256(base64.b64decode(deck)).hexdigest()
    assert final['checks'][-1]['pptx_sha256'] == final['final_sha256']
    with ZipFile(io.BytesIO(base64.b64decode(deck))) as before, ZipFile(io.BytesIO(output)) as after:
        assert [name for name in before.namelist() if before.read(name) != after.read(name)] == [
            'ppt/slides/slide1.xml']
    assert [slide.shapes[0].text for slide in Presentation(io.BytesIO(output)).slides] == ['Keep text 0', 'Keep text 1']
    assert final['cost']['render_calls'] == 2 and final['cost']['model_requests'] == 3
    assert final['cost']['new_model_requests'] == 0 and final['cost']['provider_cost'] is None


@pytest.mark.parametrize('failure', ['unreviewed_page', 'invalid_patch', 'budget', 'rereview'])
def test_failed_candidate_never_replaces_the_original(deck, renderer, failure):
    replies = []
    first = ppt_review_pptx(deck, max_repairs=0 if failure == 'budget' else 1)
    result = respond(deck, first, replies, finding(), max_repairs=0 if failure == 'budget' else 1)
    if failure != 'budget':
        plan = {'moves': [{'page': 2 if failure == 'unreviewed_page' else 1, 'shape_id': 2,
                           'expected_box': [1, 1, 4, 1], 'box': [1, 2, 4, 1]}]}
        result = respond(deck, result, replies, {'unexpected': []} if failure == 'invalid_patch' else plan,
                         max_repairs=1)
        if failure == 'rereview':
            result = respond(deck, result, replies, finding(), max_repairs=1)
    assert result['quality_status'] == 'needs_revision'
    assert not result['repair_adopted'] and result['files'][0]['content_base64'] == deck
    assert result['final_sha256'] == result['source_sha256']


def test_wrong_replay_missing_render_and_incomplete_review_do_not_pass(deck, renderer, monkeypatch):
    first = ppt_review_pptx(deck)
    result = ppt_review_pptx(deck, [{'request_hash': '0' * 64, 'text': json.dumps(finding(False))}])
    assert result['quality_status'] != 'passed'
    result = respond(deck, first, [], {'pages': []})
    assert result['quality_status'] != 'passed'
    monkeypatch.setattr(visual, 'render_pages', lambda *_: [])
    result = ppt_review_pptx(deck)
    assert result['quality_status'] == 'unavailable' and result['files'][0]['content_base64'] == deck


def test_review_rejects_missing_screenshot_files(tmp_path):
    with pytest.raises(ValueError, match='actual nonempty'):
        visual.review_pages([tmp_path / 'not-produced.png'], lambda *_: json.dumps(finding(False)))


def test_model_cannot_erase_rendered_collision_or_reuse_another_versions_evidence(tmp_path):
    image = tmp_path / 'page-001.png'
    Image.new('RGB', (32, 18), 'white').save(image)
    evidence = {'source_sha256': 'a' * 64, 'pages': [{
        'page': 1, 'image_sha256': hashlib.sha256(image.read_bytes()).hexdigest(),
        'issues': [{'shape_ids': [2, 3], 'kind': 'rendered_text_overlap',
                    'problem': 'Rendered paragraph tail overlaps next paragraph', 'fix': 'Reflow both blocks'}],
    }]}
    (tmp_path / 'rendered-checks.json').write_text(json.dumps(evidence))

    def clear(*_):
        return '{"pages":[{"page":1,"issues":[]}]}'
    result = visual.review_pages([image], clear, source_sha256='a' * 64)
    assert result['status'] == 'needs_revision' and result['rendered_geometry_status'] == 'conflict'
    with pytest.raises(ValueError, match='different PPTX revision'):
        visual.review_pages([image], clear, source_sha256='b' * 64)
    Image.new('RGB', (32, 18), 'blue').save(image)
    with pytest.raises(ValueError, match='screenshot bytes'):
        visual.review_pages([image], clear, source_sha256='a' * 64)


def test_host_native_and_optional_adapter_use_identical_policy_and_budget(deck, renderer, tmp_path):
    from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview

    plan = {'moves': [{'page': 1, 'shape_id': 2, 'expected_box': [1, 1, 4, 1], 'box': [1, 2, 4, 1]}]}
    replies = [finding(), plan, finding(False)]
    direct_requests = []

    def host_model(system, prompt, images):
        direct_requests.append((system, prompt))
        return json.dumps(replies[len(direct_requests) - 1])

    source = tmp_path / 'source.pptx'
    source.write_bytes(base64.b64decode(deck))
    direct = DeliveryReview(source, tmp_path / 'host-native')
    native = direct.run(host_model)
    assert native['quality_status'] == 'passed'
    responses, remote_requests = [], []
    for reply in replies:
        pending = ppt_review_pptx(deck, responses)
        request = pending['generation_request']
        remote_requests.append((request['system_prompt'], request['user_prompt']))
        responses.append({'request_hash': request['request_hash'], 'text': json.dumps(reply)})
    remote = ppt_review_pptx(deck, responses)
    assert remote['quality_status'] == 'passed'
    assert remote['max_repairs'] == native['max_repairs'] == 2
    assert remote['final_sha256'] == native['final_sha256']
    assert direct_requests == remote_requests
    assert remote['changed_parts'] == native['changed_parts'] == ['ppt/slides/slide1.xml']


def test_adapter_cannot_expand_the_shared_repair_budget(deck, renderer):
    with pytest.raises(ValueError, match='max_repairs'):
        ppt_review_pptx(deck, max_repairs=3)
