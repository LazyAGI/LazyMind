import asyncio
import base64
import hashlib
import io
import json
from pathlib import Path
from unittest.mock import AsyncMock

import pytest
from fastapi import HTTPException
from pptx import Presentation
from pptx.util import Inches

from lazymind.chat.api import workflow_routes


@pytest.mark.parametrize('policy', ['paginate', 'preserve', 'strict'])
@pytest.mark.parametrize('outcome', ['clear', 'overlap'])
def test_export_passes_overflow_policy_and_returns_post_delivery_choice(tmp_path, monkeypatch, policy, outcome):
    cli = tmp_path / 'export.mjs'
    cli.write_text('')
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(cli))
    monkeypatch.setenv('LAZYMIND_SUBAGENT_WORKSPACE', str(tmp_path))
    monkeypatch.setattr(workflow_routes, 'editable_pptx_enabled', lambda: True)
    monkeypatch.setattr(workflow_routes, '_resolve_executable', lambda _: '/test/node')

    raw = _deck_bytes()
    _office_stub(monkeypatch, outcome)

    async def spawn(*args, **kwargs):
        assert args[args.index('--table-overflow') + 1] == policy
        deck = Path(args[args.index('--deck-dir') + 1])
        (deck / 'result.pptx').write_bytes(raw)
        process = AsyncMock()
        process.returncode = 0
        process.communicate.return_value = (json.dumps({
            'success': True, 'readabilityChoiceAvailable': policy == 'preserve',
            'continuationPages': 3 if policy == 'paginate' else 0,
        }).encode(), b'')
        return process

    monkeypatch.setattr(asyncio, 'create_subprocess_exec', spawn)
    request = workflow_routes.PptExportRequest(
        pages=[workflow_routes.PptExportPage(html='<table><tr><td>Content</td></tr></table>')],
        table_overflow=policy)
    result = asyncio.run(workflow_routes.export_ppt_from_html(request))
    assert Path(result.path).read_bytes() == raw
    assert result.status_code == (422 if outcome == 'overlap' else 200)
    assert result.headers['x-lazymind-pptx-quality'] == ('needs_revision' if outcome == 'overlap' else 'unavailable')
    assert result.headers['x-lazymind-pptx-sha256'] == hashlib.sha256(raw).hexdigest()
    assert result.headers['x-pptx-readability-choice'] == ('available' if policy == 'preserve' else 'none')
    assert result.headers['x-pptx-continuation-pages'] == ('3' if policy == 'paginate' else '0')
    asyncio.run(result.background())


@pytest.mark.parametrize('readability', [True, False])
def test_export_reports_content_constraint_separately_from_process_failure(tmp_path, monkeypatch, readability):
    cli = tmp_path / 'export.mjs'
    cli.write_text('')
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(cli))
    monkeypatch.setenv('LAZYMIND_SUBAGENT_WORKSPACE', str(tmp_path))
    monkeypatch.setattr(workflow_routes, 'editable_pptx_enabled', lambda: True)
    monkeypatch.setattr(workflow_routes, '_resolve_executable', lambda _: '/test/node')
    detail = (b'PPTX_READABILITY: table cannot fit at 14pt within the fixed page count'
              if readability else b'process failed')
    process = AsyncMock()
    process.returncode = 1
    process.communicate.return_value = (b'', detail)
    spawn = AsyncMock(return_value=process)
    monkeypatch.setattr(asyncio, 'create_subprocess_exec', spawn)
    req = workflow_routes.PptExportRequest(pages=[workflow_routes.PptExportPage(html='<div>Slide</div>')])
    with pytest.raises(HTTPException) as error:
        asyncio.run(workflow_routes.export_ppt_from_html(req))
    assert error.value.status_code == (422 if readability else 502)
    assert detail.decode() in error.value.detail
    assert spawn.await_count == 1
    assert list((tmp_path / '.ppt_on_demand').iterdir()) == []


def _write_local_bundle(root: Path, monkeypatch) -> None:
    (root / 'node_modules' / 'pptxgenjs').mkdir(parents=True)
    (root / 'node_modules' / 'playwright').mkdir(parents=True)
    (root / 'browsers' / 'chromium_headless_shell-1208' / 'chrome-headless-shell-linux64').mkdir(parents=True)
    (root / 'html_to_pptx.mjs').write_text('', encoding='utf-8')
    (
        root
        / 'browsers'
        / 'chromium_headless_shell-1208'
        / 'chrome-headless-shell-linux64'
        / 'chrome-headless-shell'
    ).write_text('', encoding='utf-8')
    platform_name, arch = workflow_routes._local_platform_target()
    (root / 'bundle-manifest.json').write_text(
        json.dumps({'platform': platform_name, 'arch': arch}),
        encoding='utf-8',
    )
    node = root / 'node'
    node.write_text('', encoding='utf-8')
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(root / 'html_to_pptx.mjs'))
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_NODE', str(node))
    monkeypatch.setenv('PLAYWRIGHT_BROWSERS_PATH', str(root / 'browsers'))


def test_local_editable_ppt_ignores_feature_flag_until_bundle_exists(tmp_path, monkeypatch):
    monkeypatch.setenv('LAZYMIND_RUNTIME_MODE', 'local')
    monkeypatch.setenv('LAZYMIND_OUTPUT_EDITABLE_PPT', 'true')
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(tmp_path / 'html_to_pptx.mjs'))

    assert workflow_routes.editable_pptx_enabled() is False


def test_local_editable_ppt_enables_after_bundle_is_detected(tmp_path, monkeypatch):
    monkeypatch.setenv('LAZYMIND_RUNTIME_MODE', 'local')
    monkeypatch.setenv('LAZYMIND_OUTPUT_EDITABLE_PPT', 'false')
    _write_local_bundle(tmp_path, monkeypatch)

    assert workflow_routes.editable_pptx_enabled() is True


def test_container_editable_ppt_still_uses_deploy_flag(monkeypatch):
    monkeypatch.setenv('LAZYMIND_RUNTIME_MODE', 'container')
    monkeypatch.setenv('LAZYMIND_OUTPUT_EDITABLE_PPT', 'true')

    assert workflow_routes.editable_pptx_enabled() is True


def test_generated_markdown_uses_shared_heading_normalization():
    source = '# 2026 报告\n## 1. 素材来源\n正文 2026 年\n```md\n## 2. 示例\n```\n### 二、结论\n'
    assert workflow_routes.normalize_generated_document(workflow_routes.GeneratedMarkdownRequest(text=source)) == {
        'text': '# 2026 报告\n## 素材来源\n正文 2026 年\n```md\n## 2. 示例\n```\n### 结论\n',
    }


def _deck_bytes():
    deck = Presentation()
    for n in (1, 2):
        slide = deck.slides.add_slide(deck.slide_layouts[6])
        slide.shapes.add_textbox(Inches(1), Inches(1), Inches(4), Inches(1)).text = f'Approved copy {n}'
        slide.notes_slide.notes_text_frame.text = f'Original notes {n}'
    output = io.BytesIO()
    deck.save(output)
    return output.getvalue()


def _office_stub(monkeypatch, outcome):
    from PIL import Image
    from lazymind.chat.engine.tools.file_resources import pptx_visual_review as visual

    def render(source, directory):
        if outcome == 'timeout':
            import subprocess
            raise subprocess.TimeoutExpired('office', 120)
        directory.mkdir(parents=True, exist_ok=True)
        count = 1 if outcome == 'missing_page' else 2
        images, records = [], []
        for n in range(1, count + 1):
            image = directory / f'page-{n:03d}.png'
            Image.new('RGB', (32, 18), 'white').save(image)
            images.append(image)
            records.append({'page': n, 'image_sha256': hashlib.sha256(image.read_bytes()).hexdigest(),
                            'issues': [{'shape_ids': [2], 'kind': 'rendered_text_overlap',
                                        'problem': 'overlap', 'fix': 'reflow'}]
                            if outcome == 'overlap' and n == 1 else []})
        (directory / 'rendered-checks.json').write_text(json.dumps({
            'source_sha256': hashlib.sha256(source.read_bytes()).hexdigest(), 'pages': records,
        }))
        return images

    monkeypatch.setattr(visual, 'render_pages', render)


@pytest.mark.asyncio
@pytest.mark.parametrize('outcome', ['clear', 'overlap', 'timeout', 'missing_page'])
async def test_existing_pptx_export_retains_failed_fallback_without_false_success(tmp_path, monkeypatch, outcome):
    import lazyllm
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **kw: pytest.fail('HTTP export must not select another model'))
    monkeypatch.setattr(workflow_routes, 'editable_pptx_enabled', lambda: pytest.fail('no HTML conversion needed'))
    _office_stub(monkeypatch, outcome)
    raw = _deck_bytes()
    result = await workflow_routes.export_ppt_from_html(workflow_routes.PptExportRequest(
        content_base64=base64.b64encode(raw).decode(), filename='native.pptx'))
    assert result.status_code == (422 if outcome == 'overlap' else 200)
    assert result.headers['x-lazymind-pptx-quality'] == ('needs_revision' if outcome == 'overlap' else 'unavailable')
    assert Path(result.path).read_bytes() == raw
    assert result.headers['x-lazymind-pptx-sha256'] == hashlib.sha256(raw).hexdigest()
    cost = json.loads(result.headers['x-lazymind-pptx-review-cost'])
    assert cost['render_calls'] == 1 and cost['model_requests'] == 0
    await result.background()
    assert not Path(result.path).exists()


@pytest.mark.asyncio
async def test_html_panel_export_checks_actual_converter_output_before_response(tmp_path, monkeypatch):
    import asyncio
    from types import SimpleNamespace

    raw = _deck_bytes()
    cli = tmp_path / 'export.mjs'
    cli.write_text('// configured executable')
    monkeypatch.setenv('LAZYMIND_SUBAGENT_WORKSPACE', str(tmp_path))
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(cli))
    monkeypatch.setattr(workflow_routes, '_resolve_executable', lambda _: 'node')
    monkeypatch.setattr(workflow_routes, 'editable_pptx_enabled', lambda: True)
    _office_stub(monkeypatch, 'overlap')

    async def convert(*args, **kwargs):
        directory = Path(args[args.index('--deck-dir') + 1])
        assert (directory / 'pages/page_001.notes.txt').read_text() == 'Approved notes'
        (directory / 'presentation.pptx').write_bytes(raw)

        async def communicate():
            return b'{"status":"ok"}', b''
        return SimpleNamespace(returncode=0, communicate=communicate)

    monkeypatch.setattr(asyncio, 'create_subprocess_exec', convert)
    response = await workflow_routes.export_ppt_from_html(workflow_routes.PptExportRequest(pages=[
        workflow_routes.PptExportPage(html='<html><body>One</body></html>', notes='Approved notes'),
        workflow_routes.PptExportPage(html='<html><body>Two</body></html>'),
    ]))
    assert response.status_code == 422 and response.headers['x-lazymind-pptx-quality'] == 'needs_revision'
    assert Path(response.path).read_bytes() == raw
    assert not list((tmp_path / '.ppt_on_demand').iterdir())
    await response.background()
