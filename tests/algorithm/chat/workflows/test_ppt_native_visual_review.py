"""Review final bytes before adoption and preserve a usable original fallback."""
import importlib.util
import json
from pathlib import Path

import pytest
from PIL import Image
from pptx import Presentation

from lazymind.chat.engine.tools.file_resources import pptx_visual_review as visual
from lazymind.chat.engine.tools.file_resources.pptx_template_fill import _inspect_page


def _png(path):
    Image.new('RGB', (32, 18), 'white').save(path)
    return path


@pytest.fixture
def tools():
    path = Path(__file__).resolve().parents[4] / 'workflows/ppt-workflow/scripts/tools.py'
    spec = importlib.util.spec_from_file_location('_test_ppt_visual_review', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_review_submits_pixels_in_batches_and_requires_all_page_findings(tmp_path):
    images = [tmp_path / f'{i}.png' for i in range(5)]
    for image in images:
        _png(image)
    calls = []

    def vision(system, prompt, paths):
        calls.append(paths)
        numbers = [1, 2, 3, 4] if len(calls) == 1 else [5]
        return json.dumps({'pages': [{'page': n, 'issues': []} for n in numbers]})

    assert visual.review_pages(images, vision)['status'] == 'passed'
    assert calls == [[str(p) for p in images[:4]], [str(images[4])]]
    with pytest.raises(ValueError, match='every requested page'):
        visual.review_pages(images[:1], lambda *_: '{"pages":[]}')


def _move_plan(prompt, y=None):
    payload = json.JSONDecoder().raw_decode(prompt)[0]
    shape = payload['layout'][0]['shapes'][0]
    box = list(shape['box'])
    box[1] = box[1] + .2 if y is None else y
    return json.dumps({'moves': [{'page': 1, 'shape_id': shape['shape_id'],
                                  'expected_box': shape['box'], 'box': box}]})


def _failure_receipt(error):
    return json.loads(str(error).split('; meta=', 1)[1])


def test_generator_reviews_then_publishes_verified_local_geometry_repair(tools, tmp_path, monkeypatch):
    source = tmp_path / 'source.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[1]).shapes.title.text = 'Original'
    prs.save(source)
    info = _inspect_page(source, 1)
    edits = [{'id': s['id'], 'expected_text': s['text'], 'action': 'replace', 'text': 'Approved content'}
             for s in info['slots']]
    monkeypatch.setattr(tools, '_resolve_template_file', lambda _: (source, source.name))
    monkeypatch.setattr(tools, '_conversation_root', lambda: tmp_path)
    monkeypatch.setattr(tools, '_native_image_assets', lambda _: {})
    monkeypatch.setattr(tools, '_material_vision_role', lambda: 'vlm')
    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: lambda: None)
    screenshot = _png(tmp_path / 'page-001.png')
    rendered_sources, published, received = [], [], []

    def render(source, _directory):
        rendered_sources.append(source)
        return [screenshot]

    def vision(system, prompt, images):
        received.append(images)
        assert not published
        if 'Repair only geometry' in system:
            return _move_plan(prompt)
        issues = [{'shape_ids': [2], 'problem': 'Text overlap', 'fix': 'Move the body down'}]
        return json.dumps({'pages': [{'page': 1, 'issues': issues if len(received) == 1 else []}]})

    monkeypatch.setattr(visual, 'render_pages', render)
    monkeypatch.setattr(tools, '_save_artifact', lambda **kw: published.append(kw) or {'ok': True})
    monkeypatch.setattr(tools, '_agent_vlm_call', vision)
    result = tools.ppt_fill_template(source.name, info['sha256'], edits=edits)
    assert result['visual_review']['status'] == 'passed'
    assert result['visual_review']['max_repairs'] == 2
    assert result['visual_validation'] == 'rendered_model_review'
    assert len(received) == 3 and len(rendered_sources) == 2
    assert len(published) == 1 and published[0]['value'] != str(rendered_sources[0])
    before, after = Presentation(rendered_sources[0]), Presentation(published[0]['value'])
    assert [s.text for s in before.slides[0].shapes] == [s.text for s in after.slides[0].shapes]
    assert before.slides[0].shapes.title.top != after.slides[0].shapes.title.top


def test_missing_vision_is_disclosed_without_inventing_a_review(tools, tmp_path, monkeypatch):
    screenshot = _png(tmp_path / 'page-001.png')
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[6])
    prs.save(tmp_path / 'deck.pptx')
    monkeypatch.setattr(visual, 'render_pages', lambda *_: [screenshot])
    monkeypatch.setattr(tools, '_material_vision_role', lambda: '')
    from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview
    result = DeliveryReview(tmp_path / 'deck.pptx', tmp_path, max_repairs=0).run(tools._native_pptx_vision)
    assert result['status'] == 'unavailable'
    assert result['screenshots'] == [str(screenshot)]
    assert 'vision' in result['reason']


def test_export_local_layout_repair_preserves_copy_notes_and_unaffected_pages(tools, tmp_path, monkeypatch):
    import hashlib
    from zipfile import ZipFile
    from pptx.util import Inches
    source = tmp_path / 'presentation.pptx'
    prs = Presentation()
    for number in (1, 2):
        slide = prs.slides.add_slide(prs.slide_layouts[6])
        slide.shapes.add_textbox(Inches(1), Inches(1), Inches(4), Inches(1)).text = f'Copy {number}'
        slide.notes_slide.notes_text_frame.text = f'Saved notes {number}'
    prs.save(source)
    pictures = [_png(tmp_path / f'page-{n:03d}.png') for n in (1, 2)]
    monkeypatch.setattr(visual, 'render_pages', lambda *_: pictures)
    monkeypatch.setattr(tools, '_material_vision_role', lambda: 'vlm')
    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: lambda: None)
    delivered, calls = [], []
    monkeypatch.setattr(tools, '_save_artifact', lambda **kw: delivered.append(kw) or {'ok': True})

    def model(system, prompt, images):
        calls.append(system)
        if 'Repair only geometry' in system:
            payload = json.JSONDecoder().raw_decode(prompt)[0]
            assert [page['page'] for page in payload['layout']] == [1]
            return json.dumps({'moves': [{
                'page': 1, 'shape_id': 2, 'expected_box': [1, 1, 4, 1], 'box': [1, 2, 4, 1],
            }]})
        return json.dumps({'pages': [{'page': number, 'issues': ([{
            'shape_ids': [2], 'problem': 'Text overlap', 'fix': 'Move the body down',
        }] if len(calls) == 1 and number == 1 else [])} for number in (1, 2)]})

    monkeypatch.setattr(tools, '_agent_vlm_call', model)
    result = tools._deliver_native_pptx(source, tmp_path, 'ppt_export_deck')
    assert result['quality_status'] == 'passed' and result['repair_adopted']
    assert result['cost']['model_requests'] == 3 and len(result['checks']) == 2
    final = Path(delivered[-1]['value'])
    assert result['final_sha256'] == hashlib.sha256(final.read_bytes()).hexdigest()
    with ZipFile(source) as old, ZipFile(final) as new:
        assert [name for name in old.namelist() if old.read(name) != new.read(name)] == ['ppt/slides/slide1.xml']


@pytest.mark.parametrize('failure', ['renderer', 'reviewer', 'invalid_repair', 'repair_publication'])
def test_quality_failure_keeps_fallback_but_rejects_successful_terminal(tools, tmp_path, monkeypatch, failure):
    from lazyllm.tools.agent.toolError import exception_failure
    from lazymind.chat.engine.subagent.runner import _terminal_tool_failure
    source = tmp_path / 'presentation.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[1]).shapes.title.text = 'Keep this content'
    prs.save(source)
    original = source.read_bytes()
    delivered, reviews = [], []

    def publish(**kwargs):
        if failure == 'repair_publication' and Path(kwargs['value']).name.startswith('accepted-'):
            raise RuntimeError('revision upload failed')
        delivered.append(kwargs)
        return {'ok': True}

    def render(*args):
        assert not delivered
        if failure == 'renderer':
            raise RuntimeError('renderer unavailable')
        return [_png(tmp_path / 'page.png')]

    def vision(system, prompt, images):
        if 'Repair only geometry' in system:
            return '{"parts":[]}' if failure == 'invalid_repair' else _move_plan(prompt)
        reviews.append(True)
        if failure == 'reviewer':
            raise RuntimeError('visual model timed out')
        issues = [{'shape_ids': [2], 'problem': 'overlap', 'fix': 'reflow'}]
        return json.dumps({'pages': [{'page': 1, 'issues': issues if len(reviews) == 1 else []}]})

    monkeypatch.setattr(tools, '_save_artifact', publish)
    monkeypatch.setattr(tools, '_material_vision_role', lambda: 'vlm')
    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: lambda: None)
    monkeypatch.setattr(visual, 'render_pages', render)
    monkeypatch.setattr(tools, '_agent_vlm_call', vision)
    with pytest.raises(tools.ToolExecutionError, match='PPTX_QUALITY_NOT_PASSED') as error:
        tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
    result = _failure_receipt(error.value)
    assert result['quality_status'] != 'passed' and result['delivery_preserved']
    assert len(delivered) == 1 and source.read_bytes() == original
    assert Path(delivered[0]['value']).read_bytes() == original
    event = {'tag': 'tool_results', 'tool_results': [{'name': 'ppt_fill_template',
             'result': exception_failure('ppt_fill_template', error.value)}]}
    assert _terminal_tool_failure(event, {'ppt_fill_template'}, include_reported_errors=True)


@pytest.mark.parametrize('stop', ['passed', 'budget', 'repeat', 'cycle', 'cancel', 'stale'])
def test_native_geometry_budget_and_recovery(tools, tmp_path, monkeypatch, stop):
    from lazymind.chat.engine.agent_runtime.cancellation import UserCancelledError
    source = tmp_path / 'presentation.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[1]).shapes.title.text = 'Content'
    prs.save(source)
    original, initial_y = source.read_bytes(), prs.slides[0].shapes.title.top / 914400
    delivered, repairs = [], []
    monkeypatch.setattr(tools, '_save_artifact', lambda **kw: delivered.append(kw) or {'ok': True})
    monkeypatch.setattr(tools, '_material_vision_role', lambda: 'vlm')
    picture = _png(tmp_path / 'page.png')
    monkeypatch.setattr(visual, 'render_pages', lambda *_: [picture])

    def cancel():
        if stop == 'cancel' and repairs:
            raise UserCancelledError('stopped by user')

    def model(system, prompt, images):
        if 'Repair only geometry' not in system:
            issues = [] if stop == 'passed' and len(repairs) == 2 else [
                {'shape_ids': [2], 'problem': 'overlap', 'fix': 'reflow'}]
            return json.dumps({'pages': [{'page': 1, 'issues': issues}]})
        repairs.append(prompt)
        if stop == 'stale':
            source.write_bytes(original + b'new revision')
        y = initial_y if stop == 'repeat' or (stop == 'cycle' and len(repairs) == 2) else None
        return _move_plan(prompt, y)

    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: cancel)
    monkeypatch.setattr(tools, '_agent_vlm_call', model)
    if stop == 'cancel':
        with pytest.raises(UserCancelledError):
            tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
        assert not delivered
        return
    if stop == 'passed':
        result = tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
        assert result['repairs'] == 2 and result['repair_adopted']
    else:
        with pytest.raises(tools.ToolExecutionError) as error:
            tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
        result = _failure_receipt(error.value)
        expected = {'budget': 'budget exhausted', 'repeat': 'no change',
                    'cycle': 'repeated', 'stale': 'changed'}[stop]
        assert expected in result['repair_error']
        assert not result['repair_adopted'] and Path(delivered[-1]['value']).read_bytes() == original
    assert len(delivered) == 1 and len(repairs) <= 2


@pytest.mark.parametrize('shape_ids', [[999], ['2'], [True], None])
def test_visual_review_rejects_uninspected_shape_ids(tmp_path, shape_ids):
    layout = [{'page': 1, 'shapes': [{'shape_id': 2}]}]
    response = {'pages': [{'page': 1, 'issues': [
        {'shape_ids': shape_ids, 'problem': 'overlap', 'fix': 'move'}]}]}
    with pytest.raises(ValueError, match='inspected shape_ids'):
        visual.review_pages([_png(tmp_path / 'page.png')], lambda *_: json.dumps(response), layout)


def test_missing_screenshot_cannot_count_as_passed_review(tmp_path):
    with pytest.raises(ValueError, match='actual nonempty'):
        visual.review_pages([tmp_path / 'not-produced.png'], lambda *_: '{"pages":[]}')
    with pytest.raises(ValueError, match='every slide'):
        visual.review_pages([], lambda *_: '{"pages":[]}')
    with pytest.raises(ValueError, match='every slide'):
        visual.review_pages([tmp_path / 'page.png'], lambda *_: '', [{'page': 1}, {'page': 2}])


def test_renderer_failure_does_not_lookup_or_call_a_model(tools, tmp_path, monkeypatch):
    source = tmp_path / 'source.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[6])
    prs.save(source)
    monkeypatch.setattr(visual, 'render_pages', lambda *_: (_ for _ in ()).throw(RuntimeError('no renderer')))
    monkeypatch.setattr(tools, '_material_vision_role', lambda: pytest.fail('model routing must follow rendering'))
    monkeypatch.setattr(tools, '_save_artifact', lambda **kw: {'ok': True})
    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: lambda: None)
    with pytest.raises(tools.ToolExecutionError) as error:
        tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
    assert _failure_receipt(error.value)['cost']['model_requests'] == 0


def test_publication_uses_frozen_reviewed_bytes_if_original_changes_after_review(tools, tmp_path, monkeypatch):
    import hashlib
    source = tmp_path / 'source.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[6])
    prs.save(source)
    original, reviewed, saved = source.read_bytes(), [], []
    image = _png(tmp_path / 'page.png')
    monkeypatch.setattr(visual, 'render_pages', lambda *_: [image])
    monkeypatch.setattr(tools, '_material_vision_role', lambda: 'vlm')
    monkeypatch.setattr(tools, '_save_artifact',
                        lambda **kw: saved.append(Path(kw['value']).read_bytes()) or {'ok': True})

    def model(*_):
        reviewed.append(True)
        return '{"pages":[{"page":1,"issues":[]}]}'

    def before_publication():
        if reviewed:
            source.write_bytes(b'concurrent later version')

    monkeypatch.setattr(tools, '_agent_vlm_call', model)
    monkeypatch.setattr(tools, '_ppt_cancel_check', lambda: before_publication)
    result = tools._deliver_native_pptx(source, tmp_path, 'ppt_fill_template')
    assert saved == [original]
    assert result['final_sha256'] == hashlib.sha256(original).hexdigest()


def test_native_visual_edits_cover_media_background_table_chart_and_theme(tmp_path):
    import base64
    import hashlib
    import io
    from zipfile import ZipFile
    from PIL import Image
    from pptx.chart.data import CategoryChartData
    from pptx.enum.chart import XL_CHART_TYPE
    from pptx.util import Inches
    from lazymind.chat.engine.tools.file_resources.pptx_visual_edit import apply_visual_edits, visual_source

    source, output = tmp_path / 'source.pptx', tmp_path / 'fixed.pptx'
    prs = Presentation()
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    slide.shapes.add_table(1, 1, Inches(1), Inches(1), Inches(2), Inches(1)).table.cell(0, 0).text = 'Sample'
    data = CategoryChartData()
    data.categories = ['A']
    data.add_series('Original label', [7])
    slide.shapes.add_chart(XL_CHART_TYPE.COLUMN_CLUSTERED, Inches(4), Inches(1), Inches(3), Inches(3), data)
    picture = io.BytesIO()
    Image.new('RGB', (20, 20), 'red').save(picture, 'PNG')
    picture.seek(0)
    slide.shapes.add_picture(picture, Inches(1), Inches(3))
    prs.save(source)
    original = source.read_bytes()
    parts = visual_source(source)['parts']
    slide_xml = parts['ppt/slides/slide1.xml'].replace('Sample', 'Readable table')
    slide_xml = slide_xml.replace('<p:spTree>', '<p:bg><p:bgPr><a:solidFill><a:srgbClr val="123456"/>'
                                  '</a:solidFill><a:effectLst/></p:bgPr></p:bg><p:spTree>')
    image = io.BytesIO()
    Image.new('RGB', (20, 20), 'blue').save(image, 'PNG')
    changes = [
        {'path': 'ppt/slides/slide1.xml', 'xml': slide_xml},
        {'path': 'ppt/charts/chart1.xml', 'xml': parts['ppt/charts/chart1.xml'].replace('Original label', 'New label')},
        {'path': 'ppt/theme/theme1.xml', 'xml': parts['ppt/theme/theme1.xml'].replace('Calibri', 'Arial')},
        {'path': 'ppt/media/image1.png', 'data_base64': base64.b64encode(image.getvalue()).decode()},
    ]
    result = apply_visual_edits(source, output, {'parts': changes},
                                source_sha256=hashlib.sha256(original).hexdigest())
    assert result['changed_parts'] == sorted(p['path'] for p in changes)
    edited = Presentation(output)
    assert edited.slides[0].shapes[0].table.cell(0, 0).text == 'Readable table'
    assert str(edited.slides[0].background.fill.fore_color.rgb) == '123456'
    assert edited.slides[0].shapes[1].chart.series[0].name == 'New label'
    assert edited.slides[0].shapes[1].chart.series[0].values == (7.0,)
    assert edited.slides[0].shapes[2].image.blob == image.getvalue()
    assert source.read_bytes() == original
    with ZipFile(source) as before, ZipFile(output) as after:
        for name in before.namelist():
            if name not in result['changed_parts']:
                assert before.read(name) == after.read(name)


@pytest.mark.parametrize('failure', ['xml', 'relationship', 'path', 'stale', 'empty', 'binary'])
def test_native_visual_edits_reject_invalid_packages_without_overwriting(tmp_path, failure):
    import hashlib
    from lazymind.chat.engine.tools.file_resources.pptx_visual_edit import apply_visual_edits, visual_source

    source, output = tmp_path / 'source.pptx', tmp_path / 'fixed.pptx'
    prs = Presentation()
    prs.slides.add_slide(prs.slide_layouts[1]).shapes.title.text = 'Content'
    prs.save(source)
    original = source.read_bytes()
    output.write_bytes(b'last usable candidate')
    parts = visual_source(source)['parts']
    change = {'path': 'ppt/slides/slide1.xml', 'xml': parts['ppt/slides/slide1.xml'].replace('Content', 'Updated')}
    if failure == 'xml':
        change['xml'] = '<broken>'
    elif failure == 'relationship':
        name = 'ppt/slides/_rels/slide1.xml.rels'
        change = {'path': name, 'xml': parts[name].replace('../slideLayouts/slideLayout2.xml', '../missing.xml')}
    elif failure == 'path':
        change['path'] = 'ppt/../../outside.xml'
    elif failure == 'empty':
        change['xml'] = parts['ppt/slides/slide1.xml']
    elif failure == 'binary':
        change = {'path': 'ppt/media/image1.png', 'data_base64': 'invalid!'}
    from lxml.etree import XMLSyntaxError
    with pytest.raises((ValueError, XMLSyntaxError)):
        apply_visual_edits(source, output, {'parts': [change]},
                           source_sha256='stale' if failure == 'stale' else hashlib.sha256(original).hexdigest())
    assert source.read_bytes() == original
    assert output.read_bytes() == b'last usable candidate'
