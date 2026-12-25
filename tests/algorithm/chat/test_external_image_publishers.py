"""Exercise real pinned-package discovery and validation across the image adapter boundary."""
import base64
from io import BytesIO
import json
from pathlib import Path

import pytest
import yaml
from PIL import Image, ImageChops, ImageFont

from lazymind.chat.workflow.external_ppt_tools import ExternalToolError
from lazymind.chat.workflow.external_tools import (
    ExternalToolCallRequest, ExternalToolRequest, call_external_tool, list_external_tools, package_tree_hash,
)

ROOT = Path(__file__).resolve().parents[3] / 'workflows' / 'image-workflow-v2'


def request(step='classify_request', change=None, root=ROOT):
    files = {p.relative_to(root).as_posix(): p.read_bytes() for p in root.rglob('*')
             if p.is_file() and '__pycache__' not in p.parts}
    if change:
        change(files)
    digest = package_tree_hash(files)
    return {'workflow_id': root.name, 'revision_id': 'pinned', 'step_id': step,
            'tree_hash': digest, 'package': {'files': {
                name: base64.b64encode(value).decode() for name, value in files.items()}}}


def invoke(payload, name='classify_image_request', arguments=None, **context):
    return call_external_tool(ExternalToolCallRequest(
        **payload, tool_name=name, arguments=arguments or {'route': 'meme', 'rationale': 'Sticker pack.',
                                                           'delivery_mode': 'static'},
        trusted_context={'revision': 'pinned', 'step_id': payload['step_id'],
                         'launch_user_input': '制作3个静态表情包，文字为“春”“夏”“秋”。',
                         'current_user_input': '', 'source_count': 0, **context},
    ))['result']


def test_real_package_discovers_classifier_and_brief_publisher():
    for step, name in [('classify_request', 'classify_image_request'), ('meme_brief', 'save_validated_meme_brief')]:
        tools = list_external_tools(ExternalToolRequest(**request(step)))['tools']
        tool = next(tool for tool in tools if tool['name'] == name)
        assert tool['available']
        assert 'source_count' not in tool['input_schema']['properties']
        assert 'trusted_context' not in tool['input_schema']['properties']


@pytest.mark.parametrize('workflow, step', [
    ('image-workflow', 'enhance_image'),
    ('image-workflow-v2', 'caption_static'),
])
def test_static_caption_tool_delivers_a_rendered_png(workflow, step, tmp_path, monkeypatch):
    from lazymind.chat.engine.tools.infra import image_workflow_support

    payload = request(step, root=ROOT.parent / workflow)
    tools = list_external_tools(ExternalToolRequest(**payload))['tools']
    assert any(t['name'] == 'meme_add_caption' and t['available'] for t in tools)
    font = tmp_path / 'Fonts' / 'arial.ttf'
    font.parent.mkdir()
    font.write_bytes(ImageFont.load_default(size=16).path.getvalue())
    monkeypatch.setenv('WINDIR', str(tmp_path))
    monkeypatch.setattr(image_workflow_support, '_LATIN_FONT_CANDIDATES', ())
    source = BytesIO()
    base = Image.new('RGB', (400, 400), 'gray')
    base.save(source, 'PNG')
    args = {'content_base64': base64.b64encode(source.getvalue()).decode(), 'caption': 'Hello!'}
    result = call_external_tool(ExternalToolCallRequest(
        **payload, tool_name='meme_add_caption', arguments=args,
    ))['result']
    assert result['caption'] == 'Hello!'
    file, = result['files']
    with Image.open(BytesIO(base64.b64decode(file['content_base64']))) as image:
        assert image.format == 'PNG' and image.size == (400, 400)
        left, top, right, bottom = ImageChops.difference(image.convert('RGB'), base).getbbox()
        assert 60 <= left < right <= 340 and 300 <= top < bottom <= 372
    with pytest.raises(ExternalToolError, match='schema'):
        invoke(payload, 'meme_add_caption', {'image_url': '/etc/passwd', 'caption': 'Hello!'})


def test_classification_uses_bound_inputs_and_declared_slot():
    result = invoke(request(), source_count=1)
    assert result['route_plan']['has_upload'] is True
    assert result['route_plan']['route'] == 'meme'
    assert result['publication_outputs'] == [
        {'slot': 'route_plan', 'content_type': 'json', 'seq': 1, 'value': result['route_plan']},
    ]
    assert invoke(request())['route_plan']['has_upload'] is False


@pytest.mark.parametrize('arguments', [
    {'route': 'edit', 'rationale': 'Edit unbound source'},
    {'route': 'ordinary', 'rationale': 'New picture', 'delivery_mode': 'static'},
    {'route': 'meme', 'rationale': 'Pack', 'delivery_mode': 'static', 'source_count': 1},
])
def test_invalid_or_spoofed_classification_cannot_publish(arguments):
    with pytest.raises(ExternalToolError) as raised:
        invoke(request(), arguments=arguments)
    assert raised.value.code == 'INVALID_ARGUMENT'


def test_untrusted_binding_or_context_is_rejected():
    payload = request(change=lambda files: files.update({'scripts/external_image_tools.py': b'raise RuntimeError()'}))
    with pytest.raises(ExternalToolError, match='audited'):
        invoke(payload)
    with pytest.raises(ExternalToolError, match='Core-owned'):
        invoke(request(), revision='other-revision')
    with pytest.raises(ExternalToolError):
        call_external_tool(ExternalToolCallRequest(
            **request(), tool_name='classify_image_request', arguments={'route': 'meme', 'rationale': 'Pack'},
        ))


def test_step_allowlist_is_not_widened():
    def change(files):
        config = yaml.safe_load(files['workflow.yaml'])
        config['runtime']['execution']['steps']['classify_request']['tools'] = []
        files['workflow.yaml'] = yaml.safe_dump(config).encode()
    payload = request(change=change)
    assert list_external_tools(ExternalToolRequest(**payload))['tools'] == []
    with pytest.raises(ExternalToolError):
        invoke(payload)


def test_brief_publisher_preserves_count_and_exact_captions():
    brief = dict(delivery_mode='static', caption_mode='caption', caption_source='provided',
                 caption_review_status='approved', character_source='original', requested_count=3,
                 planned_count=3, allowed_count=12, count_status='compliant', requires_count_decision=False,
                 brief_status='approved', cost_profile={},
                 states=[{'state': str(i), 'caption': text} for i, text in enumerate(['春', '夏', '秋'])])
    payload = request('meme_brief')
    result = invoke(payload, 'save_validated_meme_brief', {'meme_brief_data': brief})
    assert result['validation']['state_count'] == 3
    assert result['publication_outputs'][0]['value'] == brief
    brief['states'].pop()
    with pytest.raises(ExternalToolError, match='Meme brief validation failed'):
        invoke(payload, 'save_validated_meme_brief', {'meme_brief_data': brief})


@pytest.mark.parametrize('separator', ['；', '\n'])
def test_confirmed_startup_json_is_not_counted_as_caption_text(separator):
    captions = ['收到', '马上安排', '搞定']
    launch = '制作研发协作橘猫主题的3个静态 PNG 表情包，中文文案按顺序为“收到”“马上安排”“搞定”。'
    launch += '\n\nConfirmed workflow parameters:\n' + json.dumps({
        'caption': separator.join(captions), 'image_count': '3', 'image_goal': '研发协作橘猫主题的静态 PNG 表情包',
    }, ensure_ascii=False)
    brief = dict(delivery_mode='static', caption_mode='caption', caption_source='provided',
                 caption_review_status='approved', character_source='original', requested_count=3,
                 planned_count=3, allowed_count=12, count_status='compliant', requires_count_decision=False,
                 brief_status='approved', cost_profile={},
                 states=[{'state': str(i), 'caption': text} for i, text in enumerate(captions)])
    payload = request('meme_brief')
    result = invoke(payload, 'save_validated_meme_brief', {'meme_brief_data': brief}, launch_user_input=launch)
    assert result['validation']['state_count'] == 3
    brief['states'][1]['caption'] = '马上处理'
    with pytest.raises(ExternalToolError, match='verbatim'):
        invoke(payload, 'save_validated_meme_brief', {'meme_brief_data': brief}, launch_user_input=launch)
