import importlib.util
import json
from pathlib import Path
from unittest.mock import Mock

from PIL import Image
import pytest


@pytest.fixture(scope='module')
def stage():
    path = Path(__file__).resolve().parents[4] / 'workflows/ppt-workflow/runtime/scripts/run_stage.py'
    spec = importlib.util.spec_from_file_location('_test_ppt_source_grounding', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_outline_recovers_condition_cut_by_prompt_budget(stage, tmp_path):
    approval = 'Rollout approved'
    statement = approval + ' only for the pilot.'
    prefix = 'History. ' * 445
    raw = tmp_path / 'minutes.json'
    raw.write_text(json.dumps({'documents': [
        {'path': 'minutes.txt', 'text': prefix[:3999 - len(approval)] + '\n' + statement},
    ]}))
    (tmp_path / 'info_pack.json').write_text(json.dumps({'raw_document_excerpts': {
        'enabled': True, 'path': str(raw),
    }}))
    (tmp_path / 'task_pack.json').write_text('{"params":{"page_count":1}}')
    model = Mock(return_value=json.dumps({'pages': [{'title': 'Decision', 'decision_evidence': [
        {'source': 'minutes.txt', 'quote': approval},
    ]}]}))
    assert stage.cmd_outline(tmp_path, content_only=True, llm_call=model) == 0
    assert statement not in model.call_args.args[1]
    outline = json.loads((tmp_path / 'outline.json').read_text())
    assert outline['source_decisions'] == [{'source': 'minutes.txt', 'quote': statement}]


@pytest.mark.parametrize(('name', 'original', 'quote', 'expected'), [
    ('minutes.PDF', 'Rollout approved\nonly for the pilot. Next item.', 'Rollout approved',
     'Rollout approved\nonly for the pilot.'),
    ('minutes.pdf', 'Rollout approved\r\n  \r\nNext item', 'Rollout approved', 'Rollout approved'),
    ('status.csv', 'Alpha,approved,owner A\nBeta,deferred,owner B', 'Alpha,approved', 'Alpha,approved,owner A'),
])
def test_decision_evidence_preserves_pdf_continuations_and_record_boundaries(stage, name, original, quote, expected):
    page = {'decision_evidence': [{'source': name, 'quote': quote}]}
    assert stage._validate_decision_evidence([page], [(name, original)]) == [{'source': name, 'quote': expected}]


def test_table_citations_match_the_complete_number(stage):
    first = 'Table 1. Results\nGroup A 10 20'
    second = 'Table 1.2. Follow-up\nGroup B 30 40'
    docs = [{'path': 'source.txt', 'text': second}]
    assert stage.cited_table_excerpts('Use Table 1.', docs) == []
    docs[0]['text'] = first + '\n' + second
    evidence = stage.cited_table_excerpts('Compare Table 1 and 表 1．2。', docs)
    assert [(item['table'], item['excerpt']) for item in evidence] == [('1', first), ('1.2', second)]


def test_cited_table_keeps_rows_separated_from_caption_by_blank_lines(stage):
    table = 'Table 2: Pilot results\n\nGroup count rate\nPilot 10 20%'
    docs = [{'path': 'report.pdf', 'text': table + '\n\nTable 3: Follow-up\n\nThis is body text.'}]
    assert stage.cited_table_excerpts('Use Table 2.', docs) == [
        {'source': 'report.pdf', 'table': '2', 'excerpt': table},
    ]
    assert stage.cited_table_excerpts('Use Table 3.', docs) == []
    assert stage.cited_table_excerpts('Use Table 2.', docs, budget=len(table.splitlines()[0]) + 1) == []


@pytest.mark.parametrize('visual', [
    'Place material_01.png on the left without cropping it. Omit material_02.png.',
    '左侧放置 material_01.png，不要裁剪。不要使用 material_02.png。',
    'Exclude material_02.png and use material_01.png.',
    'Do not crop material_01.png.',
])
def test_image_binding_scopes_layout_constraints_to_their_clause(stage, visual):
    images = [{'reference_image_index': i, 'basename': f'material_{i + 1:02d}.png'} for i in range(2)]
    page = {'visual_hints': visual}
    stage._ensure_outline_reference_images([page], images)
    assert page['use_image'] == {'reference_image_index': 0}


def test_inherited_remote_image_requires_local_registration(stage, tmp_path):
    url = 'https://example.com/chart.png?signature=sample'
    entry = {'path': url, 'caption': f'Chart from {url}'}
    info = {'user_assets': {'reference_images': [entry]}}
    page = {'use_image': {'reference_image_index': 0}}
    with pytest.raises(ValueError, match='download and register') as error:
        stage._resolve_inherited_images(info, page, tmp_path, 1)
    assert url not in str(error.value)

    source = tmp_path / 'chart.png'
    Image.new('RGB', (10, 10), 'blue').save(source)
    info['user_assets']['reference_image_aliases'] = {url: source.name}
    bindings = stage._resolve_inherited_images(info, page, tmp_path, 1)
    query = '\n'.join(stage._foreground_image_prompt(bindings))
    assert url not in query
    assert '../images/page_001_inherited.png' in query
    assert (tmp_path / 'images/page_001_inherited.png').read_bytes() == source.read_bytes()


def test_generation_accepts_legacy_outline_with_image_flag(stage, tmp_path, monkeypatch):
    monkeypatch.setenv('PPT_PAGE_PROMPT_MODE', 'deterministic')
    for name, content in {
        'task_pack.json': {},
        'info_pack.json': {},
        'style_spec.json': {'palette': {'primary': '#2563EB'}},
        'outline.json': {'pages': [{'page_no': 1, 'title': 'Legacy outline', 'use_image': True}]},
        'asset_plan.json': {'pages': [{'page_no': 1, 'slots': []}]},
    }.items():
        (tmp_path / name).write_text(json.dumps(content))
    html = '<!doctype html><html><body><div class="wrapper"><h1>Legacy outline</h1></div></body></html>'
    model = Mock(return_value=html)
    assert stage.cmd_page_html(tmp_path, 1, llm_call=model) == 0
    assert model.call_count == 1
    assert (tmp_path / 'pages/page_001.html').is_file()
