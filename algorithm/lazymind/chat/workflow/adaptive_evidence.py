"""Read frozen artifact content for both planning and anonymous comparison.

No network fetching or extra model calls. HTML uses the configured offline
renderer; locators are never visual evidence. File digests fence overwrites.
"""
from __future__ import annotations

import base64
import hashlib
import io
import json
import os
import re
import tempfile
from copy import deepcopy
from pathlib import Path
from xml.etree import ElementTree
from zipfile import BadZipFile, ZipFile

from PIL import Image

from lazymind.chat.service.utils.static_file_url import _upload_root
from .evaluation_budget import remaining_seconds, EvaluationTimeout

MAX_FILE_BYTES = 20 << 20
# A bundle includes final deliverables AND the upstream artifacts needed to
# verify their acceptance criteria. Four HTML slides plus their page prompts
# exceed 64k in ordinary use; truncating later slots made final acceptance
# permanently unknown. Keep a bounded allowance for the complete evidence set.
MAX_TEXT_CHARS = 256000
MAX_IMAGES_PER_BUNDLE = 8


class AdaptiveEvidenceUnavailable(RuntimeError):
    """The evaluator cannot inspect the selected deliverable reliably."""


def _inline_evidence_fonts(data: bytes) -> bytes:
    """Resolve hash-addressed Host fonts without granting document network access.

    The published HTML remains the evidence identity. Only the temporary render
    copy embeds a glyph subset of its verified resources, shared across aliases.
    """
    if b'/static-files/presentation-fonts/' not in data:
        return data
    from fontTools import subset
    from fontTools.ttLib import TTFont, TTLibError
    from lazymind.chat.engine.tools.file_resources.font_library import inline_shared_font_resource

    source = data.decode('utf-8')
    fonts = {}

    def replace_url(match):
        url = match[2]
        if url not in fonts:
            resource = inline_shared_font_resource(url)
            if resource is None:
                raise ValueError('Unrecognized shared font resource')
            raw = base64.b64decode(resource.split(',', 1)[1], validate=True)
            with TTFont(io.BytesIO(raw)) as font:
                options = subset.Options()
                options.layout_features = ['*']
                selected = subset.Subsetter(options=options)
                selected.populate(text=source)
                selected.subset(font)
                font.flavor = 'woff'
                output = io.BytesIO()
                font.save(output)
            fonts[url] = 'data:font/woff;base64,' + base64.b64encode(output.getvalue()).decode('ascii')
        return 'url(' + fonts[url] + ')'

    def replace_style(match):
        return re.sub(r'url\(([\"\']?)(/static-files/presentation-fonts/[^\s)\"\']+)\1\)',
                      replace_url, match[0])

    try:
        rendered = re.sub(r'<style\b[^>]*\bdata-lazymind-font-required=([\"\'])true\1[^>]*>'
                          r'[\s\S]*?</style>', replace_style, source, flags=re.I).encode('utf-8')
    except (ValueError, OSError, TTLibError) as exc:
        raise AdaptiveEvidenceUnavailable('HTML 共享字体无法读取或校验，不能替换字体后验收') from exc
    if len(rendered) > MAX_FILE_BYTES:
        raise AdaptiveEvidenceUnavailable('HTML 连同字体证据超过 20 MiB 渲染上限')
    return rendered


def _render_html(data: bytes, *, screenshots: bool = True, downloads: bool = False) -> tuple[bytes | None, dict]:
    """Render frozen bytes with the existing network/file/script-blocked adapter."""
    from .external_ppt_tools import ExternalToolError, _cli, _run

    if len(data) > MAX_FILE_BYTES:
        raise AdaptiveEvidenceUnavailable('HTML 产物超过 20 MiB 内容读取上限')
    data = _inline_evidence_fonts(data)
    try:
        node, cli = _cli(render=True)
        with tempfile.TemporaryDirectory(prefix='workflow-html-evidence-') as directory:
            source, output = Path(directory) / 'page.html', Path(directory) / 'page.png'
            source.write_bytes(data)
            flags = ([] if screenshots else ['--no-screenshots']) + (['--check-downloads'] if downloads else [])
            inspection = _run([node, str(Path(__file__).with_name('render_html_evidence.mjs')),
                               str(cli), str(source), str(output), *flags], timeout=remaining_seconds(45))
            if not screenshots:
                return None, inspection['downloads']
            # One image keeps the per-artifact evidence budget unchanged.
            views = []
            for media in ('screen', 'print'):
                with Image.open(str(output) + '-' + media + '.png') as rendered:
                    views.append(rendered.convert('RGB'))
            composite = Image.new('RGB', (max(view.width for view in views),
                                          sum(view.height for view in views)), 'white')
            offset = 0
            for view in views:
                composite.paste(view, (0, offset))
                offset += view.height
            encoded = io.BytesIO()
            composite.save(encoded, format='PNG')
            return encoded.getvalue(), inspection['downloads']
    except EvaluationTimeout:
        raise
    except (ExternalToolError, OSError) as exc:
        remaining_seconds(1)
        code = exc.code if isinstance(exc, ExternalToolError) else 'RENDER_OUTPUT_UNAVAILABLE'
        raise AdaptiveEvidenceUnavailable(f'HTML 产物离线渲染失败（{code}），不能以源码代替视觉验收') from exc


def _read_frozen_file(content: dict, workspace: str = '') -> tuple[bytes, str]:
    if content.get('error'):
        raise AdaptiveEvidenceUnavailable('产物内容不可读取：' + content['error'])
    path = Path(content.get('path', '')).resolve()
    roots = [Path(_upload_root()).resolve()]
    if workspace:
        roots.append(Path(workspace).resolve())
    if os.environ.get('LAZYMIND_SUBAGENT_WORKSPACE'):
        roots.append(Path(os.environ['LAZYMIND_SUBAGENT_WORKSPACE']).resolve())
    if not any(path.is_relative_to(root) for root in roots):
        raise AdaptiveEvidenceUnavailable('产物路径不在受管理的存储目录内')
    try:
        with path.open('rb') as file:
            if not path.is_file() or os.fstat(file.fileno()).st_size > MAX_FILE_BYTES:
                raise AdaptiveEvidenceUnavailable('产物不是普通文件或超过 20 MiB 内容读取上限')
            data = file.read(MAX_FILE_BYTES + 1)
    except OSError as exc:
        raise AdaptiveEvidenceUnavailable('产物文件不可读取') from exc
    if len(data) > MAX_FILE_BYTES:
        raise AdaptiveEvidenceUnavailable('产物超过 20 MiB 内容读取上限')
    if not content.get('sha256') or hashlib.sha256(data).hexdigest() != content['sha256']:
        raise AdaptiveEvidenceUnavailable('产物文件与评估快照不一致，不能比较已变更的内容')
    return data, path.suffix.lower()


def _image(data: bytes) -> str:
    try:
        with Image.open(io.BytesIO(data)) as image:
            if image.width * image.height > 32_000_000 or getattr(image, 'n_frames', 1) != 1:
                raise AdaptiveEvidenceUnavailable('超大图片或动态图需要专用的完整内容评估')
            image.load()
            image.thumbnail((1536, 1536))
            # Composite transparency on white, preserving the visible content.
            rgba = image.convert('RGBA')
            background = Image.new('RGBA', rgba.size, 'white')
            background.alpha_composite(rgba)
            output = io.BytesIO()
            background.convert('RGB').save(output, format='PNG')
    except (OSError, ValueError, Image.DecompressionBombError) as exc:
        raise AdaptiveEvidenceUnavailable('图片内容无法解码') from exc
    return 'data:image/png;base64,' + base64.b64encode(output.getvalue()).decode('ascii')


def _office_text(data: bytes, suffix: str) -> str:
    # Read native document text without executing macros, external links or scripts.
    with ZipFile(io.BytesIO(data)) as archive:
        entries = archive.infolist()
        if sum(item.file_size for item in entries) > 64 << 20:
            raise AdaptiveEvidenceUnavailable('文档解压后的内容超过读取上限')
        if suffix == '.docx':
            names = [item.filename for item in entries if item.filename == 'word/document.xml']
        elif suffix == '.pptx':
            names = sorted((item.filename for item in entries
                            if item.filename.startswith('ppt/slides/slide') and item.filename.endswith('.xml')),
                           key=lambda name: int(Path(name).stem.removeprefix('slide')))
        else:
            from openpyxl import load_workbook
            workbook = load_workbook(io.BytesIO(data), read_only=True, data_only=False, keep_links=False)
            try:
                rows = []
                length = 0
                for sheet in workbook:
                    rows.append('Sheet: ' + sheet.title)
                    for row in sheet.iter_rows():
                        text = ', '.join(f'{cell.coordinate}={cell.value}' for cell in row if cell.value is not None)
                        rows.append(text)
                        length += len(text)
                        if length > MAX_TEXT_CHARS:
                            return '\n'.join(rows)
                return '\n'.join(rows)
            finally:
                workbook.close()
        return '\n'.join(name + '\n' + ' '.join(ElementTree.fromstring(archive.read(name)).itertext()) for name in names)


class _Bundle:
    def __init__(self, side: str, workspace: str = '', *, html_renders: dict | None = None,
                 render_html: bool = False, check_downloads: bool = False):
        self.side = side
        self.workspace = workspace
        self.images: dict[str, dict] = {}
        self.html_renders = html_renders if html_renders is not None else {}
        self.remaining_text = MAX_TEXT_CHARS
        self.render_html = render_html
        self.check_downloads = check_downloads
        self.html_labels = []

    def image(self, data: bytes, label: str) -> str:
        digest = hashlib.sha256(data).hexdigest()
        if digest in self.images:
            self.images[digest]['labels'].append(label)
        else:
            if len(self.images) >= MAX_IMAGES_PER_BUNDLE:
                raise AdaptiveEvidenceUnavailable('图片数量超过单组评估上限，未进行不完整的图片比较')
            self.images[digest] = {'labels': [label], 'url': _image(data)}
        return self.side + ':' + digest[:16]

    def text(self, text: str) -> dict:
        limit = min(self.remaining_text, MAX_TEXT_CHARS)
        self.remaining_text -= min(len(text), limit)
        return {'text': text[:limit], 'truncated': len(text) > limit}

    def html(self, data: bytes, label: str) -> dict:
        digest = hashlib.sha256(data).hexdigest()
        self.html_labels.append(label)
        result = {'sourceSha256': digest, 'status': 'not_rendered',
                  'representation': 'HTML source/structure only; visual appearance has not been checked',
                  'downloadChecks': {'status': 'not_requested', 'inspected': 0, 'items': []}}
        if not self.render_html and not self.check_downloads:
            return result
        key = (digest, self.render_html, self.check_downloads)
        if key not in self.html_renders:
            self.html_renders[key] = _render_html(data, screenshots=self.render_html, downloads=self.check_downloads)
        pixels, downloads = self.html_renders[key]
        result['downloadChecks'] = downloads
        if self.render_html:
            result.update(image=self.image(pixels, label), status='rendered',
                          representation='Two stacked actual full-document HTML/CSS views at a 1600x900 viewport: '
                          'screen then print media. Scripts/external resources disabled. Print media is not '
                          'physical pagination. Pixels do not prove interaction; downloadChecks separately '
                          'records requested native downloads, not a general interaction verdict.')
        return result

    def file(self, content: dict, label: str) -> dict:
        data, suffix = _read_frozen_file(content, self.workspace)
        digest = hashlib.sha256(data).hexdigest()
        if suffix in ('.png', '.jpg', '.jpeg', '.webp', '.gif', '.bmp'):
            return {'kind': 'image', 'image': self.image(data, label), 'sha256': digest,
                    'representation': 'actual pixels, scaled to at most 1536px'}
        if suffix == '.pdf':
            import fitz
            try:
                document = fitz.open(stream=data, filetype='pdf')
            except fitz.FileDataError as exc:
                raise AdaptiveEvidenceUnavailable('PDF 内容无法解析') from exc
            with document:
                if document.needs_pass or not document.page_count:
                    raise AdaptiveEvidenceUnavailable('PDF 已加密或没有可读取页面')
                if document.page_count > MAX_IMAGES_PER_BUNDLE:
                    raise AdaptiveEvidenceUnavailable('PDF 页数超过完整视觉评估上限')
                pages = []
                for index, page in enumerate(document):
                    scale = min(1.5, 1536 / max(page.rect.width, page.rect.height))
                    pixels = page.get_pixmap(matrix=fitz.Matrix(scale, scale), alpha=False).tobytes('png')
                    pages.append({'page': index + 1, 'image': self.image(pixels, f'{label}, page {index + 1}'),
                                  **self.text(page.get_text())})
                return {'kind': 'pdf', 'pages': pages, 'sha256': digest}
        if suffix in ('.docx', '.pptx', '.xlsx'):
            return {'kind': 'document', 'representation': 'native text and formula expressions only; '
                    'visual layout and formula results not verified',
                    **self.text(_office_text(data, suffix)), 'sha256': digest}
        from lazymind.chat.config import CHAT_TEXT_EXTENSIONS
        if suffix in CHAT_TEXT_EXTENSIONS:
            rendered = {'rendered': self.html(data, label)} if suffix in ('.html', '.htm') else {}
            return {'kind': 'text', **self.text(data.decode('utf-8')), 'sha256': digest, **rendered}
        raise AdaptiveEvidenceUnavailable('该产物格式尚不支持内容评估：' + suffix)

    def artifacts(self, artifacts: list) -> list:
        result = []
        for index, artifact in enumerate(artifacts):
            remaining_seconds(45)
            item = deepcopy(artifact)
            label = f'{self.side}, slot={item.get("slotId", "")}, item={index + 1}'
            if item.get('id'):
                label += f', artifact={item["id"]}'
            value = item.get('value')
            inline_html = value.get('text') if isinstance(value, dict) else value
            # Complete HTML documents can supply visual evidence on request, regardless of slot name.
            # Ordinary prose, Markdown examples and JSON strings are not documents.
            if isinstance(inline_html, str) and re.match(
                r'\A[\s\ufeff]*(?:<!--[\s\S]*?-->\s*)*(?:<!doctype\s+html\b|<html(?:\s|>))',
                inline_html, re.I,
            ):
                item['renderedContent'] = self.html(inline_html.encode('utf-8'), label)
            locator = next((value.get(k) for k in ('path', 'image_url', 'url') if value.get(k)), None
                           ) if isinstance(value, dict) else None
            if isinstance(value, str) and '\n' not in value and value.startswith(('/', 'https://', 'http://')):
                locator = value
            content = item.pop('content', None)
            if locator or content:
                if not content:
                    raise AdaptiveEvidenceUnavailable('文件产物缺少内容快照，需要重新评估后再比较')
                try:
                    item['inspectedContent'] = self.file(content, label)
                except EvaluationTimeout:
                    raise
                except (ValueError, OSError, BadZipFile, ElementTree.ParseError) as exc:
                    raise AdaptiveEvidenceUnavailable('产物内容无法解析') from exc
                # This receipt comes from a successful managed-file read and hash
                # verification, not the producer's completion claim. Preserve it
                # when stripping locators for anonymous comparison.
                item['storageEvidence'] = {
                    'source': 'verified_managed_file',
                    'status': 'saved_and_readable',
                    'sha256': item['inspectedContent']['sha256'],
                    # Preserve the format fact after anonymizing the locator;
                    # extension is not proof of content quality or layout.
                    'fileExtension': Path(content['path']).suffix.lower(),
                }
                # Filenames and generation captions are not proof of actual content.
                item['value'] = {'metadataOnly': True}
            elif isinstance(value, str):
                item['value'] = self.text(value)
            elif value is not None:
                # Text artifacts normally arrive as {text: ...}; JSON artifacts
                # may contain nested strings/lists. Charge the same per-side
                # allowance for all of them, preserving small structured values.
                rendered = json.dumps(value, ensure_ascii=False)
                bounded = self.text(rendered)
                if bounded['truncated']:
                    item['value'] = {**bounded, 'representation': 'truncated JSON text; structure is incomplete'}
            result.append(item)
        return result


def prepare_adaptive_evidence(evidence: dict, *, workspace: str = '', render_html: bool = False,
                              check_downloads: bool = False) -> tuple[dict, list]:
    evidence = deepcopy(evidence)
    bundles = []
    # Reuse pixels only within this evidence read, after each file's own hash
    # validation. Independent evaluations keep their own evidence and judgments.
    html_renders = {}
    if evidence.get('reuse'):
        for step in evidence['reuse']:
            for phase in ('before', 'after', 'outputs'):
                bundle = _Bundle('reuse_' + step['stepId'] + '_' + phase, html_renders=html_renders,
                                 render_html=render_html, check_downloads=check_downloads)
                step[phase] = bundle.artifacts(step[phase])
                bundles.append(bundle)
    elif evidence.get('comparison'):
        for side in ('a', 'b'):
            bundle = _Bundle(side, html_renders=html_renders, render_html=render_html, check_downloads=check_downloads)
            evidence['comparison'][side] = bundle.artifacts(evidence['comparison'][side])
            bundles.append(bundle)
    elif evidence.get('publication'):
        # Old inputs and the proposed output are separate evidence populations,
        # just like the two sides of an adaptive comparison. A local edit of an
        # eight-page input must not consume a ninth image in the input's quota.
        # Keep both populations complete and retain the per-population limit.
        for side in ('inputs', 'outputs'):
            bundle = _Bundle('publication_' + side, workspace, html_renders=html_renders,
                             render_html=render_html, check_downloads=check_downloads)
            evidence['publication'][side] = bundle.artifacts(evidence['publication'][side])
            bundles.append(bundle)
    else:
        bundle = _Bundle('current', workspace, html_renders=html_renders,
                         render_html=render_html, check_downloads=check_downloads)
        raw = evidence.get('artifacts') or '[]'
        artifacts = json.loads(raw) if isinstance(raw, str) else raw
        if not isinstance(artifacts, list):
            raise AdaptiveEvidenceUnavailable('产物快照必须为列表')
        evidence['artifacts'] = bundle.artifacts(artifacts)
        bundles.append(bundle)
    reference_bundle = _Bundle('reference')
    for ref in evidence.get('references') or []:
        binary = ref.pop('contentBase64', None)
        if binary:
            data = base64.b64decode(binary, validate=True)
            if len(data) > MAX_FILE_BYTES:
                raise AdaptiveEvidenceUnavailable('参考图片超过读取上限')
            ref['image'] = reference_bundle.image(data, 'reference, material=' + ref['materialId'])
            ref['available'] = True
    bundles.append(reference_bundle)
    html_labels = [label for bundle in bundles for label in bundle.html_labels]
    if html_labels:
        evidence['htmlDownloadEvidence'] = {
            'status': 'requested' if check_downloads else 'not_requested', 'artifacts': html_labels,
        }
        evidence['htmlVisualEvidence'] = {
            'status': 'provided' if render_html else 'not_requested', 'artifacts': html_labels,
        }
    content = []
    for bundle in bundles:
        for digest, image in bundle.images.items():
            content.append({'type': 'text', 'text': 'Evidence image ' + bundle.side + ':' + digest[:16]
                            + ' — ' + '; '.join(image['labels'])})
            content.append({'type': 'image_url', 'image_url': {'url': image['url']}})
    history = [{'role': 'user', 'content': content}] if content else []
    return evidence, history


def pool_repeated_evidence(evidence: dict) -> dict:
    """Losslessly intern repeated artifact payloads, retaining every provenance field.

    Run after file verification and text budgeting. Never turn truncated evidence
    into complete evidence or share a cache between evaluations.
    """
    from collections import defaultdict
    result = deepcopy(evidence)
    occurrences = defaultdict(list)
    groups = [result.get('artifacts') or []]
    for step in result.get('reuse') or []:
        groups.extend(step.get(phase) or [] for phase in ('before', 'after', 'outputs'))
    for group in groups:
        for artifact in group:
            for field in ('value', 'inspectedContent'):
                if field not in artifact:
                    continue
                payload = artifact[field]
                key = json.dumps(payload, ensure_ascii=False, sort_keys=True, separators=(',', ':'))
                if len(key) >= 128:
                    occurrences[key].append((artifact, field, payload))
    pool = {}
    for entries in occurrences.values():
        if len(entries) < 2:
            continue
        reference = 'content_' + str(len(pool) + 1)
        pool[reference] = entries[0][2]
        for artifact, field, _ in entries:
            artifact[field] = {'evidenceContentRef': reference}
    if pool:
        result['evidenceContents'] = pool
    return result
