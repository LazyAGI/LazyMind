"""Read frozen artifact content for both planning and anonymous comparison.

No network fetching, tools, or extra model calls. Locators are never treated as
visual evidence. File digests fence overwrites between capture and evaluation.
"""
from __future__ import annotations

import base64
import hashlib
import io
import json
import os
from copy import deepcopy
from pathlib import Path
from xml.etree import ElementTree
from zipfile import BadZipFile, ZipFile

from PIL import Image

from lazymind.chat.service.utils.static_file_url import _upload_root

MAX_FILE_BYTES = 20 << 20
MAX_TEXT_CHARS = 64000
MAX_IMAGES_PER_BUNDLE = 8


class AdaptiveEvidenceUnavailable(RuntimeError):
    """The evaluator cannot inspect the selected deliverable reliably."""


def _read_frozen_file(content: dict) -> tuple[bytes, str]:
    if content.get('error'):
        raise AdaptiveEvidenceUnavailable('产物内容不可读取：' + content['error'])
    path = Path(content.get('path', '')).resolve()
    roots = [Path(_upload_root()).resolve()]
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
    def __init__(self, side: str):
        self.side = side
        self.images: dict[str, dict] = {}
        self.remaining_text = MAX_TEXT_CHARS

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

    def file(self, content: dict, label: str) -> dict:
        data, suffix = _read_frozen_file(content)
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
            return {'kind': 'text', **self.text(data.decode('utf-8')), 'sha256': digest}
        raise AdaptiveEvidenceUnavailable('该产物格式尚不支持内容评估：' + suffix)

    def artifacts(self, artifacts: list) -> list:
        result = []
        for index, artifact in enumerate(artifacts):
            item = deepcopy(artifact)
            label = f'{self.side}, slot={item.get("slotId", "")}, item={index + 1}'
            if item.get('id'):
                label += f', artifact={item["id"]}'
            value = item.get('value')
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
                except (ValueError, OSError, BadZipFile, ElementTree.ParseError) as exc:
                    raise AdaptiveEvidenceUnavailable('产物内容无法解析') from exc
                # This receipt comes from a successful managed-file read and hash
                # verification, not the producer's completion claim. Preserve it
                # when stripping locators for anonymous comparison.
                item['storageEvidence'] = {
                    'source': 'verified_managed_file',
                    'status': 'saved_and_readable',
                    'sha256': item['inspectedContent']['sha256'],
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


def prepare_adaptive_evidence(evidence: dict) -> tuple[dict, list]:
    evidence = deepcopy(evidence)
    bundles = []
    if evidence.get('comparison'):
        for side in ('a', 'b'):
            bundle = _Bundle(side)
            evidence['comparison'][side] = bundle.artifacts(evidence['comparison'][side])
            bundles.append(bundle)
    else:
        bundle = _Bundle('current')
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
    content = []
    for bundle in bundles:
        for digest, image in bundle.images.items():
            content.append({'type': 'text', 'text': 'Evidence image ' + bundle.side + ':' + digest[:16]
                            + ' — ' + '; '.join(image['labels'])})
            content.append({'type': 'image_url', 'image_url': {'url': image['url']}})
    history = [{'role': 'user', 'content': content}] if content else []
    return evidence, history
