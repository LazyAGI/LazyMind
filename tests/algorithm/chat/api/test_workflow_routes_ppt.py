import json
import asyncio
from pathlib import Path
from unittest.mock import AsyncMock

import pytest
from fastapi import HTTPException

from lazymind.chat.api import workflow_routes


@pytest.mark.parametrize('policy', ['paginate', 'preserve', 'strict'])
def test_export_passes_overflow_policy_and_returns_post_delivery_choice(tmp_path, monkeypatch, policy):
    cli = tmp_path / 'export.mjs'
    cli.write_text('')
    monkeypatch.setenv('LAZYMIND_PPT_EXPORT_CLI', str(cli))
    monkeypatch.setenv('LAZYMIND_SUBAGENT_WORKSPACE', str(tmp_path))
    monkeypatch.setattr(workflow_routes, 'editable_pptx_enabled', lambda: True)
    monkeypatch.setattr(workflow_routes, '_resolve_executable', lambda _: '/test/node')

    async def spawn(*args, **kwargs):
        assert args[args.index('--table-overflow') + 1] == policy
        deck = Path(args[args.index('--deck-dir') + 1])
        (deck / 'result.pptx').write_bytes(b'exported-file')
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
    assert Path(result.path).read_bytes() == b'exported-file'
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
