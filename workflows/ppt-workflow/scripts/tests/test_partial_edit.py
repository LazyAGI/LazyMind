import importlib.util
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.engine.tools.file_resources import ppt_html_operations


TOOLS_PATH = Path(__file__).resolve().parents[1] / 'tools.py'
SPEC = importlib.util.spec_from_file_location('ppt_workflow_tools_partial_edit_test', TOOLS_PATH)
TOOLS = importlib.util.module_from_spec(SPEC)
assert SPEC.loader is not None
SPEC.loader.exec_module(TOOLS)


def accept_suggested_styles(_system, prompt, **_kwargs):
    return json.dumps({'op': 'set_style', 'styles': json.loads(prompt)['suggested_styles']})


def test_clicked_font_edit_is_local_and_preserves_nested_text():
    html = '<main><div data-el="title"><span style="font-family:Old">标题</span><b>重点</b></div><p data-el="body">不修改</p></main>'
    with mock.patch.object(ppt_html_operations, 'available_font_families', return_value={'宋体', 'Arial'}), \
            mock.patch.object(TOOLS, 'available_font_families', return_value={'宋体', 'Arial'}), \
            mock.patch.object(TOOLS, '_agent_llm_call', return_value=
                              '{"op":"set_style","styles":{"font-family":"宋体"}}'):
        tree = TOOLS._HtmlTree(html)
        ops, old, new = TOOLS._single_selection_edit_ops('字体换成宋体', {'el': 'title'}, tree)
        assert old == new
        assert ops[0]['styles']['font-family'] == '"宋体"'
        target = TOOLS._resolve_el(tree, 'title', {})[0]
        updated = TOOLS._set_inline_styles(html, tree.nodes[target], ops[0]['styles'])
        assert updated.count('宋体') == 3
        assert updated.count('!important') == 3
        assert '<p data-el="body">不修改</p>' in updated
        assert '标题' in updated and '重点' in updated
        replaced = TOOLS._upsert_font_override(updated, 'Arial', 'all')
        assert '宋体' not in replaced
        assert 'font-family: &quot;Arial&quot; !important' in replaced


def test_clicked_unknown_font_returns_model_unavailable_result():
    import pytest
    with mock.patch.object(TOOLS, 'available_font_families', return_value={'Arial'}), \
            mock.patch.object(TOOLS, '_agent_llm_call', return_value=
                              '{"op":"font_unavailable","family":"不存在字体"}') as llm:
        with pytest.raises(ValueError, match='不可用'):
            TOOLS._single_selection_edit_ops('字体改为不存在字体', {'el': 'title'},
                                            TOOLS._HtmlTree('<h1 data-el="title">标题</h1>'))
        llm.assert_called_once()


@mock.patch.object(TOOLS, '_agent_llm_call', side_effect=accept_suggested_styles)
def test_clicked_typography_changes_all_requested_properties_without_rewriting_text(_llm):
    html = '<main><div data-el="title"><b><i><u>标题</u></i></b></div><p data-el="body">正文</p></main>'
    tree = TOOLS._HtmlTree(html)
    command = '字号改为 18pt，取消粗体，取消斜体，取消下划线，文字颜色改为 #123ABC'
    ops, old, new = TOOLS._single_selection_edit_ops(command, {'el': 'title'}, tree)
    assert old == new == '标题'
    assert ops[0]['styles'] == {'font-size': '18pt', 'font-weight': '400',
                               'font-style': 'normal', 'text-decoration': 'none', 'color': '#123ABC'}
    target = TOOLS._resolve_el(tree, 'title', {})[0]
    updated = TOOLS._set_inline_styles(html, tree.nodes[target], ops[0]['styles'])
    assert updated.count('font-style: normal !important') == 4
    assert updated.count('font-weight: 400 !important') == 4
    assert '<p data-el="body">正文</p>' in updated
    assert '18pt' in updated


def test_deck_body_format_preserves_titles_and_unrequested_styles():
    html = '<html><body><main><h1><span>标题</span></h1><p style="font-size:20pt;color:#123456">正文</p></main></body></html>'
    updated = TOOLS._apply_html_text_format(html, {'font-style': 'italic'}, 'body')
    assert '<h1><span>标题</span></h1>' in updated
    assert 'font-size: 20pt' in updated and 'color: #123456' in updated
    assert updated.count('font-style: italic') == 1


def test_main_chat_html_typography_publishes_only_requested_page(tmp_path):
    deck = tmp_path / 'deck'
    pages = deck / 'pages'
    pages.mkdir(parents=True)
    html = '<html><body><h1>Title</h1><p>Body</p></body></html>'
    for page in (1, 2):
        (pages / f'page_{page:03}.html').write_text(html)
    with mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck), \
         mock.patch.object(TOOLS, '_publish_pages_from_disk', return_value={'published_count': 1, 'failed_count': 0}) as publish:
        result = TOOLS.ppt_replace_deck_fonts(str(deck), pages=[1], text_scope='titles',
                                             font_size_pt=24, bold=True, italic=True, underline=False, text_color='#AA0000')
    assert result['pages'] == [1] and result['target_font'] is None
    updated = (pages / 'page_001.html').read_text()
    assert 'font-size: 24pt' in updated and 'font-weight: 700' in updated
    assert 'font-style: italic' in updated and 'text-decoration: none' in updated
    assert '<p>Body</p>' in updated
    assert (pages / 'page_002.html').read_text() == html
    assert not (deck / 'style_spec.json').exists()
    publish.assert_called_once_with(deck, [1], with_notes=True)


def test_html_typography_publication_failure_restores_files(tmp_path):
    import pytest
    deck = tmp_path / 'deck'
    pages = deck / 'pages'
    pages.mkdir(parents=True)
    path = pages / 'page_001.html'
    html = '<html><body><h1>Title</h1><p>Body</p></body></html>'
    path.write_text(html)
    with mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck), \
         mock.patch.object(TOOLS, '_publish_pages_from_disk', return_value={'published_count': 0, 'failed_count': 1}):
        with pytest.raises(ToolExecutionError, match='rolled back'):
            TOOLS.ppt_replace_deck_fonts(str(deck), italic=True)
    assert path.read_text() == html


PAGE_HTML = """<!DOCTYPE html>
<html><head><title>Old title</title></head><body>
<div class="wrapper"><div id="bg"></div><div id="ct">
  <h1 data-el="title">Old title</h1>
  <div data-el="bullet-1"><span>repeat</span><b>repeat</b></div>
</div></div></body></html>
"""

LEGACY_PAGE_HTML = """<!doctype html>
<html><head><title>Legacy title</title></head><body>
<main class="slide"><h1 data-el="title">Legacy title</h1></main>
</body></html>
"""

LEGACY_CARD_HTML = """<!doctype html>
<html><head><title>Cards</title><style>.cards{display:grid;grid-template-columns:repeat(2,1fr)}</style></head><body>
<main class="slide"><div class="cards">
  <div class="card"><h3 data-el="card-1-head">First</h3><p data-el="card-1-detail">First detail</p></div>
  <div class="card"><h3 data-el="card-2-head">Second</h3><p data-el="card-2-detail">Second detail</p></div>
</div></main></body></html>
"""

NESTED_TITLE_HTML = """<!doctype html>
<html><head><title>Game report</title></head><body>
<main class="slide"><section data-el="title">
  <span>2025 年度报告</span><h1>2025游戏行业趋势</h1><p>全球市场洞察</p>
</section></main></body></html>
"""

DUPLICATE_TITLE_HTML = """<!doctype html>
<html><head><title>Game report</title></head><body>
<main class="slide">
  <div class="page-label" data-el="title">CYBERPUNK 2077</div>
  <h1 class="main-title" data-el="title"><span>赛博朋克</span>2077</h1>
</main></body></html>
"""

MISSION_LIST_HTML = """<!doctype html>
<html><head><title>Mission briefing</title><style>.mission{color:red}</style><script>ignoreMe()</script></head><body>
<main class="slide"><section class="mission-list">
  <div class="mission" data-el="mission-1" data-group="missions"><b data-el="mission-1-number">01</b><div><h3 data-el="mission-1-title">夜之城</h3><p data-el="mission-1-detail">霓虹与钢铁的交响</p></div></div>
  <div class="mission" data-el="mission-2" data-group="missions"><b data-el="mission-2-number">02</b><div><h3 data-el="mission-2-title">V的传说</h3><p data-el="mission-2-detail">街头小子、合同佣兵</p></div></div>
  <div class="mission" data-el="mission-3" data-group="missions"><b data-el="mission-3-number">03</b><div><h3 data-el="mission-3-title">开放世界</h3><p data-el="mission-3-detail">任务与自由交织</p></div></div>
</section></main></body></html>
"""

COMPOUND_CARD_HTML = """<!doctype html>
<html><head><title>春节习俗</title></head><body>
<main class="slide"><article class="bullet bullet-a" data-el="bullet-1">
  <h3>团圆过大年</h3>
  <p>春节是一家人团聚的日子，亲人们围坐一起，迎接新一年的好运与祝福。</p>
</article></main></body></html>
"""

LEGACY_VISUAL_HTML = """<!doctype html>
<html><head><title>Infrastructure</title></head><body>
<main class="slide"><h1 data-el="title">AI Infrastructure</h1>
  <div class="art-zone"><svg aria-label="X/Y chart"><text>X</text><text>Y</text></svg></div>
</main></body></html>
"""

RASTER_PROXY_HTML = """<!doctype html>
<html><head><title>北京故宫</title></head><body>
<main class="slide wrapper"><div id="bg"><img alt="exact render"></div><div id="ct">
  <div data-el="text-4" data-group="slide-1-text"
       data-lazymind-ppt-proxy="true" data-lazymind-proxy-cover="#F5EEDF"
       style="position:absolute;left:95px;top:650px;width:637.5px;height:115px;opacity:0;background:#F5EEDF">北京故宫</div>
</div></main></body></html>
"""


def make_deck(root: Path) -> tuple[Path, Path]:
    deck = root / 'deck'
    pages = deck / 'pages'
    pages.mkdir(parents=True)
    (deck / 'task_pack.json').write_text('{}', encoding='utf-8')
    (deck / 'info_pack.json').write_text('{}', encoding='utf-8')
    (deck / 'outline.json').write_text(json.dumps({
        'pages': [{
            'page_no': 1,
            'title': 'Old title',
            'bullets': [{'head': 'repeat', 'detail': 'detail'}],
        }],
    }), encoding='utf-8')
    page = pages / 'page_001.html'
    page.write_text(PAGE_HTML, encoding='utf-8')
    return deck, page


class DeckInitializationTests(unittest.TestCase):
    def setUp(self):
        workspace = tempfile.TemporaryDirectory()
        self.addCleanup(workspace.cleanup)
        self.root = Path(workspace.name)
        root_patch = mock.patch.object(TOOLS, '_conversation_root', return_value=self.root)
        root_patch.start()
        self.addCleanup(root_patch.stop)
        for name in ('deck-without-images', 'deck-with-backgrounds'):
            deck = self.root / name
            deck.mkdir()
            for filename in ('task_pack.json', 'info_pack.json', 'style_spec.json', 'outline.json'):
                (deck / filename).write_text('{}', encoding='utf-8')

    def test_deck_outline_markdown_has_one_description_per_page(self):
        markdown = TOOLS._format_deck_outline_markdown({
            'title': '季度经营复盘',
            'pages': [
                {'page_no': 1, 'title': '封面', 'narrative': '建立汇报主题与基调'},
                {'page_no': 2, 'title': '核心指标', 'subtitle': '说明收入与利润变化'},
            ],
        })

        self.assertIn('# 季度经营复盘', markdown)
        self.assertIn('## 封面', markdown)
        self.assertIn('页面描述：建立汇报主题与基调', markdown)
        self.assertIn('## 核心指标', markdown)
        self.assertIn('页面描述：说明收入与利润变化', markdown)

    def test_page_count_is_not_capped_at_twelve(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with mock.patch.object(TOOLS, '_conversation_root', return_value=root):
                result = TOOLS.ppt_init_deck(
                    user_query='生成一份季度汇报',
                    page_count=25,
                )

            self.assertEqual(result['page_count'], 25)
            task_pack = json.loads(
                (Path(result['deck_dir']) / 'task_pack.json').read_text(encoding='utf-8'),
            )
            self.assertEqual(task_pack['params']['page_count'], 25)

    def test_attach_material_images_is_successful_noop_for_empty_pool(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            with (
                mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck),
                mock.patch.object(
                    TOOLS,
                    '_attach_material_images_to_deck',
                    return_value={
                        'attached': 0,
                        'reference_images': [],
                        'captions': {},
                    },
                ),
            ):
                result = TOOLS.ppt_attach_material_images(str(deck))

        self.assertEqual(result['attached'], 0)
        self.assertEqual(result['reference_image_count'], 0)
        self.assertIn('continuing', result['note'])

    def test_find_deck_exposes_media_inventory_for_followup_chat_edits(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            deck = root / 'ppt_decks' / 'deck'
            deck.mkdir(parents=True)
            image_path = deck / 'images/material_01.png'
            image_path.parent.mkdir()
            image_path.write_bytes(b'image')
            (deck / 'task_pack.json').write_text(json.dumps({
                'deck_id': 'deck-1',
                'params': {'page_count': 3},
            }), encoding='utf-8')
            (deck / 'info_pack.json').write_text(json.dumps({
                'user_assets': {
                    'reference_images': [str(image_path)],
                    'reference_image_captions': {str(image_path): '产品照片'},
                },
            }), encoding='utf-8')
            (deck / 'background_images.json').write_text(json.dumps({
                'enabled': True,
                'pages': [{'page_no': 2, 'local_path': 'images/bg.png'}],
            }), encoding='utf-8')

            with mock.patch.object(TOOLS, '_conversation_root', return_value=root):
                result = TOOLS.ppt_find_deck()

            self.assertEqual(result['page_count'], 3)
            self.assertEqual(result['background_pages'], [2])
            self.assertEqual(result['reference_images'], [{
                'reference_image_index': 0,
                'basename': 'material_01.png',
                'caption': '产品照片',
            }])

    def test_build_outline_continues_when_no_material_images_exist(self):
        with mock.patch.object(TOOLS, '_attach_material_images_to_deck', return_value={'attached': 0}), \
             mock.patch.object(TOOLS, '_save_artifact', return_value={'ok': True}), \
             mock.patch.object(TOOLS, 'ppt_run_stage') as generate:
            result = TOOLS.ppt_build_outline(
                user_query='生成四页无图汇报', page_count=4,
                outline_markdown='\n\n'.join(f'## Page {n}\nApproved content' for n in range(1, 5)),
            )
        generate.assert_not_called()
        self.assertEqual(result['material_images_attached'], 0)
        self.assertTrue(result['deck_outline_published'])
        self.assertEqual(result['next_step'], 'plan_page_prompts')

    def test_build_outline_preserves_enabled_backgrounds_without_generating_them(self):
        with mock.patch.object(TOOLS, '_attach_material_images_to_deck', return_value={'attached': 0}), \
             mock.patch.object(TOOLS, '_save_artifact', return_value={'ok': True}), \
             mock.patch.object(TOOLS, 'ppt_run_stage') as stages, \
             mock.patch.object(TOOLS, 'ppt_generate_background_images') as generate:
            result = TOOLS.ppt_build_outline(
                user_query='生成三页汇报并启用底图', page_count=3,
                outline_markdown='\n\n'.join(f'## Page {n}\nApproved content' for n in range(1, 4)),
                generate_background_images=True,
            )
        stages.assert_not_called()
        generate.assert_not_called()
        self.assertTrue(result['background_images_enabled'])
        self.assertEqual(result['next_step'], 'plan_page_prompts')

    def test_build_outline_reuses_deck_prepared_by_background_steps(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp) / 'deck'
            deck.mkdir()
            (deck / 'task_pack.json').write_text(json.dumps({
                'deck_id': 'prepared-deck',
                'ppt_mode': 'fast',
                'params': {'page_count': 3},
            }), encoding='utf-8')
            for filename in ('info_pack.json', 'style_spec.json', 'outline.json'):
                (deck / filename).write_text('{}', encoding='utf-8')
            (deck / 'background_prompts.json').write_text('{}', encoding='utf-8')
            (deck / 'background_images.json').write_text('{}', encoding='utf-8')

            with mock.patch.object(
                TOOLS, '_resolve_deck_dir', return_value=deck,
            ), mock.patch.object(
                TOOLS, '_attach_material_images_to_deck',
                return_value={'attached': 0, 'reference_images': []},
            ), mock.patch.object(
                TOOLS, 'ppt_init_deck',
            ) as init, mock.patch.object(
                TOOLS, 'ppt_run_stage', return_value={'status': 'ok', 'pages': 3},
            ), mock.patch.object(
                TOOLS, '_save_artifact', return_value={'ok': True},
            ):
                result = TOOLS.ppt_build_outline(
                    user_query='三页汇报',
                    outline_markdown='\n\n'.join(f'## Page {n}\nApproved content' for n in range(1, 4)),
                    page_count=3,
                    deck_dir=str(deck),
                    generate_background_images=True,
                )

            init.assert_not_called()
            self.assertEqual(result['deck_id'], 'prepared-deck')
            self.assertEqual(Path(result['deck_dir']).resolve(), deck.resolve())
            self.assertTrue((deck / 'background_prompts.json').exists())
            self.assertTrue((deck / 'background_images.json').exists())


class WholePageInsertionTests(unittest.TestCase):
    def _four_page_deck(self, root: Path) -> Path:
        deck = root / 'deck'
        (deck / 'pages').mkdir(parents=True)
        (deck / 'images').mkdir()
        (deck / 'screenshots').mkdir()
        (deck / 'outline.json').write_text(json.dumps({
            'topic': '季度汇报',
            'page_count': 4,
            'pages': [
                {'page_no': page, 'page_kind': 'content', 'title': f'Old {page}'}
                for page in range(1, 5)
            ],
        }), encoding='utf-8')
        (deck / 'asset_plan.json').write_text(json.dumps({
            'pages': [{
                'page_no': page,
                'slots': [{'id': f'keep-{page}'}],
            } for page in range(1, 5)],
        }), encoding='utf-8')
        (deck / 'task_pack.json').write_text(json.dumps({
            'params': {'page_count': 4},
        }), encoding='utf-8')
        (deck / 'background_prompts.json').write_text(json.dumps({
            'pages': [
                {'page_no': page, 'prompt': f'prompt {page}'} for page in range(1, 5)
            ],
        }), encoding='utf-8')
        (deck / 'background_images.json').write_text(json.dumps({
            'enabled': True,
            'pages': [{
                'page_no': page,
                'local_path': f'images/page_{page:03d}_background.png',
            } for page in range(1, 5)],
        }), encoding='utf-8')
        for page in range(1, 5):
            (deck / 'pages' / f'page_{page:03d}.html').write_text(
                f'<html><style>#bg{{background:url(../images/page_{page:03d}_background.png)}}</style>'
                f'<body>Old {page}</body></html>',
                encoding='utf-8',
            )
            (deck / 'images' / f'page_{page:03d}_background.png').write_bytes(
                f'image-{page}'.encode(),
            )
        return deck

    def test_prepare_insertion_opens_one_gap_and_retry_is_idempotent(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = self._four_page_deck(Path(tmp))
            page = {
                'title': 'Inserted',
                'page_kind': 'content',
                'bullets': [{'head': 'Only new content', 'detail': 'detail'}],
            }

            first = TOOLS._prepare_page_insertion(
                deck, 4, page, background_enabled=True,
            )
            retry = TOOLS._prepare_page_insertion(
                deck, 4, page, background_enabled=True,
            )

            outline = json.loads((deck / 'outline.json').read_text(encoding='utf-8'))
            self.assertEqual(
                [(entry['page_no'], entry['title']) for entry in outline['pages']],
                [(1, 'Old 1'), (2, 'Old 2'), (3, 'Old 3'), (4, 'Inserted'), (5, 'Old 4')],
            )
            self.assertFalse(first['reused_pending_insertion'])
            self.assertTrue(retry['reused_pending_insertion'])
            self.assertFalse((deck / 'pages/page_004.html').exists())
            moved_html = (deck / 'pages/page_005.html').read_text(encoding='utf-8')
            self.assertIn('page_005_background.png', moved_html)
            self.assertEqual(
                (deck / 'images/page_005_background.png').read_bytes(), b'image-4',
            )
            prompts = json.loads(
                (deck / 'background_prompts.json').read_text(encoding='utf-8'),
            )
            self.assertEqual(
                [entry['page_no'] for entry in prompts['pages']], [1, 2, 3, 5],
            )
            backgrounds = json.loads(
                (deck / 'background_images.json').read_text(encoding='utf-8'),
            )
            self.assertEqual(
                [entry['page_no'] for entry in backgrounds['pages']], [1, 2, 3, 5],
            )
            self.assertEqual(
                backgrounds['pages'][-1]['local_path'],
                'images/page_005_background.png',
            )
            task_pack = json.loads((deck / 'task_pack.json').read_text(encoding='utf-8'))
            self.assertEqual(task_pack['params']['page_count'], 5)
            asset_plan = json.loads((deck / 'asset_plan.json').read_text(encoding='utf-8'))
            self.assertEqual(
                [(entry['page_no'], entry['slots']) for entry in asset_plan['pages']],
                [
                    (1, [{'id': 'keep-1'}]),
                    (2, [{'id': 'keep-2'}]),
                    (3, [{'id': 'keep-3'}]),
                    (4, []),
                    (5, [{'id': 'keep-4'}]),
                ],
            )

    def test_page_prompt_body_has_no_positional_page_header(self):
        brief = TOOLS._format_slide_outline_brief({
            'page_no': 4,
            'page_kind': 'content',
            'title': 'Inserted',
            'bullets': [{'head': 'A', 'detail': 'B'}],
        })

        self.assertNotRegex(brief, r'第\s*4\s*页')
        self.assertTrue(brief.startswith('页面类型：content\n标题：Inserted'))

    def test_inserted_page_normalizes_boolean_media_flags(self):
        page = TOOLS._parse_inserted_outline_page({
            'title': 'Inserted',
            'use_image': True,
            'use_table': False,
        })

        self.assertIsNone(page['use_image'])
        self.assertIsNone(page['use_table'])

    def test_full_generate_tool_honors_pending_single_page_insertion(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = self._four_page_deck(Path(tmp))
            TOOLS._prepare_page_insertion(
                deck,
                4,
                {
                    'title': 'Inserted',
                    'page_kind': 'content',
                    'bullets': [{'head': 'Only new content', 'detail': 'detail'}],
                },
                background_enabled=True,
            )
            stage_result = {
                'status': 'ok',
                'auto_published': True,
                'published': {
                    'page': 4,
                    'ok': True,
                    'title_hint': 'Inserted',
                    'bytes': 100,
                },
            }

            with mock.patch.object(
                TOOLS, '_resolve_deck_dir', return_value=deck,
            ), mock.patch.object(
                TOOLS, '_prepare_deferred_outline',
            ) as sync, mock.patch.object(
                TOOLS, 'ppt_run_stage', return_value=stage_result,
            ) as run_stage:
                result = TOOLS.ppt_generate_pages(str(deck), concurrency=8)

            sync.assert_not_called()
            run_stage.assert_called_once_with(
                str(deck.resolve()),
                stage='page-html',
                page=4,
                insert_before=4,
            )
            self.assertEqual(result['mode'], 'incremental-insertion')
            self.assertEqual(result['inserted_page'], 4)
            self.assertEqual(result['page_count'], 5)
            self.assertEqual(result['published_count'], 1)
            outline = json.loads((deck / 'outline.json').read_text(encoding='utf-8'))
            self.assertEqual(
                [page['title'] for page in outline['pages']],
                ['Old 1', 'Old 2', 'Old 3', 'Inserted', 'Old 4'],
            )


class PartialEditTests(unittest.TestCase):
    def test_model_envelope_content_keeps_real_newlines_and_literal_escapes(self):
        html = '<html>\n<style>\n.wrapper { width:1600px; }\n</style>\n<script>const s="\\n";</script></html>'
        model = mock.Mock()
        model.share.return_value = mock.Mock(return_value={
            'content': html, 'reasoning_content': 'private', 'tool_calls': [],
        })
        lazyllm_module = mock.Mock()
        lazyllm_module.AutoModel.return_value = model
        with mock.patch.dict('sys.modules', {'lazyllm': lazyllm_module}):
            self.assertEqual(TOOLS._agent_llm_call('system', 'user'), html)
        self.assertEqual(TOOLS._model_response_text({'content': [
            {'type': 'reasoning', 'text': 'private'},
            {'type': 'text', 'text': 'first\n'},
            {'type': 'output_text', 'text': 'second'},
        ]}), 'first\nsecond')
        self.assertEqual(TOOLS._model_response_text({'reasoning_content': 'private'}), '')

    def test_agent_llm_call_propagates_default_and_explicit_timeout(self):
        model = mock.Mock()
        shared = mock.Mock(return_value='generated')
        model.share.return_value = shared
        lazyllm_module = mock.Mock()
        lazyllm_module.AutoModel.return_value = model
        components_module = mock.Mock()
        components_module.ChatPrompter.return_value = object()

        with mock.patch.dict(
            'sys.modules',
            {'lazyllm': lazyllm_module, 'lazyllm.components': components_module},
        ), mock.patch.dict(
            TOOLS.os.environ, {'LAZYMIND_PPT_LLM_TIMEOUT': '90'}, clear=False,
        ):
            self.assertEqual(TOOLS._agent_llm_call('system', 'user'), 'generated')
            self.assertEqual(
                TOOLS._agent_llm_call('system', 'user', timeout=75),
                'generated',
            )

        self.assertEqual(
            shared.call_args_list[0],
            mock.call('user', timeout=90.0, max_retries=1, call_control=mock.ANY),
        )
        self.assertEqual(
            shared.call_args_list[1],
            mock.call('user', timeout=75.0, max_retries=1, call_control=mock.ANY),
        )
        self.assertTrue(all(callable(call.kwargs['call_control'].cancel_check) for call in shared.call_args_list))
        self.assertEqual(model.share.call_count, 2)
        self.assertTrue(all(
            call.kwargs['stream'] is True for call in model.share.call_args_list
        ))

    def test_add_item_below_clones_structure_and_assigns_fresh_ids(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'mission-3-title',
            'selected_text': '开放世界',
        }
        model_output = json.dumps({
            'op': 'insert_sibling',
            'values': ['04', '义体改造', '打造专属战斗风格'],
        }, ensure_ascii=False)
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=model_output) as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '后面加一条', selection, TOOLS._HtmlTree(MISSION_LIST_HTML),
            )

        self.assertEqual(ops, [{
            'op': 'insert_sibling',
            'el': 'mission-3-title',
            'scope': 'item',
            'position': 'after',
            'values': ['04', '义体改造', '打造专属战斗风格'],
        }])
        self.assertEqual(old_text, '开放世界')
        self.assertEqual(new_text, '04 / 义体改造 / 打造专属战斗风格')
        self.assertEqual(llm.call_args.kwargs['request_name'], 'ppt-selection-insert')
        request = json.loads(llm.call_args.args[1])
        self.assertIn('<title>Mission briefing</title>', request['current_page_html'])
        self.assertIn('夜之城', request['current_page_html'])
        self.assertIn('V的传说', request['current_page_html'])
        self.assertNotIn('.mission{color:red}', request['current_page_html'])
        self.assertNotIn('ignoreMe()', request['current_page_html'])

        edited, applied, notes, removed = TOOLS._apply_html_ops(MISSION_LIST_HTML, ops)
        TOOLS._validate_local_html_edit(MISSION_LIST_HTML, edited)
        self.assertLess(edited.index('mission-3-detail'), edited.index('mission-4'))
        self.assertIn('data-el="mission-4-number">04</b>', edited)
        self.assertIn('data-el="mission-4-title">义体改造</h3>', edited)
        self.assertIn('data-el="mission-4-detail">打造专属战斗风格</p>', edited)
        self.assertEqual(edited.count('data-group="missions"'), 4)
        self.assertEqual(len(applied), 1)
        self.assertTrue(notes)
        self.assertEqual(removed, [])

    def test_unmatched_instruction_can_insert_before_or_after_selected_item(self):
        for instruction, position in [('跟在它后头再来一个讲早睡的', 'after'),
                                      ('在它前头摆一个关于休息的', 'before')]:
            with self.subTest(instruction=instruction), mock.patch.object(
                TOOLS, '_agent_llm_call', return_value=json.dumps({
                    'op': 'insert_sibling', 'position': position,
                    'el': 'mission-1',  # Model cannot redirect the selected target.
                    'values': ['04', '早点休息', '十一点前入睡'],
                }, ensure_ascii=False),
            ) as llm:
                ops, _, _ = TOOLS._selection_edit_ops(
                    instruction, {'el': 'mission-3-title', 'selected_text': '开放世界'},
                    TOOLS._HtmlTree(MISSION_LIST_HTML),
                )
                self.assertEqual(llm.call_args.kwargs['request_name'], 'ppt-selection-edit')
                prompt = json.loads(llm.call_args.args[1])
                self.assertIn('insert_sibling', [op['op'] for op in prompt['allowed_operations']])
                self.assertEqual(len(prompt['selected_item']['text_segments_in_order']), 3)
                self.assertNotIn('ignoreMe()', prompt['current_page_html'])
                self.assertEqual(ops[0]['el'], 'mission-3-title')
                self.assertEqual(ops[0]['position'], position)
                edited, applied, _, _ = TOOLS._apply_html_ops(MISSION_LIST_HTML, ops)
                TOOLS._validate_local_html_edit(MISSION_LIST_HTML, edited)
                self.assertIn('早点休息', edited)
                self.assertIn('开放世界', edited)
                self.assertEqual(len(applied), 1)

    def test_unmatched_instruction_can_delete_without_rewriting(self):
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value='{"op":"delete_node"}') as llm:
            ops, _, new_text = TOOLS._selection_edit_ops(
                '这一项不要了', {'el': 'mission-3-title'}, TOOLS._HtmlTree(MISSION_LIST_HTML),
            )
        llm.assert_called_once()
        edited, _, _, _ = TOOLS._apply_html_ops(MISSION_LIST_HTML, ops)
        self.assertNotIn('开放世界', edited)
        self.assertIn('夜之城', edited)
        self.assertEqual(new_text, '')

    def test_model_insertion_rejects_invalid_shape_or_position(self):
        for plan in [
            {'op': 'insert_sibling', 'position': 'after', 'values': ['one']},
            {'op': 'insert_sibling', 'position': 'elsewhere', 'values': ['a', 'b', 'c']},
            {'op': 'insert_sibling', 'position': 'after', 'values': ['a', {}, 'c']},
        ]:
            with self.subTest(plan=plan), mock.patch.object(
                TOOLS, '_agent_llm_call', return_value=json.dumps(plan),
            ), self.assertRaises(ValueError):
                TOOLS._selection_edit_ops(
                    '跟在它后头再来一个', {'el': 'mission-3-title'},
                    TOOLS._HtmlTree(MISSION_LIST_HTML),
                )

    def test_insert_rejects_wrong_text_segment_count(self):
        with self.assertRaisesRegex(ValueError, 'expected 3, got 1'):
            TOOLS._apply_html_ops(MISSION_LIST_HTML, [{
                'op': 'insert_sibling',
                'el': 'mission-3',
                'scope': 'item',
                'position': 'after',
                'values': ['04'],
            }])

    def test_selection_occurrence_disambiguates_duplicate_data_el(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'title',
            'index': 2,
            'selected_text': '赛博朋克2077',
        }
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
                'op': 'replace_text', 'value': '赛博朋克2077游戏介绍',
        })) as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '改为赛博朋克2077游戏介绍',
                selection,
                TOOLS._HtmlTree(DUPLICATE_TITLE_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'replace_text',
            'el': 'title',
            'index': 2,
            'value': '赛博朋克2077游戏介绍',
            'scope': 'element',
        }])
        self.assertIn('赛博朋克', old_text)
        self.assertEqual(new_text, '赛博朋克2077游戏介绍')
        llm.assert_called_once()

        edited, _applied, _notes, _removed = TOOLS._apply_html_ops(
            DUPLICATE_TITLE_HTML, ops,
        )
        self.assertIn('data-el="title">CYBERPUNK 2077</div>', edited)
        self.assertIn(
            'data-el="title">赛博朋克2077游戏介绍</h1>', edited,
        )
        self.assertNotIn('赛博朋克2077游戏介绍2077', edited)

    def test_duplicate_data_el_without_occurrence_remains_rejected(self):
        with self.assertRaisesRegex(ValueError, 'is not unique'):
            TOOLS._selection_edit_ops(
                '改为赛博朋克2077游戏介绍',
                {'type': 'ppt_html', 'page': 1, 'el': 'title'},
                TOOLS._HtmlTree(DUPLICATE_TITLE_HTML),
            )

    @mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
        'op': 'replace_text', 'value': '赛博朋克2077游戏介绍',
    }))
    def test_duplicate_selection_preview_preserves_occurrence_index(self, _llm):
        with tempfile.TemporaryDirectory() as tmp:
            encoded = TOOLS.base64.b64encode(
                DUPLICATE_TITLE_HTML.encode('utf-8'),
            ).decode('ascii')
            artifact = {'path': f'data:text/plain;base64,{encoded}', 'type': 'text'}
            preview = TOOLS.ppt_preview_selection_edit(
                artifact=artifact,
                instruction='改为赛博朋克2077游戏介绍',
                selection={
                    'type': 'ppt_html', 'page': 1, 'el': 'title', 'index': 2,
                    'selected_text': '赛博朋克2077',
                },
                artifact_store=tmp,
                slot='preview_html',
            )

        self.assertEqual(preview['target']['index'], 2)
        self.assertEqual(preview['target']['block_type'], 'h1')
        self.assertIn('CYBERPUNK 2077', preview['candidate_html'])
        self.assertIn('赛博朋克2077游戏介绍', preview['candidate_html'])

    def test_delete_this_item_removes_legacy_outer_card(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'card-1-head',
        }
        with mock.patch.object(TOOLS, '_agent_llm_call') as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '删除这一条', selection, TOOLS._HtmlTree(LEGACY_CARD_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'delete_node',
            'el': 'card-1-head',
            'scope': 'item',
        }])
        self.assertIn('First detail', old_text)
        self.assertEqual(new_text, '')
        llm.assert_not_called()

        edited, _applied, notes, removed = TOOLS._apply_html_ops(LEGACY_CARD_HTML, ops)
        TOOLS._validate_local_html_edit(LEGACY_CARD_HTML, edited)
        self.assertNotIn('class="card"><h3 data-el="card-1-head"', edited)
        self.assertNotIn('First detail', edited)
        self.assertIn('card-2-head', edited)
        self.assertIn('Second detail', edited)
        self.assertIn('First detail', removed[0])
        self.assertIn('grid tracks reduced 2 -> 1', notes)

    @mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
        'op': 'replace_text', 'value': 'Legacy edited',
    }))
    def test_legacy_data_uri_artifact_can_preview_and_persist(self, _llm):
        with tempfile.TemporaryDirectory() as tmp:
            encoded = TOOLS.base64.b64encode(LEGACY_PAGE_HTML.encode('utf-8')).decode('ascii')
            artifact = {'path': f'data:text/plain;base64,{encoded}', 'type': 'text'}
            preview = TOOLS.ppt_preview_selection_edit(
                artifact=artifact,
                instruction='修改标题成 Legacy edited',
                selection={'type': 'ppt_html', 'page': 1, 'el': 'title'},
                artifact_store=tmp,
                slot='preview_html',
            )
            self.assertIn('Legacy edited', preview['candidate_html'])
            manifest = json.loads((
                Path(tmp) / 'ppt-selection-actions' / f"{preview['commit']['token']}.json"
            ).read_text(encoding='utf-8'))
            self.assertEqual(manifest['mode'], 'artifact_only')

            applied = TOOLS.ppt_apply_selection_edit(
                commit_token=preview['commit']['token'],
                artifact=artifact,
                artifact_store=tmp,
                slot='preview_html',
            )
            self.assertIn('Legacy edited', applied['artifact']['value'])

    def test_replacement_is_html_escaped_and_title_stays_in_sync(self):
        edited, _applied, _notes, removed = TOOLS._apply_html_ops(PAGE_HTML, [{
            'op': 'replace_text',
            'el': 'title',
            'value': 'A < B & C',
        }])
        TOOLS._validate_local_html_edit(PAGE_HTML, edited)
        self.assertIn('<h1 data-el="title">A &lt; B &amp; C</h1>', edited)
        self.assertIn('<title>A &lt; B &amp; C</title>', edited)
        self.assertNotIn('<h1 data-el="title">A < B & C</h1>', edited)
        self.assertIn('Old title', removed)

    def test_clicked_nested_text_scopes_replacement_inside_outer_data_el(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'title',
            'selected_text': '2025游戏行业趋势',
        }
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
                'op': 'replace_text', 'value': '赛博朋克2077介绍',
        })) as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '修改为赛博朋克2077介绍', selection, TOOLS._HtmlTree(NESTED_TITLE_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'replace_text',
            'el': 'title',
            'value': '赛博朋克2077介绍',
            'match': '2025游戏行业趋势',
        }])
        self.assertEqual(old_text, '2025游戏行业趋势')
        self.assertEqual(new_text, '赛博朋克2077介绍')
        llm.assert_called_once()

        edited, _applied, _notes, _removed = TOOLS._apply_html_ops(
            NESTED_TITLE_HTML, ops,
        )
        self.assertIn('<h1>赛博朋克2077介绍</h1>', edited)
        self.assertIn('<span>2025 年度报告</span>', edited)
        self.assertIn('<p>全球市场洞察</p>', edited)

    def test_llm_expansion_uses_final_json_and_keeps_clicked_text_scope(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'title',
            'selected_text': '2025游戏行业趋势',
        }
        model_output = (
            '{"op":"replace_text","value":"初稿"}\n'
            '{"op":"replace_text","value":"赛博朋克2077游戏行业趋势与未来展望"}'
        )
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=model_output):
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '扩写这一句', selection, TOOLS._HtmlTree(NESTED_TITLE_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'replace_text',
            'el': 'title',
            'value': '赛博朋克2077游戏行业趋势与未来展望',
            'match': '2025游戏行业趋势',
        }])
        self.assertEqual(old_text, '2025游戏行业趋势')
        self.assertEqual(new_text, '赛博朋克2077游戏行业趋势与未来展望')

    def test_border_click_expands_card_text_without_flattening_inner_markup(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'bullet-1',
            # Browser innerText joins the child heading and paragraph. This
            # value does not exist as one contiguous slice of source HTML.
            'selected_text': (
                '团圆过大年 春节是一家人团聚的日子，亲人们围坐一起，'
                '迎接新一年的好运与祝福。'
            ),
        }
        enriched = (
            '春节是家人团聚的重要时刻。无论相隔多远，人们都会尽量回到家中，'
            '与亲人围坐一起吃年夜饭、聊家常、守岁迎新，共同迎接新一年的好运与祝福。'
        )
        model_output = json.dumps({
            'op': 'replace_text_segments',
            'values': ['团圆过大年', enriched],
        }, ensure_ascii=False)

        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=model_output) as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '丰富一下内容', selection, TOOLS._HtmlTree(COMPOUND_CARD_HTML),
            )

        self.assertEqual(ops, [{
            'op': 'replace_text_segments',
            'el': 'bullet-1',
            'values': ['团圆过大年', enriched],
        }])
        self.assertIn('团圆过大年', old_text)
        self.assertEqual(new_text, f'团圆过大年 / {enriched}')
        self.assertEqual(llm.call_args.kwargs['request_name'], 'ppt-selection-edit')
        request = json.loads(llm.call_args.args[1])
        self.assertTrue(request['selected_element']['compound_text_target'])
        self.assertEqual(
            request['selected_element']['text_segments_in_order'],
            [
                {
                    'position': 1,
                    'parent_tag': 'h3',
                    'parent_el': None,
                    'text': '团圆过大年',
                },
                {
                    'position': 2,
                    'parent_tag': 'p',
                    'parent_el': None,
                    'text': '春节是一家人团聚的日子，亲人们围坐一起，迎接新一年的好运与祝福。',
                },
            ],
        )

        edited, applied, _notes, removed = TOOLS._apply_html_ops(
            COMPOUND_CARD_HTML, ops,
        )
        TOOLS._validate_local_html_edit(COMPOUND_CARD_HTML, edited)
        self.assertIn('<article class="bullet bullet-a" data-el="bullet-1">', edited)
        self.assertIn('<h3>团圆过大年</h3>', edited)
        self.assertIn(f'<p>{enriched}</p>', edited)
        self.assertNotIn('<article class="bullet bullet-a" data-el="bullet-1">团圆', edited)
        self.assertEqual(applied, ['retexted 1 text segment(s) inside el="bullet-1"'])
        self.assertEqual(removed, [
            '春节是一家人团聚的日子，亲人们围坐一起，迎接新一年的好运与祝福。',
        ])

    def test_border_click_explicit_title_change_uses_structured_text_plan(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'bullet-1',
            'selected_text': (
                '团圆过大年 春节是一家人团聚的日子，亲人们围坐一起，'
                '迎接新一年的好运与祝福。'
            ),
        }
        original_body = '春节是一家人团聚的日子，亲人们围坐一起，迎接新一年的好运与祝福。'
        model_output = json.dumps({
            'op': 'replace_text_segments',
            'values': ['阖家团圆', original_body],
        }, ensure_ascii=False)

        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=model_output) as llm:
            ops, _old_text, new_text = TOOLS._selection_edit_ops(
                '修改标题为阖家团圆', selection, TOOLS._HtmlTree(COMPOUND_CARD_HTML),
            )

        self.assertEqual(ops, [{
            'op': 'replace_text_segments',
            'el': 'bullet-1',
            'values': ['阖家团圆', original_body],
        }])
        self.assertEqual(new_text, f'阖家团圆 / {original_body}')
        self.assertEqual(
            llm.call_args.kwargs['request_name'],
            'ppt-selection-edit',
        )

        edited, _applied, _notes, _removed = TOOLS._apply_html_ops(
            COMPOUND_CARD_HTML, ops,
        )
        self.assertIn('<h3>阖家团圆</h3>', edited)
        self.assertIn(f'<p>{original_body}</p>', edited)

    def test_structured_text_replacement_rejects_wrong_segment_count(self):
        with self.assertRaisesRegex(ValueError, 'expected 2, got 1'):
            TOOLS._apply_html_ops(COMPOUND_CARD_HTML, [{
                'op': 'replace_text_segments',
                'el': 'bullet-1',
                'values': ['只有一段'],
            }])

    def test_nested_ambiguous_match_is_rejected(self):
        with self.assertRaisesRegex(ValueError, 'contains 2 visible matches'):
            TOOLS._apply_html_ops(PAGE_HTML, [{
                'op': 'replace_text',
                'el': 'bullet-1',
                'match': 'repeat',
                'value': 'new',
            }])

    def test_selected_element_style_is_scoped_and_sanitized(self):
        edited, applied, _notes, _removed = TOOLS._apply_html_ops(PAGE_HTML, [{
            'op': 'set_style',
            'el': 'title',
            'styles': {'font-size': '48px', 'color': '#ffffff'},
        }])
        TOOLS._validate_local_html_edit(PAGE_HTML, edited)
        self.assertIn(
            '<h1 data-el="title" style="font-size: 48px !important; color: #ffffff !important">',
            edited,
        )
        self.assertEqual(len(applied), 1)
        with self.assertRaisesRegex(ValueError, 'unsafe CSS value'):
            TOOLS._apply_html_ops(PAGE_HTML, [{
                'op': 'set_style',
                'el': 'title',
                'styles': {'background': 'url(javascript:alert(1))'},
            }])

    def test_ambiguous_font_wording_uses_semantic_style_plan(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'title',
            'computed_style': {
                'font_size': '40px',
                'width': '600px',
                'height': '80px',
            },
        }
        with mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
                'op': 'set_style', 'styles': {'font-size': '46px', 'width': '510px'},
        })) as llm:
            ops, old_text, new_text = TOOLS._selection_edit_ops(
                '字体变大，宽度变小', selection, TOOLS._HtmlTree(PAGE_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'set_style',
            'el': 'title',
            'styles': {'font-size': '46px', 'width': '510px'},
        }])
        self.assertEqual(old_text, 'Old title')
        self.assertEqual(new_text, old_text)
        llm.assert_called_once()

    def test_exact_css_sizes_and_alignment_are_preserved(self):
        with mock.patch.object(TOOLS, '_agent_llm_call', side_effect=accept_suggested_styles) as llm:
            ops, _old_text, _new_text = TOOLS._selection_edit_ops(
                '字号改为 32px，宽度设置为 50%，文字居中并加粗',
                {'type': 'ppt_html', 'page': 1, 'el': 'title'},
                TOOLS._HtmlTree(PAGE_HTML),
            )
        self.assertEqual(ops[0]['styles'], {
            'font-size': '32px',
            'width': '50%',
            'font-weight': '700',
            'text-align': 'center',
        })
        llm.assert_called_once()

    def test_remove_background_is_a_style_edit_not_node_deletion(self):
        with mock.patch.object(TOOLS, '_agent_llm_call', side_effect=accept_suggested_styles) as llm:
            ops, _old_text, _new_text = TOOLS._selection_edit_ops(
                '去掉背景色',
                {'type': 'ppt_html', 'page': 1, 'el': 'title'},
                TOOLS._HtmlTree(PAGE_HTML),
            )
        self.assertEqual(ops, [{
            'op': 'set_style',
            'el': 'title',
            'styles': {'background': 'transparent'},
        }])
        llm.assert_called_once()

    @mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
        'op': 'replace_text', 'value': 'New title',
    }))
    def test_selection_preview_then_apply_updates_export_source(self, _llm):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            deck, page = make_deck(root)
            public, _ = TOOLS._inline_preview_images(
                TOOLS._sanitize_page_html(PAGE_HTML), deck, page,
            )
            artifact = TOOLS._with_ppt_source_meta(
                public, page, TOOLS._html_sha256(PAGE_HTML),
            )
            preview = TOOLS.ppt_preview_selection_edit(
                artifact=artifact,
                instruction='修改标题成 New title',
                selection={'type': 'ppt_html', 'page': 1, 'el': 'title'},
                artifact_store=str(root / 'artifacts'),
                slot='preview_html',
            )
            self.assertEqual(preview['preview']['new_text'], 'New title')
            self.assertIn('New title', preview['candidate_html'])
            self.assertEqual(page.read_text(encoding='utf-8'), PAGE_HTML)

            applied = TOOLS.ppt_apply_selection_edit(
                commit_token=preview['commit']['token'],
                artifact_store=str(root / 'artifacts'),
                slot='preview_html',
            )
            self.assertEqual(applied['representation'], 'ppt_html')
            self.assertIn('New title', page.read_text(encoding='utf-8'))

    def test_reordered_page_can_insert_without_editing_the_page_at_visual_position(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            deck, page = make_deck(root)
            page.write_text(MISSION_LIST_HTML, encoding='utf-8')
            other = deck / 'pages' / 'page_002.html'
            other.write_text(PAGE_HTML, encoding='utf-8')
            public, _ = TOOLS._inline_preview_images(MISSION_LIST_HTML, deck, page)
            artifact = TOOLS._with_ppt_source_meta(public, page, TOOLS._html_sha256(MISSION_LIST_HTML))
            with mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
                'op': 'insert_sibling', 'values': ['04', '早睡', '早点放下手机'],
            }, ensure_ascii=False)):
                preview = TOOLS.ppt_preview_selection_edit(
                    artifact, '再加入一条',
                    {'type': 'ppt_html', 'page': 2, 'el': 'mission-3-title'},
                    artifact_store=str(root / 'artifacts'), slot='preview_html',
                )
            self.assertIn('早睡', preview['candidate_html'])
            self.assertEqual(page.read_text(encoding='utf-8'), MISSION_LIST_HTML)
            TOOLS.ppt_apply_selection_edit(
                commit_token=preview['commit']['token'],
                artifact_store=str(root / 'artifacts'), slot='preview_html',
            )
            self.assertIn('早睡', page.read_text(encoding='utf-8'))
            self.assertEqual(other.read_text(encoding='utf-8'), PAGE_HTML)

    @mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
        'op': 'replace_text', 'value': 'New title',
    }))
    def test_injected_portable_source_accepts_matching_content_with_stale_hash(self, _llm):
        with tempfile.TemporaryDirectory() as tmp:
            upload_root = Path(tmp) / 'uploads'
            deck, page = make_deck(upload_root / 'workflow-workspaces' / 'ppt-workflow')
            public, _ = TOOLS._inline_preview_images(
                TOOLS._sanitize_page_html(PAGE_HTML), deck, page,
            )
            with mock.patch.dict(
                TOOLS.os.environ, {'LAZYMIND_UPLOAD_ROOT': str(upload_root)}, clear=False,
            ):
                artifact = TOOLS._with_ppt_source_meta(public, page, '0' * 64)
                metadata = TOOLS._read_ppt_source_meta(artifact)
                self.assertTrue(metadata['path'].startswith('/var/lib/lazymind/uploads/'))
                preview = TOOLS.ppt_preview_selection_edit(
                    artifact=artifact,
                    instruction='修改标题成 New title',
                    selection={'type': 'ppt_html', 'page': 1, 'el': 'title'},
                    artifact_store=str(Path(tmp) / 'artifacts'),
                    slot='preview_html',
                )

            self.assertIn('New title', preview['candidate_html'])

    def test_injected_portable_source_rejects_stale_different_content(self):
        with tempfile.TemporaryDirectory() as tmp:
            upload_root = Path(tmp) / 'uploads'
            deck, page = make_deck(upload_root / 'workflow-workspaces' / 'ppt-workflow')
            public, _ = TOOLS._inline_preview_images(
                TOOLS._sanitize_page_html(PAGE_HTML), deck, page,
            )
            with mock.patch.dict(
                TOOLS.os.environ, {'LAZYMIND_UPLOAD_ROOT': str(upload_root)}, clear=False,
            ):
                artifact = TOOLS._with_ppt_source_meta(
                    public.replace('Old title', 'Different title'), page, '0' * 64,
                )
                with self.assertRaisesRegex(ValueError, 'slide changed'):
                    TOOLS.ppt_preview_selection_edit(
                        artifact=artifact,
                        instruction='修改标题成 New title',
                        selection={'type': 'ppt_html', 'page': 1, 'el': 'title'},
                        artifact_store=str(Path(tmp) / 'artifacts'),
                        slot='preview_html',
                    )

    def test_read_hash_guards_against_stale_edit(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, page = make_deck(Path(tmp))
            read = TOOLS.ppt_read_page_html(str(deck), 1)
            current_hash = read['html_sha256']
            self.assertEqual(current_hash, TOOLS._html_sha256(PAGE_HTML))

            with self.assertRaisesRegex(ToolExecutionError, 'page changed after'):
                TOOLS.ppt_edit_page_html(
                    str(deck), 1,
                    [{'op': 'replace_text', 'el': 'title', 'value': 'new'}],
                    expected_sha256='0' * 64,
                )
            self.assertEqual(page.read_text(encoding='utf-8'), PAGE_HTML)

    def test_edit_requires_hash_from_immediately_preceding_read(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, page = make_deck(Path(tmp))
            with self.assertRaisesRegex(ToolExecutionError, 'expected_sha256 is required'):
                TOOLS.ppt_edit_page_html(
                    str(deck), 1,
                    [{'op': 'replace_text', 'el': 'title', 'value': 'new'}],
                )
            self.assertEqual(page.read_text(encoding='utf-8'), PAGE_HTML)

    def test_failed_publish_rolls_the_page_back(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, page = make_deck(Path(tmp))
            failed_publish = {
                'published_count': 0,
                'failed': [{'page': 1, 'error': 'simulated'}],
            }
            with mock.patch.object(
                TOOLS, '_publish_pages_from_disk', return_value=failed_publish,
            ) as publish:
                with self.assertRaisesRegex(ToolExecutionError, 'edited page was not published'):
                    TOOLS.ppt_edit_page_html(
                        str(deck), 1,
                        [{'op': 'replace_text', 'el': 'title', 'value': 'new'}],
                        expected_sha256=TOOLS._html_sha256(PAGE_HTML),
                    )
            self.assertEqual(page.read_text(encoding='utf-8'), PAGE_HTML)
            self.assertEqual(publish.call_count, 2)

    def test_page_publisher_propagates_artifact_failure(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            with mock.patch.object(
                TOOLS,
                '_save_artifact',
                return_value={'success': False, 'error': {'reason': 'simulated'}},
            ):
                result = TOOLS._publish_one_page(deck, 1)
            self.assertFalse(result['ok'])
            self.assertIn('preview_html publish failed', result['error'])

    def test_page_publisher_reserves_failed_page_before_publishing_later_page(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            page_two = deck / 'pages' / 'page_002.html'
            page_two.write_text(PAGE_HTML.replace('Old title', 'Page two'), encoding='utf-8')
            with mock.patch.object(TOOLS, '_ui_slot_order_list', side_effect=lambda _slot: []):
                with mock.patch.object(TOOLS, '_save_artifact', return_value={'ok': True}) as save:
                    result = TOOLS._publish_one_page(deck, 2)
            self.assertTrue(result['ok'])
            self.assertEqual([call.kwargs['publisher_list_index'] for call in save.call_args_list], [0, 0, 1, 1])
            self.assertIn('未生成', save.call_args_list[0].kwargs['value'])
            self.assertIn('Page two', save.call_args_list[2].kwargs['value'])

    def test_multi_page_publisher_allocates_distinct_indices_from_one_snapshot(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            page_two = deck / 'pages' / 'page_002.html'
            page_two.write_text(PAGE_HTML.replace('Old title', 'Page two'), encoding='utf-8')
            with mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]):
                with mock.patch.object(TOOLS, 'require_context'), \
                        mock.patch.object(TOOLS, '_resolve_artifact_text', return_value=(None, 'text')):
                    with mock.patch.object(
                        TOOLS, '_save_artifact', return_value={'status': 'ok'},
                    ) as save:
                        result = TOOLS._publish_pages_from_disk(deck)
            self.assertEqual(result['published_count'], 2)
            self.assertEqual(
                [call.kwargs['publisher_list_index'] for call in save.call_args_list],
                [0, 0, 1, 1],
            )

    def test_page_html_retry_recovers_deferred_trailing_pages(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            fake_model_client = mock.Mock()
            fake_runtime = mock.Mock()
            fake_runtime._capture_cmd.return_value = (0, {'status': 'ok'})
            fake_runtime.cmd_page_html = mock.Mock()
            with mock.patch.object(
                TOOLS, '_load_sn_ppt_modules',
                return_value=(fake_model_client, fake_runtime),
            ), mock.patch.object(
                TOOLS, '_load_slide_outline_briefs', return_value={},
            ), mock.patch.object(
                TOOLS, '_publish_one_page',
                return_value={'ok': True, 'title_hint': 'Page one', 'bytes': 100},
            ), mock.patch.object(
                TOOLS, '_publish_ready_trailing_pages',
                return_value=[{'page': 2, 'title_hint': 'Page two', 'bytes': 200}],
            ) as recover:
                result = TOOLS._run_stage_inprocess('page-html', deck, page=1)
            self.assertEqual(result['status'], 'ok')
            self.assertEqual(result['recovered_published'][0]['page'], 2)
            self.assertEqual(recover.call_args.args, (deck, 1))
            self.assertTrue(recover.call_args.kwargs['with_notes'])
            self.assertEqual(
                recover.call_args.kwargs['slot_orders'],
                {'preview_html': [], 'preview_notes': []},
            )

    def test_batch_page_html_retries_failed_page_and_resumes_ordered_publish(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            (deck / 'outline.json').write_text(json.dumps({
                'pages': [
                    {'page_no': 1, 'title': 'Page one'},
                    {'page_no': 2, 'title': 'Page two'},
                ],
            }), encoding='utf-8')

            attempts = {1: 0, 2: 0}

            def capture(_command, current_deck, page_no, **_kwargs):
                attempts[page_no] += 1
                if page_no == 1 and attempts[page_no] == 1:
                    return 1, {'status': 'failed', 'error': 'HTTP 504'}
                (current_deck / 'pages' / f'page_{page_no:03d}.html').write_text(
                    PAGE_HTML.replace('Old title', f'Page {page_no}'),
                    encoding='utf-8',
                )
                return 0, {'status': 'ok', 'page_no': page_no}

            published = []

            def publish(_deck, page_no, **_kwargs):
                published.append(page_no)
                return {
                    'page': page_no,
                    'ok': True,
                    'title_hint': f'Page {page_no}',
                    'bytes': 100,
                }

            fake_model_client = mock.Mock()
            fake_runtime = mock.Mock()
            fake_runtime._capture_cmd.side_effect = capture
            fake_runtime.cmd_page_html = mock.Mock()
            with mock.patch.object(
                TOOLS, '_load_sn_ppt_modules',
                return_value=(fake_model_client, fake_runtime),
            ), mock.patch.object(
                TOOLS, '_load_slide_outline_briefs', return_value={},
            ), mock.patch.object(
                TOOLS, '_ui_slot_order_list', return_value=[],
            ), mock.patch.object(
                TOOLS, '_publish_one_page', side_effect=publish,
            ), mock.patch.object(
                TOOLS.time, 'sleep', return_value=None,
            ), mock.patch.dict(
                TOOLS.os.environ, {'LAZYMIND_PPT_PAGE_RETRIES': '1'}, clear=False,
            ):
                result = TOOLS._batch_page_html_publish_progressive(
                    deck, concurrency=1,
                )

            self.assertEqual(result['status'], 'ok')
            self.assertEqual(result['published_count'], 2)
            self.assertEqual(published, [2, 1])
            self.assertEqual(attempts, {1: 2, 2: 1})
            self.assertEqual(result['retry_count'], 1)
            self.assertEqual(result['retries'][0]['page'], 1)
            self.assertTrue(result['retries'][0]['ok'])

    def test_batch_retry_across_tool_calls_reuses_successful_pages(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            (deck / 'outline.json').write_text(json.dumps({
                'pages': [
                    {'page_no': 1, 'title': 'Page one'},
                    {'page_no': 2, 'title': 'Page two'},
                ],
            }), encoding='utf-8')

            attempts = {1: 0, 2: 0}

            def capture(_command, current_deck, page_no, **_kwargs):
                attempts[page_no] += 1
                if page_no == 1 and attempts[page_no] == 1:
                    return 1, {'status': 'failed', 'error': 'HTTP 504'}
                (current_deck / 'pages' / f'page_{page_no:03d}.html').write_text(
                    PAGE_HTML.replace('Old title', f'Page {page_no}'),
                    encoding='utf-8',
                )
                return 0, {'status': 'ok', 'page_no': page_no}

            published = []

            def publish(_deck, page_no, **_kwargs):
                published.append(page_no)
                return {
                    'page': page_no,
                    'ok': True,
                    'title_hint': f'Page {page_no}',
                    'bytes': 100,
                }

            fake_model_client = mock.Mock()
            fake_runtime = mock.Mock()
            fake_runtime._capture_cmd.side_effect = capture
            fake_runtime.cmd_page_html = mock.Mock()
            with mock.patch.object(
                TOOLS, '_load_sn_ppt_modules',
                return_value=(fake_model_client, fake_runtime),
            ), mock.patch.object(
                TOOLS, '_load_slide_outline_briefs', return_value={},
            ), mock.patch.object(
                TOOLS, '_ui_slot_order_list', return_value=[],
            ), mock.patch.object(
                TOOLS, '_publish_one_page', side_effect=publish,
            ), mock.patch.object(
                TOOLS.time, 'sleep', return_value=None,
            ), mock.patch.dict(
                TOOLS.os.environ, {'LAZYMIND_PPT_PAGE_RETRIES': '0'}, clear=False,
            ):
                first = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                self.assertEqual(first['failed'], 1)
                result = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                again = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                self.assertEqual(again['status'], 'ok')

            self.assertEqual(result['status'], 'ok')
            self.assertEqual(result['published_count'], 2)
            # A new Attempt republishes the cached success before waiting on page 1.
            self.assertEqual(published, [2, 2, 1, 1, 2])
            self.assertEqual(attempts, {1: 2, 2: 1})
            self.assertEqual(result['retry_count'], 0)
            self.assertEqual(len(list(deck.glob('.page_retry_*.json'))), 2)

    def test_batch_page_html_limits_timed_out_page_to_one_retry(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _page = make_deck(Path(tmp))
            attempts = 0

            def capture(*_args, **_kwargs):
                nonlocal attempts
                attempts += 1
                raise TOOLS._PPTModelTimeoutError(
                    'LLM timed out after 90s without receiving progress [page-html:1]'
                )

            fake_model_client = mock.Mock()
            fake_runtime = mock.Mock()
            fake_runtime._capture_cmd.side_effect = capture
            fake_runtime.cmd_page_html = mock.Mock()
            with mock.patch.object(
                TOOLS, '_load_sn_ppt_modules',
                return_value=(fake_model_client, fake_runtime),
            ), mock.patch.object(
                TOOLS, '_load_slide_outline_briefs', return_value={},
            ), mock.patch.object(
                TOOLS, '_ui_slot_order_list', return_value=[],
            ), mock.patch.object(
                TOOLS.time, 'sleep', return_value=None,
            ), mock.patch.dict(
                TOOLS.os.environ, {'LAZYMIND_PPT_PAGE_RETRIES': '3'}, clear=False,
            ):
                result = TOOLS._batch_page_html_publish_progressive(
                    deck, concurrency=1,
                )

            self.assertEqual(attempts, 2)
            self.assertEqual(result['status'], 'failed')
            self.assertEqual(result['retry_count'], 1)
            self.assertIn('timed out after 90s', result['failed_detail'][0]['error'])


class SinglePageMediaEditTests(unittest.TestCase):
    def test_material_replacement_binds_newest_image_and_redraws_only_target_page(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            deck = root / 'deck'
            (deck / 'pages').mkdir(parents=True)
            material_path = root / 'new-material.png'
            material_path.write_bytes(b'image')
            attached_path = str((deck / 'images/material_01.png').resolve())
            (deck / 'info_pack.json').write_text(json.dumps({
                'user_assets': {'reference_images': [attached_path]},
            }), encoding='utf-8')
            (deck / 'outline.json').write_text(json.dumps({
                'pages': [
                    {'page_no': 1, 'title': 'Keep', 'bullets': [{'head': 'A'}]},
                    {
                        'page_no': 2,
                        'title': 'Target',
                        'bullets': [{'head': 'B'}],
                        'use_image': {'reference_image_index': 9},
                    },
                    {'page_no': 3, 'title': 'Keep too', 'bullets': [{'head': 'C'}]},
                ],
            }), encoding='utf-8')

            stage_calls = []

            def run_stage(deck_dir, *, stage, page=0):
                stage_calls.append((deck_dir, stage, page))
                if stage == 'page-html':
                    return {
                        'status': 'ok',
                        'auto_published': True,
                        'published': {'ok': True, 'page': page},
                    }
                return {'status': 'ok'}

            with mock.patch.object(
                TOOLS, '_resolve_deck_dir', return_value=deck,
            ), mock.patch.object(
                TOOLS,
                '_attach_material_images_to_deck',
                return_value={
                    'attached': 1,
                    'reference_images': [attached_path],
                    'captions': {},
                },
            ), mock.patch.object(
                TOOLS,
                '_load_material_manifest',
                return_value={'images': [{'path': str(material_path)}]},
            ), mock.patch.object(
                TOOLS, '_publish_one_slide_outline', return_value={'ok': True},
            ) as publish_outline, mock.patch.object(
                TOOLS, 'ppt_run_stage', side_effect=run_stage,
            ):
                result = TOOLS.ppt_replace_page_material_image(str(deck), page=2)

            outline = json.loads((deck / 'outline.json').read_text(encoding='utf-8'))
            self.assertIsNone(outline['pages'][0].get('use_image'))
            self.assertEqual(
                outline['pages'][1]['use_image'], {'reference_image_index': 0},
            )
            self.assertIsNone(outline['pages'][2].get('use_image'))
            publish_outline.assert_called_once_with(deck, 2)
            self.assertEqual(
                [(stage, page) for _deck, stage, page in stage_calls],
                [('asset-plan', 0), ('page-html', 2)],
            )
            self.assertEqual(result['updated_pages'], [2])
            self.assertTrue(result['preview_html_published'])

    def test_background_replacement_overwrites_position_and_republishes_existing_html(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp) / 'deck'
            (deck / 'pages').mkdir(parents=True)
            (deck / 'outline.json').write_text(json.dumps({
                'pages': [
                    {'page_no': 1, 'title': 'Keep'},
                    {'page_no': 2, 'title': 'Target'},
                ],
            }), encoding='utf-8')
            (deck / 'background_prompts.json').write_text(json.dumps({
                'pages': [
                    {'page_no': 1, 'prompt': 'old one'},
                    {'page_no': 2, 'prompt': 'old two'},
                ],
            }), encoding='utf-8')
            (deck / 'pages/page_002.html').write_text(
                '<html><style>#bg{background-image:url(../images/page_002_background.png)}</style></html>',
                encoding='utf-8',
            )
            new_prompt = '16:9 calm left safe zone, mountain scene, no text or logos'

            with mock.patch.object(
                TOOLS, '_resolve_deck_dir', return_value=deck,
            ), mock.patch.object(
                TOOLS, 'check_ppt_workflow_capabilities', return_value={'status': 'ready'},
            ), mock.patch.object(
                TOOLS,
                'ppt_publish_background_prompts',
                return_value={'updated_pages': [2]},
            ) as publish_prompt, mock.patch.object(
                TOOLS,
                'ppt_generate_background_images',
                return_value={
                    'updated_pages': [2],
                    'backgrounds': [{
                        'page_no': 2,
                        'local_path': 'images/page_002_background.png',
                    }],
                },
            ) as generate, mock.patch.object(
                TOOLS, '_publish_one_page', return_value={'ok': True, 'page': 2},
            ) as publish_page, mock.patch.object(
                TOOLS, 'ppt_run_stage',
            ) as run_stage:
                result = TOOLS.ppt_replace_page_background(
                    str(deck), page=2, prompt=new_prompt,
                )

            publish_prompt.assert_called_once_with(
                str(deck),
                prompts_json=[{'page_no': 2, 'prompt': new_prompt}],
            )
            generate.assert_called_once_with(
                str(deck),
                prompts_json=[{'page_no': 2, 'prompt': new_prompt}],
                pages_json=[2],
                replace=True,
            )
            publish_page.assert_called_once_with(deck, 2, with_notes=True)
            run_stage.assert_not_called()
            self.assertEqual(result['updated_pages'], [2])
            self.assertEqual(result['refresh_mode'], 'republish-existing-html')
            self.assertTrue(result['preview_html_published'])


if __name__ == '__main__':
    unittest.main()


class DeferredStyleDispatchTests(unittest.TestCase):
    def test_batch_waits_for_shared_style_and_stops_on_style_failure(self):
        mc = mock.Mock()
        rs = mock.Mock()
        events = []

        def prepare(*args, **kwargs):
            events.append('style')
            return 0, {'status': 'ok'}

        def pages(*args, **kwargs):
            events.append('pages')
            return {'status': 'ok'}

        rs._capture_cmd.side_effect = prepare
        with mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mc, rs)), \
                mock.patch.object(TOOLS, '_batch_page_html_publish_progressive', side_effect=pages) as batch:
            result = TOOLS._run_stage_inprocess('batch-page-html', Path('/unused'))
            self.assertEqual(result['status'], 'ok')
            self.assertEqual(events, ['style', 'pages'])
            rs._capture_cmd.assert_called_once_with(
                rs.cmd_ensure_style,
                Path('/unused'),
                llm_call=TOOLS._agent_llm_call,
            )
            rs._capture_cmd.side_effect = None
            rs._capture_cmd.return_value = (1, {'status': 'failed', 'error': 'style timeout'})
            result = TOOLS._run_stage_inprocess('batch-page-html', Path('/unused'))
            self.assertEqual(result['failed_stage'], 'style')
            self.assertEqual(batch.call_count, 1)
        mc.set_llm_impl.assert_not_called()
        mc.set_vlm_impl.assert_not_called()

    def test_single_page_retry_also_prepares_style_before_loading_brief(self):
        mc, rs = mock.Mock(), mock.Mock()
        events = []
        def capture(fn, *args, **kwargs):
            events.append('style' if fn is rs.cmd_ensure_style else 'page')
            return (0, {'status': 'ok'}) if fn is rs.cmd_ensure_style else (1, {'status': 'failed'})
        rs._capture_cmd.side_effect = capture
        with mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mc, rs)), \
                mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={1: 'Edited content'}):
            TOOLS._run_stage_inprocess('page-html', Path('/unused'), page=1)
        self.assertEqual(events, ['style', 'page'])
        rs._capture_cmd.assert_called_with(
            rs.cmd_page_html_from_brief,
            Path('/unused'),
            1,
            'Edited content',
            llm_call=TOOLS._agent_llm_call,
            edit_instruction='',
        )
        mc.set_llm_impl.assert_not_called()
        mc.set_vlm_impl.assert_not_called()


class CompletionGateTests(unittest.TestCase):
    def test_complete_deck_is_rebuilt_only_when_workflow_marks_outputs_stale(self):
        for stale in (False, True):
            with self.subTest(stale=stale), tempfile.TemporaryDirectory() as tmp:
                deck, page = make_deck(Path(tmp))
                old_brief = '# Old title'
                new_brief = '# 新版页面方案'
                regenerated = PAGE_HTML.replace('Old title', '新版页面方案')
                TOOLS._write_page_generation_checkpoint(deck, 1, TOOLS._page_generation_input_hash(deck, old_brief))
                self.assertTrue(TOOLS._page_checkpoint_matches(deck, 1, old_brief))

                params = {'launch_user_input': '生成中文演示',
                          'current_user_input': '重新设计底图和逐页布局',
                          'rebuild_stale_outputs': stale}
                runtime = mock.Mock()

                def capture(command, current_deck, page_no=None, brief=None, **_kwargs):
                    self.assertEqual(current_deck, deck)
                    if command is runtime.cmd_asset_plan:
                        return 0, {'status': 'ok'}
                    self.assertIs(command, runtime.cmd_page_html_from_brief)
                    self.assertEqual((page_no, brief), (1, new_brief))
                    self.assertFalse(TOOLS._page_checkpoint_matches(deck, 1, new_brief))
                    page.write_text(regenerated, encoding='utf-8')
                    return 0, {'status': 'ok', 'page_no': page_no}

                def read_artifact(_ctx, slot, **_kwargs):
                    return (new_brief, 'text') if slot == 'slide_outline' else (None, None)

                runtime._capture_cmd.side_effect = capture
                with (
                    mock.patch.object(TOOLS, 'require_context', return_value=mock.Mock(params=params)),
                    mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck),
                    mock.patch.object(TOOLS, '_selected_slide_outline_items', return_value=[(0, new_brief)]),
                    mock.patch.object(TOOLS, '_resolve_artifact_text', side_effect=read_artifact),
                    mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)),
                    mock.patch.object(TOOLS, '_ui_slot_order_list', side_effect=lambda _slot: [4]),
                    mock.patch.object(TOOLS, '_save_artifact', return_value={'ok': True}) as save,
                ):
                    if not stale:
                        with self.assertRaisesRegex(ToolExecutionError, 'existing deck is complete'):
                            TOOLS.ppt_generate_pages(str(deck))
                        runtime._capture_cmd.assert_not_called()
                        save.assert_not_called()
                        self.assertEqual(page.read_text(encoding='utf-8'), PAGE_HTML)
                        continue
                    result = TOOLS.ppt_generate_pages(str(deck))
                self.assertEqual(result['published_count'], 1)
                self.assertEqual(page.read_text(encoding='utf-8'), regenerated)
                self.assertTrue(TOOLS._page_checkpoint_matches(deck, 1, new_brief))
                preview, = [call.kwargs for call in save.call_args_list if call.kwargs['key'] == 'preview_html']
                self.assertEqual(preview['publisher_list_index'], 4)
                self.assertIn('新版页面方案', preview['value'])
                self.assertNotIn('Old title', preview['value'])

    def test_partial_or_missing_acknowledgement_cannot_complete_deck(self):
        for payload in [
            {'status': 'partial', 'ok': 1, 'failed': 1, 'published': [{'page': 1}]},
            {'status': 'ok', 'ok': 1, 'failed': 0, 'published_count': 1, 'published': [{'page': 99}]},
            {'status': 'ok', 'ok': 1, 'failed': 0, 'published_count': 1},
        ]:
            with self.subTest(payload=payload), tempfile.TemporaryDirectory() as tmp:
                deck, _ = make_deck(Path(tmp))
                with mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck), \
                     mock.patch.object(TOOLS, '_prepare_deferred_outline', return_value={'status': 'ok'}), \
                     mock.patch.object(TOOLS, 'ppt_run_stage', side_effect=[{'status': 'ok'}, payload]), \
                     mock.patch.object(TOOLS, 'ppt_publish_pages') as fallback:
                    with self.assertRaises(ToolExecutionError) as error:
                        TOOLS.ppt_generate_pages(str(deck))
                self.assertIn('generation incomplete', str(error.exception))
                fallback.assert_not_called()

    def test_complete_acknowledgements_ignore_unrelated_disk_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            (deck / 'pages/page_099.html').write_text(PAGE_HTML)
            payload = {'status': 'ok', 'ok': 1, 'failed': 0, 'published': [{'page': 1}]}
            with mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck), \
                 mock.patch.object(TOOLS, '_prepare_deferred_outline', return_value={'status': 'ok'}), \
                 mock.patch.object(TOOLS, 'ppt_run_stage', side_effect=[{'status': 'ok'}, payload]):
                result = TOOLS.ppt_generate_pages(str(deck))
            self.assertEqual(result['published_count'], 1)

    def test_notes_failure_is_not_a_successful_page_publication(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            with mock.patch.object(TOOLS, '_publish_ordered_ppt_artifact', side_effect=[{'ok': True}, {'ok': False}]), \
                 mock.patch.object(TOOLS, '_inline_preview_images', side_effect=lambda html, *_: (html, 0)):
                result = TOOLS._publish_one_page(deck, 1, slot_orders={'preview_html': [], 'preview_notes': []})
            self.assertFalse(result['ok'])
            self.assertIn('preview_notes', result['error'])

    def test_single_page_publication_failure_reaches_tool_boundary(self):
        for extra in [{'published': {'page': 1, 'ok': False}}, {'publish_error': 'save failed'}]:
            with self.subTest(extra=extra), self.assertRaises(ToolExecutionError):
                TOOLS._stage_tool_result('page-html', {'status': 'ok', **extra})

    def test_five_pages_resume_failed_second_page_and_publish_suffix(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            (deck / 'outline.json').write_text(json.dumps({'pages': [
                {'page_no': n, 'title': str(n)} for n in range(1, 6)
            ]}))
            calls = {n: 0 for n in range(1, 6)}
            def capture(_fn, current_deck, number, **_kwargs):
                calls[number] += 1
                if number == 2 and calls[number] == 1:
                    return 1, {'status': 'failed', 'error': 'provider data_inspection_failed'}
                (current_deck / 'pages' / f'page_{number:03d}.html').write_text(PAGE_HTML)
                return 0, {'status': 'ok'}
            runtime = mock.Mock()
            runtime._capture_cmd.side_effect = capture
            def publish(_deck, number, **kwargs):
                return {'page': number, 'ok': True}
            with mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)), \
                 mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={}), \
                 mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]), \
                 mock.patch.object(TOOLS, '_publish_one_page', side_effect=publish), \
                 mock.patch.dict(TOOLS.os.environ, {'LAZYMIND_PPT_PAGE_RETRIES': '0'}):
                first = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                self.assertEqual(first['status'], 'partial')
                self.assertEqual(first['ok'], 4)
                self.assertEqual(first['published_count'], 4)
                self.assertEqual(first['unpublished_pages'], [2])
                second = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
            self.assertEqual(second['status'], 'ok')
            self.assertEqual([item['page'] for item in second['published']], [1, 2, 3, 4, 5])
            self.assertEqual(calls, {1: 1, 2: 2, 3: 1, 4: 1, 5: 1})

    def test_publish_only_retry_reuses_generated_html(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            runtime = mock.Mock()
            runtime._capture_cmd.return_value = (0, {'status': 'ok'})
            with mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)), \
                 mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={}), \
                 mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]), \
                 mock.patch.object(TOOLS, '_publish_one_page', return_value={'ok': False, 'error': 'notes failed'}) as pub:
                first = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                self.assertNotEqual(first['status'], 'ok')
                pub.return_value = {'ok': True, 'page': 1}
                second = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
            runtime._capture_cmd.assert_called_once()
            self.assertEqual(second['status'], 'ok')


class DeferredTextOutlineTest(unittest.TestCase):
    def test_text_outline_publishes_without_generating_style_json(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            (deck / 'task_pack.json').write_text(json.dumps({'params': {'page_count': 2}}))
            with (
                mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck),
                mock.patch.object(TOOLS, '_conversation_root', return_value=deck),
                mock.patch.object(TOOLS, '_bind_workflow_deck'),
                mock.patch.object(TOOLS, '_attach_material_images_to_deck', return_value={'attached': 0}),
                mock.patch.object(TOOLS, '_save_artifact', return_value={'ok': True}) as save,
                mock.patch.object(TOOLS, 'ppt_run_stage', return_value={'status': 'ok'}) as stages,
                mock.patch.object(TOOLS, 'ppt_prepare_style', side_effect=ValueError('invalid style JSON')) as style,
            ):
                result = TOOLS.ppt_build_outline(
                    '两页总结', page_count=2, deck_dir=str(deck),
                    outline_markdown=('```markdown\n# 汇报\n## 第一页\n已确认的结论。\n'
                                      '```text\n## 代码示例，不是页面\n```\n'
                                      '##\t第二页\n补充信息。\n```'),
                )
                with self.assertRaisesRegex(ToolExecutionError, 'contains 1 slide headings; expected 2'):
                    TOOLS.ppt_build_outline(
                        '两页总结', page_count=2, deck_dir=str(deck),
                        outline_markdown='## 第一页\n只有一页。',
                    )

            self.assertTrue(result['structure_deferred'])
            self.assertTrue(result['deck_outline_published'])
            self.assertEqual(result['page_count'], 2)
            self.assertTrue(save.call_args.kwargs['value'].startswith('# 汇报'))
            self.assertEqual(save.call_args.kwargs['key'], 'deck_outline')
            self.assertEqual(save.call_count, 1)
            stages.assert_not_called()
            style.assert_not_called()
            self.assertFalse((deck / 'outline.json').exists())

    def test_page_document_publication_and_generation_reads_latest_edits(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            artifacts = {'deck_outline': '## 标题\n已确认事实'}
            def resolve(_ctx, key, sort_order=None):
                return artifacts.get(key), 'text'
            def save(**kwargs):
                artifacts[kwargs.get('slot') or kwargs.get('key')] = kwargs['value']
                return {'ok': True}
            with (
                mock.patch.object(TOOLS, 'require_context', return_value=object()),
                mock.patch.object(TOOLS, '_resolve_artifact_text', side_effect=resolve),
                mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]),
                mock.patch.object(TOOLS, '_publish_ordered_ppt_artifact', side_effect=save),
                mock.patch.object(TOOLS, '_save_artifact', side_effect=save),
            ):
                result = TOOLS._publish_text_page_briefs(
                    deck, None, ['标题与事实；左文右图；浅色背景'],
                    page_components=[{'content': '标题与事实', 'layout': '左文右图', 'assets': '图1'}],
                    global_style='浅色背景')
                self.assertEqual(result['published_count'], 1)
                self.assertEqual(set(artifacts), {'deck_outline', 'slide_outline'})
                prompt = TOOLS._load_slide_outline_briefs([1])[1]
                for value in ('标题与事实', '左文右图', '图1', '浅色背景'):
                    self.assertIn(value, prompt)
                self.assertLess(prompt.index('## 风格'), prompt.index('## 布局'))
                self.assertEqual(TOOLS._page_prompt_title(prompt), '标题与事实')
                artifacts['slide_outline'] = prompt.replace('左文右图', '上下布局')
                # Old split artifacts must not override this document after conversion.
                artifacts.update(presentation_style='旧风格', page_layout='旧布局', page_assets='旧素材')
                edited = TOOLS._load_slide_outline_briefs([1])[1]
                self.assertIn('上下布局', edited)
                self.assertNotIn('左文右图', edited)
                self.assertNotIn('旧风格', edited)
                self.assertEqual(edited, artifacts['slide_outline'])

    def test_complete_prompt_reads_do_not_merge_unrelated_split_artifacts(self):
        artifacts = {'slide_outline': '当前完整提示词：上下布局',
                     'presentation_style': '旧风格', 'page_layout': '旧布局', 'page_assets': '旧素材'}
        with mock.patch.object(TOOLS, 'require_context', return_value=object()), \
             mock.patch.object(TOOLS, '_resolve_artifact_text',
                               side_effect=lambda ctx, key, **kw: (artifacts.get(key), 'text')):
            self.assertEqual(TOOLS._load_slide_outline_briefs([1]), {1: artifacts['slide_outline']})
            artifacts['slide_outline'] = '用户更新的完整提示词：左右布局'
            self.assertEqual(TOOLS._load_slide_outline_briefs([1]), {1: artifacts['slide_outline']})

    def test_text_cards_use_edited_artifact_not_original_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            (deck / 'outline_draft.md').write_text('## 原始标题\n原始内容')
            with (
                mock.patch.object(TOOLS, 'require_context', return_value=object()),
                mock.patch.object(TOOLS, '_resolve_artifact_text', side_effect=lambda _ctx, key: (
                    '## 用户新标题\n用户删改后内容' if key == 'deck_outline' else None, 'text')),
                mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]),
                mock.patch.object(TOOLS, '_publish_ordered_ppt_artifact', return_value={'ok': True}) as publish,
            ):
                result = TOOLS._publish_text_page_briefs(
                    deck, None, ['用户删改后内容；标题置顶，主体左右图文，关键字加粗。'])
            self.assertEqual(result['published_count'], 1)
            self.assertEqual(publish.call_args.kwargs['caption'], '用户新标题')
            self.assertIn('用户删改后内容', publish.call_args.kwargs['value'])
            self.assertNotIn('原始内容', publish.call_args.kwargs['value'])

    def test_generation_index_tracks_current_approved_prompts_without_model_calls(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            (deck / 'task_pack.json').write_text(json.dumps({'params': {'page_count': 1}}))
            with mock.patch.object(TOOLS, '_selected_slide_outline_items',
                                   return_value=[(0, '# 用户编辑后的内容')]) as selected, \
                 mock.patch.object(TOOLS, 'ppt_run_stage') as generate:
                self.assertEqual(TOOLS._prepare_deferred_outline(deck)['status'], 'direct')
                first = (deck / 'outline.json').read_text()
                self.assertIn('用户编辑后的内容', first)
                self.assertEqual(TOOLS._prepare_deferred_outline(deck)['status'], 'direct')
                self.assertEqual((deck / 'outline.json').read_text(), first)
                selected.return_value = [(0, '# 再次修改')]
                self.assertEqual(TOOLS._prepare_deferred_outline(deck)['status'], 'direct')
                self.assertIn('再次修改', (deck / 'outline.json').read_text())
                generate.assert_not_called()

    def test_missing_approved_prompts_do_not_create_index_or_start_rendering(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            (deck / 'task_pack.json').write_text(json.dumps({'params': {'page_count': 1}}))
            with mock.patch.object(TOOLS, '_selected_slide_outline_items', return_value=[]), \
                 mock.patch.object(TOOLS, 'ppt_run_stage') as run:
                result = TOOLS._prepare_deferred_outline(deck)
            self.assertEqual(result['status'], 'failed')
            run.assert_not_called()
            self.assertFalse((deck / 'outline.json').exists())

    def test_public_generate_defers_structure_failure_without_starting_html(self):
        with tempfile.TemporaryDirectory() as tmp:
            deck = Path(tmp)
            (deck / 'outline_draft.md').write_text('## 内容\n已确认')
            with (
                mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck),
                mock.patch.object(TOOLS, '_prepare_deferred_outline', return_value={
                    'status': 'failed', 'reason': 'structure correction exhausted',
                }) as prepare,
                mock.patch.object(TOOLS, 'ppt_run_stage') as render,
            ):
                with self.assertRaises(ToolExecutionError):
                    TOOLS.ppt_generate_pages(str(deck))
            prepare.assert_called_once_with(deck)
            render.assert_not_called()


class MultiTargetLegacyAndRasterEditTests(unittest.TestCase):
    def test_multi_selection_delete_is_atomic(self):
        selection = {
            'type': 'ppt_html',
            'page': 1,
            'el': 'mission-1',
            'scope': 'multi',
            'targets': [
                {'el': 'mission-1'},
                {'el': 'mission-2'},
                {'el': 'mission-3'},
            ],
        }

        ops, old_text, _new_text = TOOLS._selection_edit_ops(
            '删除这些卡片', selection, TOOLS._HtmlTree(MISSION_LIST_HTML),
        )

        self.assertEqual([operation['el'] for operation in ops], [
            'mission-1', 'mission-2', 'mission-3',
        ])
        self.assertTrue(all(operation['op'] == 'delete_node' for operation in ops))
        self.assertIn('夜之城', old_text)
        edited, _applied, _notes, _removed = TOOLS._apply_html_ops(MISSION_LIST_HTML, ops)
        self.assertNotIn('data-el="mission-1"', edited)
        self.assertNotIn('data-el="mission-2"', edited)
        self.assertNotIn('data-el="mission-3"', edited)

    def test_multi_selection_rejects_parent_and_child(self):
        with self.assertRaisesRegex(ValueError, 'parent and its child'):
            TOOLS._selection_edit_ops(
                '改成蓝色',
                {
                    'type': 'ppt_html',
                    'page': 1,
                    'el': 'mission-1',
                    'scope': 'multi',
                    'targets': [
                        {'el': 'mission-1'},
                        {'el': 'mission-1-title'},
                    ],
                },
                TOOLS._HtmlTree(MISSION_LIST_HTML),
            )

    @mock.patch.object(TOOLS, '_agent_llm_call', return_value=json.dumps({
        'op': 'replace_text', 'value': '算力',
    }))
    def test_legacy_dom_path_materializes_stable_anchor(self, _llm):
        with tempfile.TemporaryDirectory() as tmp:
            encoded = TOOLS.base64.b64encode(LEGACY_VISUAL_HTML.encode('utf-8')).decode('ascii')
            preview = TOOLS.ppt_preview_selection_edit(
                artifact={'path': f'data:text/plain;base64,{encoded}', 'type': 'text'},
                instruction='修改成算力',
                selection={
                    'type': 'ppt_html',
                    'page': 1,
                    'el': '__lazymind_auto_div_0_1',
                    'dom_path': [0, 1],
                    'tag': 'div',
                    'selected_text': 'X',
                },
                artifact_store=tmp,
                slot='preview_html',
            )

        self.assertIn(
            'class="art-zone" data-el="__lazymind_auto_div_0_1"',
            preview['candidate_html'],
        )
        self.assertIn('<text>算力</text><text>Y</text>', preview['candidate_html'])

    def test_text_block_polish_checks_source_and_preserves_title_format(self):
        html = ('<html><body><h1 data-el="title"><span>A &amp; B</span><br><b>Team</b></h1>'
                '<p>Team</p></body></html>')
        selection = {'type': 'ppt_html', 'page': 1, 'el': '__lazymind_text_block',
                     'text_block': {'tag': 'h1', 'occurrence': 0, 'el': 'title',
                                    'segments': ['A & B', 'Team']}}
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(
            TOOLS, '_agent_llm_call', return_value='{"op":"replace_text_segments","values":["A & B","League"]}',
        ) as llm:
            def preview():
                return TOOLS.ppt_preview_selection_edit(
                    html, '润色', selection, artifact_store=tmp, slot='preview_html',
                )
            result = preview()
            self.assertEqual(result['candidate_html'], html.replace('<b>Team</b>', '<b>League</b>'))
            self.assertEqual(result['preview']['old_text'], 'A & B\nTeam')
            applied = TOOLS.ppt_apply_selection_edit(result['commit']['token'], html, tmp, 'preview_html')
            self.assertEqual(applied['artifact']['value'], result['candidate_html'])
            selection['text_block']['segments'][1] = 'stale'
            with self.assertRaisesRegex(ValueError, '重新选择'):
                preview()
            llm.assert_called_once()

    def test_text_block_polish_of_second_legacy_cell_with_identical_text(self):
        html = '<html><body><table><tr><td>X</td><td>X</td></tr></table></body></html>'
        block = {'tag': 'td', 'occurrence': 1, 'el': '', 'segments': ['X']}
        with mock.patch.object(TOOLS, '_agent_llm_call',
                               return_value='{"op":"replace_text_segments","values":["Y"]}'):
            edited, _, _ = TOOLS._polish_text_block(TOOLS._HtmlTree(html), block, '润色')
        self.assertIn('<td>X</td><td>Y</td>', edited)

    def test_raster_proxy_edit_reveals_only_proxy_and_keeps_background(self):
        edited, applied, _notes, removed = TOOLS._apply_html_ops(
            RASTER_PROXY_HTML,
            [{'op': 'replace_text', 'el': 'text-4', 'value': '紫禁城'}],
        )

        self.assertIn('>紫禁城</div>', edited)
        self.assertIn('opacity: 1', edited)
        self.assertIn('id="bg"', edited)
        self.assertIn('北京故宫', removed)
        self.assertTrue(any('retexted el="text-4"' in item for item in applied))

    def test_deleting_raster_proxy_keeps_cover_and_exact_background(self):
        edited, applied, _notes, removed = TOOLS._apply_html_ops(
            RASTER_PROXY_HTML,
            [{'op': 'delete_node', 'el': 'text-4'}],
        )

        self.assertIn('data-el="text-4"', edited)
        self.assertIn('opacity: 1', edited)
        self.assertIn('background: #F5EEDF', edited)
        self.assertNotIn('>北京故宫</div>', edited)
        self.assertIn('id="bg"', edited)
        self.assertIn('北京故宫', removed)
        self.assertTrue(any('cleared raster-backed proxy' in item for item in applied))


class PageGenerationRecoveryTests(unittest.TestCase):
    def test_parallel_status_capture_is_isolated_and_keeps_stdout(self):
        import sys
        import threading
        from concurrent.futures import ThreadPoolExecutor

        _mc, runtime = TOOLS._load_sn_ppt_modules()
        barrier = threading.Barrier(2)
        original_stdout = sys.stdout

        def command(page):
            barrier.wait(timeout=5)
            self.assertIs(sys.stdout, original_stdout)
            return runtime._ok(page_no=page)

        with ThreadPoolExecutor(max_workers=2) as pool:
            first = pool.submit(runtime._capture_cmd, command, 1)
            second = pool.submit(runtime._capture_cmd, command, 2)
            self.assertEqual(first.result(timeout=5), (0, {'status': 'ok', 'page_no': 1}))
            self.assertEqual(second.result(timeout=5), (0, {'status': 'ok', 'page_no': 2}))
        self.assertIs(sys.stdout, original_stdout)
        # Failed/nested commands must not leave a capture sink installed.
        with self.assertRaises(ValueError):
            runtime._capture_cmd(lambda: (_ for _ in ()).throw(ValueError('broken')))
        self.assertIsNone(runtime._COMMAND_RESULT.get())

    def test_failed_attempt_blocks_agent_replay_but_new_attempt_can_retry(self):
        from types import SimpleNamespace

        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            ctx = SimpleNamespace(task_id='attempt-one', emit=mock.Mock())
            runtime = mock.Mock()
            runtime._capture_cmd.side_effect = TOOLS._PPTModelTimeoutError('timed out')
            with (
                mock.patch.object(TOOLS, 'require_context', return_value=ctx),
                mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)),
                mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={}),
                mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]),
                mock.patch.object(TOOLS, '_resolve_deck_dir', return_value=deck),
                mock.patch.object(TOOLS.time, 'sleep', return_value=None),
                mock.patch.dict(TOOLS.os.environ, {'LAZYMIND_PPT_PAGE_RETRIES': '1'}),
            ):
                result = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
                self.assertEqual(result['status'], 'failed')
                self.assertEqual(result['retry_count'], 1)
                with self.assertRaisesRegex(ToolExecutionError, 'already failed'):
                    TOOLS.ppt_generate_pages(str(deck))
                with self.assertRaisesRegex(ToolExecutionError, 'already failed'):
                    TOOLS.ppt_run_stage(str(deck), stage='page-html', page=1)
                self.assertEqual(runtime._capture_cmd.call_count, 2)
                phases = [c.args[0]['current_phase'] for c in ctx.emit.call_args_list]
                self.assertTrue(any('第 1 页生成失败' in phase for phase in phases))
            with mock.patch.object(TOOLS, 'require_context', return_value=SimpleNamespace(task_id='attempt-two')):
                TOOLS._page_attempt_guard(deck)  # retry is allowed in a new Attempt

    def test_waiting_progress_is_emitted_before_page_call_returns(self):
        import threading
        from concurrent.futures import wait as real_wait
        from types import SimpleNamespace

        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            release = threading.Event()
            ctx = SimpleNamespace(task_id='progress-attempt', emit=mock.Mock())
            runtime = mock.Mock()

            def capture(*args, **kwargs):
                self.assertTrue(release.wait(timeout=5))
                return 0, {'status': 'ok'}

            def wait_once(futures, **kwargs):
                if not release.is_set():
                    release.set()
                    return set(), futures
                return real_wait(futures, **kwargs)

            runtime._capture_cmd.side_effect = capture
            with (
                mock.patch.object(TOOLS, 'require_context', return_value=ctx),
                mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)),
                mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={}),
                mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]),
                mock.patch.object(TOOLS, '_publish_one_page', return_value={'ok': True}),
                mock.patch.object(TOOLS, 'wait', side_effect=wait_once),
            ):
                result = TOOLS._batch_page_html_publish_progressive(deck, concurrency=1)
            self.assertEqual(result['status'], 'ok')
            phases = [c.args[0]['current_phase'] for c in ctx.emit.call_args_list]
            self.assertTrue(any('等待页面 [1]' in phase for phase in phases))
            self.assertTrue(any('已发布 1 页' in phase for phase in phases))

    def test_legacy_parallel_argument_still_generates_all_pages_serially(self):
        import threading

        with tempfile.TemporaryDirectory() as tmp:
            deck, _ = make_deck(Path(tmp))
            outline = json.dumps({'pages': [{'page_no': 1}, {'page_no': 2}]})
            (deck / 'outline.json').write_text(outline, encoding='utf-8')
            second_started = threading.Event()
            first_finished = threading.Event()
            generated = []
            runtime = mock.Mock()

            def capture(command, current_deck, page, **kwargs):
                if page == 1:
                    self.assertFalse(second_started.wait(timeout=0.05))
                    first_finished.set()
                else:
                    second_started.set()
                    self.assertTrue(first_finished.is_set())
                generated.append(page)
                (current_deck / 'pages' / f'page_{page:03d}.html').write_text(PAGE_HTML, encoding='utf-8')
                return 0, {'status': 'ok', 'page_no': page}

            runtime._capture_cmd.side_effect = capture
            with (
                mock.patch.object(TOOLS, '_load_sn_ppt_modules', return_value=(mock.Mock(), runtime)),
                mock.patch.object(TOOLS, '_load_slide_outline_briefs', return_value={}),
                mock.patch.object(TOOLS, '_ui_slot_order_list', return_value=[]),
                mock.patch.object(TOOLS, '_publish_one_page', return_value={'ok': True}),
            ):
                result = TOOLS._batch_page_html_publish_progressive(deck, concurrency=8)
            self.assertEqual(result['status'], 'ok')
            self.assertEqual(result['concurrency'], 1)
            self.assertEqual(result['submitted'], 2)
            self.assertEqual(generated, [1, 2])
            self.assertEqual((deck / 'outline.json').read_text(encoding='utf-8'), outline)
            self.assertEqual(len(list((deck / 'pages').glob('*.html'))), 2)


def test_saved_notes_move_visible_sources_below_script_and_keep_business_footer():
    html = ('<html><body><div class="wrapper"><p data-el="narrative">结果受样本范围限制</p>'
            '<p class="source" data-el="footer">来源：<a href="ref.pdf">资料.pdf 第1页</a></p>'
            '<p data-el="footer">欢迎交流</p></div><aside hidden data-el="speaker-notes">旧文稿</aside></body></html>')
    updated = TOOLS._insert_saved_notes_html(html, '我的讲稿')
    visible = updated.split('<aside hidden')[0]
    assert '资料.pdf' not in visible
    assert '结果受样本范围限制' in visible and '欢迎交流' in visible
    assert '我的讲稿\n\n【知识来源｜不朗读】\n来源：资料.pdf 第1页' in updated
    assert updated.count('data-el="speaker-notes"') == 1
    assert '旧文稿' not in updated
