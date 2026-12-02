"""Normalize documents selected by the knowledge market's Go adapters for slicing."""

import csv
import hashlib
import io
import json
import unicodedata
from pathlib import Path, PurePosixPath
from tempfile import TemporaryDirectory

from lazymind.parsing.service.prebuilt_package import build_package


_DOCUMENT_LIMIT = 32 << 20
_SNAPSHOT_LIMIT = 512 << 20
_MANIFEST_LIMIT = 4 << 20
_MAX_DOCUMENTS = 1000
_MAX_PDF_PAGES = 1000
_SUFFIXES = {'.md', '.markdown', '.txt', '.csv', '.json', '.html', '.htm', '.pdf'}


def _has_control(text):
    return any(unicodedata.category(char) in {'Cc', 'Cs'} for char in text)


def _relative_path(value):
    if (not isinstance(value, str) or _has_control(value) or '\\' in value or ':' in value
            or any(part.casefold() in {'', '.', '..', '.git'} for part in value.split('/'))):
        raise ValueError('Catalog document has an invalid relative path')
    return PurePosixPath(value)


def _title(value):
    if not isinstance(value, str) or _has_control(value) or '\\' in value:
        raise ValueError('Catalog document has an invalid title')
    # The Go adapters may supply display paths; the release has one leaf title.
    title = value.rsplit('/', 1)[-1].strip()
    suffix = PurePosixPath(title).suffix
    if suffix.lower() in _SUFFIXES:
        title = title[:-len(suffix)].strip()
    if not title or len(title.encode('utf-8')) > 240:
        raise ValueError('Catalog document has an invalid title')
    return title


def _read_limited(path, limit):
    with path.open('rb') as stream:
        content = stream.read(limit + 1)
    if len(content) > limit:
        raise ValueError(f'Catalog file exceeds the size limit: {path.name}')
    return content


def _reject_json_constant(value):
    raise ValueError(f'Invalid JSON number: {value}')


def _catalog_documents(manifest):
    if isinstance(manifest, Path):
        if manifest.is_symlink() or not manifest.is_file():
            raise ValueError('Catalog adapter manifest must be a regular file')
        raw = _read_limited(manifest, _MANIFEST_LIMIT)
        try:
            manifest = json.loads(raw, parse_constant=_reject_json_constant)
        except (ValueError, RecursionError) as exc:
            raise ValueError('Catalog adapter manifest is not valid JSON') from exc
    documents = manifest.get('documents') if isinstance(manifest, dict) else None
    if not isinstance(documents, list) or not 1 <= len(documents) <= _MAX_DOCUMENTS:
        raise ValueError('Expected a catalog snapshot with 1 to 1000 documents')

    seen = set()
    for document in documents:
        if not isinstance(document, dict):
            raise ValueError('Invalid catalog document entry')
        path = _relative_path(document.get('path'))
        identity = path.as_posix()
        if identity in seen or len(identity.encode('utf-8')) > 255:
            raise ValueError('Catalog document has a duplicate or oversized identity')
        seen.add(identity)
        if path.suffix.lower() not in _SUFFIXES:
            raise ValueError(f'Catalog document has an unsupported format: {identity}')
        yield path, {
            'id': identity,
            'source_path': _relative_path(document.get('source_path')).as_posix(),
            'title': _title(document.get('title')),
        }


def _source_file(root, relative):
    path = root
    for part in relative.parts:
        path /= part
        if path.is_symlink():
            raise ValueError(f'Catalog input contains a symlink: {relative}')
    if not path.is_file():
        raise ValueError(f'Catalog input is missing or is not a regular file: {relative}')
    return path


def _pdf_text(content, path):
    from pypdf import PdfReader
    from pypdf.errors import PdfReadError

    pages = []
    total = 0
    try:
        pdf = PdfReader(io.BytesIO(content), strict=True)
        if pdf.is_encrypted:
            raise ValueError(f'Catalog PDF is encrypted: {path}')
        if len(pdf.pages) > _MAX_PDF_PAGES:
            raise ValueError(f'Catalog PDF exceeds the page limit: {path}')
        for page in pdf.pages:
            page_text = (page.extract_text() or '').strip()
            if page_text:
                total += len(page_text.encode('utf-8')) + (2 if pages else 0)
                if total > _DOCUMENT_LIMIT:
                    raise ValueError(f'Catalog PDF text exceeds the size limit: {path}')
                pages.append(page_text)
    except (PdfReadError, NotImplementedError, RecursionError) as exc:
        raise ValueError(f'Catalog PDF could not be read locally: {path}') from exc
    return '\n\n'.join(pages)


def _document_text(content, relative):
    suffix = relative.suffix.lower()
    if suffix == '.pdf':
        return _pdf_text(content, relative)
    try:
        text = content.decode('utf-8-sig').replace('\r\n', '\n').replace('\r', '\n')
    except UnicodeDecodeError as exc:
        raise ValueError(f'Catalog document is not UTF-8: {relative}') from exc
    if suffix in {'.html', '.htm'}:
        from bs4 import BeautifulSoup

        document = BeautifulSoup(text, 'html.parser')
        for element in document.find_all(['head', 'script', 'style', 'template']):
            element.decompose()
        return (document.body or document).get_text('\n', strip=True)
    if suffix == '.csv':
        has_text = False
        try:
            for row in csv.reader(io.StringIO(text, newline=''), strict=True):
                has_text = any(cell.strip() for cell in row) or has_text
        except csv.Error as exc:
            raise ValueError(f'Invalid catalog CSV: {relative}') from exc
        return text if has_text else ''
    if suffix == '.json':
        try:
            value = json.loads(text, parse_constant=_reject_json_constant)
        except (ValueError, RecursionError) as exc:
            raise ValueError(f'Invalid catalog JSON: {relative}') from exc
        if value is None or value in ({}, []) or (isinstance(value, str) and not value.strip()):
            return ''
    return text


def build_catalog_package(source_dir: Path, manifest: Path | dict, output_dir: Path, *, item_id: str,
                          source_revision: str, previous_manifest: Path | None = None) -> bool:
    """Build an incremental package from an adapter's local document snapshot."""
    if source_dir.is_symlink() or not source_dir.is_dir():
        raise ValueError('Catalog source must be a real directory')
    root = source_dir.resolve()
    documents = list(_catalog_documents(manifest))
    remaining_source = remaining_text = _SNAPSHOT_LIMIT
    with TemporaryDirectory(prefix='market-catalog-text-', dir=output_dir.parent) as temporary:
        staged = Path(temporary)
        details = {}
        for relative, metadata in documents:
            source = _source_file(root, relative)
            content = _read_limited(source, min(_DOCUMENT_LIMIT, remaining_source))
            remaining_source -= len(content)
            text = _document_text(content, relative)
            if not text.strip() or '\0' in text:
                raise ValueError(f'Catalog document has no text or contains a NUL: {relative}')
            normalized = text.encode('utf-8')
            if len(normalized) > min(_DOCUMENT_LIMIT, remaining_text):
                raise ValueError(f'Catalog document text exceeds the size limit: {relative}')
            remaining_text -= len(normalized)
            # Use a bounded local filename even if two inputs have the same stem.
            filename = hashlib.sha256(metadata['id'].encode('utf-8')).hexdigest() + '.md'
            (staged / filename).write_bytes(normalized)
            details[filename] = metadata
        return build_package(staged, output_dir, item_id=item_id, source_revision=source_revision,
                             previous_manifest=previous_manifest, document_metadata=details)
