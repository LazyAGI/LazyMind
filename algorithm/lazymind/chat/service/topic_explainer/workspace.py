"""Conversation-owned files and read-only source mounts for a generic authoring agent."""
from bisect import bisect_right
from collections import OrderedDict
from contextlib import contextmanager
from io import BytesIO
from tempfile import TemporaryDirectory, NamedTemporaryFile
from difflib import SequenceMatcher
from itertools import accumulate
from pathlib import Path, PurePosixPath
from typing import List
from urllib.parse import quote, urlsplit
import re
import json
import time
import threading
import hashlib

import regex
from requests import HTTPError
from bs4 import BeautifulSoup
from pydantic import ConfigDict
from typing_extensions import TypedDict

from lazyllm.tools import fc_register
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.tools.file_resources.text_window import read_lines_window, split_logical_lines
from lazymind.chat.engine.tools.infra import fetch_url_content as fetch_web_url
from lazymind.chat.engine.tools._utils import absolute_url
from lazymind.chat.engine.tools.file_resources.store import FileResourceStore, workspace_for_request
from lazymind.chat.engine.tools.file_resources.tools import _read_file
from .architecture import compile_figures
from .publishing import prepare_html, section_headings
from .sources import build_source_tools, _visual_observation, _read_pdf_visual, _read_pdf_text_layout
from .sources import render_pdf_image, pdf_region_tuple, raster_png
from lazymind.chat.engine.tools.infra.web_search_support import fetch_paper_figure
from lazymind.chat.engine.tools.infra.core_api_client import download_document_file, get_core_api
from .reading import WORK_SOURCE_WINDOW_BYTES, html_prose, serialized_text_window
from .html_preview import inspect_work_html, render_html, validate_controls, validate_measure
from lazymind.chat.service.utils.file_validation import validate_and_resolve_files
from lazymind.chat.engine.attachment_reader import is_chat_image_file
from lazymind.vision_model import VisionModelUnavailable


_TEMPLATE_ROOT = '/templates/architecture'
_TEMPLATE_FILES = {name: Path(__file__).with_name('architecture_templates') / name
                   for name in ('guide.md', 'moe.json', 'mhc.json')}


class _LineEdit(TypedDict):
    __pydantic_config__ = ConfigDict(extra='forbid', strict=True)

    start_line: int
    end_line: int
    new_text: str


_ARXIV_ID = r'(?:\d{4}\.\d{4,5}|[a-z][a-z.-]*/\d{7})(?:v[1-9]\d*)?'
_ARXIV_HOSTS = {'arxiv.org', 'www.arxiv.org'}
_PDF_PAGE_MARKER = re.compile(r'<!-- page:([1-9]\d*) -->')


def _arxiv_paper_id(url, kind):
    parsed = urlsplit(url)
    if parsed.scheme not in ('http', 'https') or parsed.netloc.lower() not in _ARXIV_HOSTS:
        return None
    if parsed.query or parsed.fragment:
        return None
    match = re.fullmatch(fr'/(?:{kind})/({_ARXIV_ID})(?:\.pdf)?/?', parsed.path)
    return match.group(1) if match else None


def _same_arxiv_revision(paper, result):
    returned = _arxiv_paper_id(result.get('final_url') or '', 'html')
    if not returned or result.get('source_status') != 'ok':
        return False
    return (
        returned == paper
        or (not re.search(r'v\d+$', paper) and re.fullmatch(re.escape(paper) + r'v[1-9]\d*', returned) is not None)
    )


def _work_revision(content):
    return hashlib.sha256(content.encode('utf-8')).hexdigest()


def _html_line_changes(previous, current):
    before = previous.splitlines(keepends=True)
    after = current.splitlines(keepends=True)
    # Typical article edits touch a small region amid many repeated HTML tags.
    start, old_end, new_end = 0, len(before), len(after)
    while start < min(old_end, new_end) and before[start] == after[start]:
        start += 1
    while min(old_end, new_end) > start and before[old_end - 1] == after[new_end - 1]:
        old_end -= 1
        new_end -= 1
    matcher = SequenceMatcher(None, before[start:old_end], after[start:new_end], autojunk=False)
    unchanged = sum(block.size for block in matcher.get_matching_blocks())
    return {'lines_added': new_end - start - unchanged, 'lines_removed': old_end - start - unchanged}


def _logical_line_spans(content):
    """Map the existing numbered read view back to exact source characters."""
    offset = 0
    for physical, with_ending in zip(content.splitlines(), content.splitlines(keepends=True)):
        start = offset
        for fragment in split_logical_lines(physical) or ['']:
            end = start + len(fragment)
            yield start, end
            start = end
        offset += len(with_ending)


def _edit_source_line(content, old):
    candidates = [line.strip() for line in old.split('\n', 6)[:6]]
    for size in (80, 40, 24, 16):
        for line in candidates:
            if len(line) < size:
                continue
            for fragment in (line[:size], line[-size:]):
                position = content.find(fragment)
                if position >= 0 and content.find(fragment, position + 1) < 0:
                    return next((index for index, (start, end) in enumerate(_logical_line_spans(content), 1)
                                 if start <= position < end), None)
    return None


def _apply_line_edits(content, revision, line_edits):
    if revision != _work_revision(content):
        raise ToolExecutionError('No edits were saved. Read the current source lines and use their revision.')
    if not isinstance(line_edits, list) or not line_edits:
        raise ToolExecutionError('line_edits must be a nonempty list of line replacements.')
    spans = list(_logical_line_spans(content))
    patches = []
    for index, item in enumerate(line_edits, 1):
        if not isinstance(item, dict) or set(item) != {'start_line', 'end_line', 'new_text'}:
            raise ToolExecutionError(f'Line edit {index}: use start_line, end_line and new_text.')
        first, last, replacement = item['start_line'], item['end_line'], item['new_text']
        if (type(first) is not int or type(last) is not int or not 1 <= first <= last <= len(spans)
                or not isinstance(replacement, str)):
            raise ToolExecutionError(f'Line edit {index}: use an existing inclusive line range and string replacement.')
        patches.append((first, last, replacement))
    patches.sort(key=lambda item: item[0])
    if any(left[1] >= right[0] for left, right in zip(patches, patches[1:])):
        raise ToolExecutionError('No edits were saved. Line ranges cannot overlap.')
    parts, cursor = [], 0
    for first, last, replacement in patches:
        start, end = spans[first - 1][0], spans[last - 1][1]
        parts.extend((content[cursor:start], replacement))
        cursor = end
    return ''.join([*parts, content[cursor:]])


def _bounded_web_page(result, links_offset):
    """Page the complete snapshot without turning oversized prose into excerpts."""
    if not isinstance(result.get('content'), str):
        return result
    links = result.get('links', [])
    page = {**result, 'content': '', 'links': [],
            'links_read': {'offset': links_offset, 'total_links': len(links), 'next_offset': None}}

    def size(value):
        return len(json.dumps(value, ensure_ascii=False).encode('utf-8'))
    for index in range(links_offset, len(links)):
        candidate = {**page, 'links': page['links'] + [links[index]]}
        if page['links'] and size(candidate) > 16 * 1024:
            page['links_read']['next_offset'] = index
            break
        page = candidate
    content = result['content']

    def window(length):
        current = {**page, 'content': content[:length]}
        if length < len(content):
            current['content_truncated'] = True
            current['content_read'] = {**result['content_read'], 'more': True,
                                       'next_offset': result['content_read']['offset'] + length}
        return current

    if size(window(min(1, len(content)))) > 48 * 1024:
        raise ToolExecutionError('Page metadata or one link exceeds the readable response budget.')
    low, high = 0, len(content)
    while low < high:
        middle = (low + high + 1) // 2
        if size(window(middle)) <= 48 * 1024:
            low = middle
        else:
            high = middle - 1
    return window(low)


class ExplainerWorkspace:
    def __init__(self, store, owner, conversation, request, vision_model=None):
        self.store, self.path = store, store.path(owner, conversation)
        self.state = store.read(self.path)
        self.changed, self.pending = False, None
        self.source_tools = {t.__name__: t for t in build_source_tools(request, vision_model=vision_model)}
        self.catalog = self.source_tools['list_sources']()
        self.source_cache, self.visual_cache = {}, {}
        self.prose_cache = {}
        self.author_can_view = None
        self.author_image_refs = {}
        self._source_pixels = OrderedDict()
        self._source_pixels_lock = threading.Lock()
        self._knowledge_directory = None
        self._knowledge_lock = threading.Lock()
        self.web_content_cache = {}
        self._html_figure_urls = set()
        self._unavailable_arxiv_html = set()
        self._web_fetch_locks, self._web_fetch_lock_guard = {}, threading.Lock()
        self.request, self.vision_model = request, vision_model
        self.owner, self.conversation = owner, conversation
        files = request.message.files or {}
        self.attachments = [path for turn in sorted((k for k in files if k.isdigit()), key=int) for path in files[turn]]
        if 'files' not in self.state and self.state.get('sections'):
            # Import old authoring state once, retaining all historical publication data.
            published = self.state.get('published') or {}
            body = '\n'.join(self.state['sections'].values())
            html = ('<!doctype html><html><head><meta charset="utf-8"><style>'
                    + published.get('css', '') + '</style></head><body><main>' + body
                    + '</main><script>' + published.get('javascript', '') + '</script></body></html>')
            files = {'/work/article.html': html}
            notes = '\n\n'.join(f'{key}\n{value}' for key, value in self.state.get('notes', {}).items())
            if notes:
                files['/work/legacy-notes.txt'] = notes
            if self.state.get('plan'):
                files['/work/legacy-plan.txt'] = self.state['plan']
            self.state = store.update(self.path, self.state, files=files)

    def close(self):
        if self._knowledge_directory is not None:
            self._knowledge_directory.cleanup()
            self._knowledge_directory = None
        self._source_pixels.clear()

    @staticmethod
    def normalize(path):
        path = '/' + path.lstrip('/')
        if '\x00' in path or '\\' in path or '..' in PurePosixPath(path).parts:
            raise ToolExecutionError('Use a virtual path inside /work or /sources; traversal is not allowed.')
        return str(PurePosixPath(path))

    def manifest(self):
        return {'roots': {'/sources': 'Read-only attachments, selected knowledge bases, and fetched PDFs '
                                      'under /sources/web.',
                          '/templates/architecture': 'Paper figure guide and examples (read-only).',
                          '/work': 'Editable UTF-8 files. Choose your own file names and structure.'},
                'existing_work_files': len(self.state.get('files', {}))}

    def _save(self, files):
        self.state = self.store.update(self.path, self.state, files=files)
        self.changed, self.pending = True, None
        self.prose_cache.clear()  # A figure can reference a separately edited graph file.

    def _web_store(self):
        return FileResourceStore(workspace_for_request(self.owner, self.conversation))

    def _web_resource(self, path):
        parts = PurePosixPath(path).parts
        if len(parts) != 4 or not re.fullmatch(r'fr_[a-zA-Z0-9]+', parts[3]):
            raise ToolExecutionError('Unknown web source path. Use list to discover fetched PDFs.')
        manifest = self._web_store().load_manifest(parts[3])
        if not manifest or not manifest.get('source_url'):
            raise ToolExecutionError('Unknown web source in this conversation.')
        return manifest

    def fetch(self, url, offset=0, limit=None, links_offset=0, representation='auto'):
        if type(links_offset) is not int or links_offset < 0:
            raise ValueError('links_offset must be a non-negative integer')
        if representation not in ('auto', 'requested'):
            raise ToolExecutionError('representation must be auto or requested.')
        requested = absolute_url(url)
        if requested in self._html_figure_urls:
            try:
                pixels = raster_png(BytesIO(fetch_paper_figure(requested)))
            except (ValueError, OSError) as exc:
                raise ToolExecutionError('Could not load this original figure. Use the corresponding PDF.') from exc
            name = hashlib.sha256(pixels).hexdigest() + '.png'
            folder = self.path.parent / 'source-figures'
            folder.mkdir(mode=0o700, parents=True, exist_ok=True)
            with NamedTemporaryFile(dir=folder, delete=False) as image:
                temporary = Path(image.name)
            try:
                temporary.write_bytes(pixels)
                temporary.replace(folder / name)
            finally:
                temporary.unlink(missing_ok=True)
            return {'path': '/sources/figures/' + name, 'source_url': requested,
                    'read_hint': 'Use view_image with page=0 or embed with img data-source-path.'}
        try:
            paper = _arxiv_paper_id(requested, 'abs|pdf') if representation == 'auto' else None
            candidate = f'https://arxiv.org/html/{paper}' if paper else None
            with self._web_fetch_lock_guard:
                lock = self._web_fetch_locks.setdefault(candidate or requested, threading.Lock())
            fetch_args = dict(offset=offset, limit=12000 if limit is None else limit,
                              content_cache=self.web_content_cache, max_text_length=24000,
                              prefer_main_content=True, native_pdf=True)
            with lock:
                result = None
                if candidate and candidate not in self._unavailable_arxiv_html:
                    try:
                        html = fetch_web_url(candidate, **fetch_args)
                    except HTTPError as exc:
                        if exc.response is None or exc.response.status_code not in (404, 410):
                            raise
                    else:
                        if _same_arxiv_revision(paper, html):
                            result = {**html, 'requested_url': requested, 'representation': 'arxiv_html'}
                    if result is None:
                        self._unavailable_arxiv_html.add(candidate)
                if result is None:
                    result = fetch_web_url(url, **fetch_args)
        except ValueError as exc:
            raise ToolExecutionError(str(exc)) from exc
        html_paper = _arxiv_paper_id(result.get('final_url') or '', 'html')
        if html_paper and result.get('source_status') == 'ok':
            result = {**result, 'pdf_url': f'https://arxiv.org/pdf/{html_paper}'}
        if result.get('file_id'):
            path = '/sources/web/' + result['file_id']
            self._web_resource(path)
            if result.get('parse_status') == 'ready':
                read_hint = ('Use read or grep for extracted PDF text. Use view_image for figures, '
                             'scanned pages or equations missing from the text; mode=state returns the native '
                             'labels and their positions on a physical page without vision.')
            else:
                read_hint = 'Use view_image(path, page) to inspect a page of the original PDF.'
            result = {**result, 'path': path, 'read_hint': read_hint}
        bounded = _bounded_web_page(result, links_offset)
        self._html_figure_urls.update(
            link['target_url'] for link in bounded.get('links', []) if link.get('kind') == 'figure'
        )
        return bounded

    def _source(self, path):
        parts = PurePosixPath(path).parts
        if len(parts) == 4 and parts[1:3] == ('sources', 'attachments'):
            if parts[3] not in {a['id'] for a in self.catalog['attachments']}:
                raise ToolExecutionError('Unknown attachment path. Use list to discover sources.')
            return parts[3], ''
        if len(parts) == 5 and parts[1:3] == ('sources', 'knowledge'):
            if parts[3] not in self.catalog['knowledge_base_ids']:
                raise ToolExecutionError('This knowledge base is not selected.')
            return parts[3], parts[4]
        raise ToolExecutionError('Unknown source path. Use list to discover files.')

    def listing(self, path='/', page_token=''):
        path = self.normalize(path)
        if path.startswith('/sources/knowledge/'):
            parts = PurePosixPath(path).parts
            if len(parts) != 4:
                raise ToolExecutionError('List a knowledge-base directory, not a document.')
            result = self.source_tools['list_knowledge_documents'](parts[3], page_token=page_token)
            return {'path': path, 'entries': [{'path': f'{path}/{d["document_id"]}', 'name': d['name'],
                                              'kind': 'file'} for d in result['documents']],
                    'next_page_token': result['next_page_token']}
        if path == '/':
            entries = [{'path': p, 'kind': 'directory'} for p in ['/sources', '/work', '/templates']]
        elif path == '/templates':
            entries = [{'path': _TEMPLATE_ROOT, 'kind': 'directory'}]
        elif path == _TEMPLATE_ROOT:
            entries = [{'path': f'{path}/{name}', 'kind': 'file'} for name in _TEMPLATE_FILES]
        elif path == '/sources':
            entries = [{'path': '/sources/' + p, 'kind': 'directory'}
                       for p in ['attachments', 'knowledge', 'web', 'figures']]
        elif path == '/sources/figures':
            entries = [{'path': path + '/' + file.name, 'kind': 'file'}
                       for file in sorted((self.path.parent / 'source-figures').glob('*.png'))]
        elif path == '/sources/web':
            store = self._web_store()
            manifests = (store.load_manifest(item['file_id']) or {} for item in store.load_index())
            entries = [{'path': '/sources/web/' + item['file_id'], 'name': item.get('display_name'),
                        'kind': 'file', 'source_url': item['source_url'], 'parse_status': item.get('parse_status')}
                       for item in manifests if item.get('source_url')]
        elif path == '/sources/attachments':
            entries = [{'path': '/sources/attachments/' + a['id'], 'name': a['name'], 'kind': 'file'}
                       for a in self.catalog['attachments']]
        elif path == '/sources/knowledge':
            entries = [{'path': '/sources/knowledge/' + kb, 'kind': 'directory'}
                       for kb in self.catalog['knowledge_base_ids']]
        elif path == '/work' or path.startswith('/work/'):
            children = {}
            for name, content in self.state.get('files', {}).items():
                if name.startswith(path + '/'):
                    tail = name[len(path) + 1:]
                    child = path + '/' + tail.split('/')[0]
                    children[child] = {'path': child, 'kind': 'directory' if '/' in tail else 'file'}
                    if '/' not in tail:
                        children[child]['bytes'] = len(content.encode('utf-8'))
            entries = [children[key] for key in sorted(children)]
        else:
            raise ToolExecutionError('Unknown directory.')
        try:
            start = max(0, int(page_token or 0))
        except ValueError as exc:
            raise ToolExecutionError('Use the returned next_page_token.') from exc
        return {'path': path, 'entries': entries[start:start + 50],
                'next_page_token': str(start + 50) if start + 50 < len(entries) else ''}

    def _file(self, path):
        path = self.normalize(path)
        if not path.startswith('/work/') or path not in self.state.get('files', {}):
            raise ToolExecutionError('Workspace file not found. Use list to find an existing file.')
        return self.state['files'][path]

    def _prose(self, path):
        content = self._file(path)
        if not path.lower().endswith(('.html', '.htm')):
            return content, {}
        revision = _work_revision(content)
        cached = self.prose_cache.get(path)
        if cached is not None and cached[0] == revision:
            return cached[1], cached[2]
        soup = BeautifulSoup(content, 'html.parser')
        compile_figures(soup, path, self._file)
        for tag in soup.select('style, script, head, #lm-reader, [data-lm-runtime]'):
            tag.decompose()
        main = soup.find('main')
        headings = section_headings(main if main is not None else soup)
        entries = {}
        truncated = len(headings) > 32
        for tag in headings[:32]:
            title = tag.get_text(' ', strip=True)
            truncated = truncated or len(title) > 160
            entries[id(tag)] = {'level': int(tag.name[1]), 'title': title[:160]}
        text = html_prose(soup, entries)
        contents = {'contents': list(entries.values()), 'contents_truncated': truncated}
        self.prose_cache[path] = revision, text, contents
        return text, contents

    def read(self, path, offset=1, limit=150, view='source'):
        path = self.normalize(path)
        if view not in {'source', 'text'}:
            raise ToolExecutionError('Use view=source for exact file lines or view=text for work-file prose review.')
        if path in {'/sources', '/sources/attachments', '/sources/knowledge', '/sources/web'}:
            raise ToolExecutionError(
                f"This is a directory. Use list('{path}') and select a file for read or grep. "
                'Web PDFs have file paths; for an HTML page continue url_fetch with its next offset.'
            )
        if view == 'text':
            content, contents = self._prose(path)
            start = max(1, offset)
            # Keep review windows below the profile's first-exposure cap.
            text, next_offset = serialized_text_window(content, start - 1, budget=12 * 1024)
            if next_offset is not None:
                boundary = text.rfind('\n') + 1
                if boundary and boundary >= len(text) // 2:
                    text = text[:boundary]
                    next_offset = start - 1 + boundary
            continuation = {}
            if next_offset is not None:
                next_offset += 1
                continuation['continue_with'] = {'path': path, 'offset': next_offset, 'view': 'text'}
            return {'path': path, 'view': 'text', 'text': text, 'offset': start,
                    'read_argument': 'path',
                    'offset_unit': 'characters', 'next_offset': next_offset,
                    'total_characters': len(content), 'eof': next_offset is None,
                    **continuation,
                    **(contents if start == 1 else {}),
                    'hint': 'Use grep(view=text) to locate a paragraph. Use view=source for exact edit matches.'}
        if path.startswith(_TEMPLATE_ROOT + '/'):
            resource = _TEMPLATE_FILES.get(path[len(_TEMPLATE_ROOT) + 1:])
            if resource is None:
                raise ToolExecutionError('Unknown architecture template. List /templates/architecture.')
            window = read_lines_window(split_logical_lines(resource.read_text(encoding='utf-8')),
                                       offset=offset, limit=limit, byte_budget=WORK_SOURCE_WINDOW_BYTES)
            return {'path': path, 'read_argument': 'path', **window}
        if path.startswith('/sources/web/'):
            manifest = self._web_resource(path)
            result = _read_file(manifest['file_id'], offset, limit, resources_only=True)
            return {'path': path, 'read_argument': 'path', 'source_url': manifest['source_url'], **result}
        if path.startswith('/sources/'):
            source, document = self._source(path)
            result = self.source_tools['read_source'](source, document_id=document, offset=offset, limit=limit)
            return {'path': path, 'read_argument': 'path', **result}
        # This profile allows 64 KiB at first exposure; keep the numbered source
        # window comfortably below that after serialization. Source mounts retain
        # their original limits and authorization paths.
        content = self._file(path)
        result = read_lines_window(split_logical_lines(content), offset=offset, limit=limit,
                                   byte_budget=WORK_SOURCE_WINDOW_BYTES)
        return {'path': path, 'read_argument': 'path', 'revision': _work_revision(content), **result}

    def _lines(self, path):
        if path.startswith('/work/'):
            return split_logical_lines(self._file(path))
        if path not in self.source_cache:
            lines, offset = [], 1
            while offset is not None:
                result = self.read(path, offset, 4000)
                lines.extend(match.group(1) for line in result['text'].splitlines()
                             if (match := re.match(r'^\d+: (.*)$', line)))
                offset = result.get('next_offset')
            self.source_cache[path] = lines
        return self.source_cache[path]

    def grep(self, path, pattern, offset=1, limit=10, context_lines=2, view='preview'):
        path = self.normalize(path)
        if view not in ('preview', 'source', 'text') or (view != 'preview' and not path.startswith('/work/')):
            raise ToolExecutionError('Use view=preview for sources, or view=source or view=text for /work.')
        if not pattern or len(pattern) > 300:
            raise ToolExecutionError('Use a nonempty regular-expression pattern of at most 300 characters.')
        try:
            compiled = regex.compile(pattern, regex.IGNORECASE)
        except regex.error as exc:
            raise ToolExecutionError(f'Invalid pattern: {exc}') from exc
        content = self._file(path) if view == 'source' else None
        text_offsets = None
        if view == 'text':
            prose, _ = self._prose(path)
            lines = prose.split('\n')
            text_offsets = list(accumulate((len(line) + 1 for line in lines), initial=1))
        else:
            lines = split_logical_lines(content) if content is not None else self._lines(path)
        page_lines, page_numbers = [], []
        if path.startswith('/sources/web/') and self._web_resource(path).get('physical_page_markers'):
            for index, line in enumerate(lines):
                if marker := _PDF_PAGE_MARKER.fullmatch(line):
                    page_lines.append(index)
                    page_numbers.append(int(marker[1]))
        budget = 24 * 1024 if view == 'source' else 9000
        start, context, hits = max(1, offset), max(0, min(5, context_lines)), []
        size, next_offset = 0, None
        started = time.monotonic()
        for i in range(start - 1, len(lines)):
            if time.monotonic() - started > 5:
                next_offset = i + 1
                break
            try:
                matched = compiled.search(lines[i], timeout=0.05)
            except TimeoutError as exc:
                raise ToolExecutionError('Search pattern exceeded its time budget. Simplify the pattern.') from exc
            if not matched:
                continue
            # Context is a bounded preview; exact full text is available through read.
            hit = {'path': path, 'line': i + 1, 'text': lines[i][:500],
                   'context': [{'line': j + 1, 'text': lines[j][:300]}
                               for j in range(max(0, i - context), min(len(lines), i + context + 1))]}
            page_index = bisect_right(page_lines, i)
            if page_index:
                hit['physical_page'] = page_numbers[page_index - 1]
            if text_offsets is not None:
                hit['text_offset'] = text_offsets[i]
            if view == 'source':
                hit['text'] = lines[i]
                hit['text_complete'] = True
            added = len(json.dumps(hit, ensure_ascii=False).encode('utf-8'))
            while added > budget and hit['context']:
                hit['context'].pop()
                added = len(json.dumps(hit, ensure_ascii=False).encode('utf-8'))
            if added > budget and view == 'source':
                hit.update(text=lines[i][:500], text_complete=False)
                added = len(json.dumps(hit, ensure_ascii=False).encode('utf-8'))
            if hits and (len(hits) >= max(1, min(limit, 30)) or size + added > budget):
                next_offset = i + 1
                break
            hits.append(hit)
            size += added
        result = {'path': path, 'pattern': pattern, 'matches': hits, 'next_offset': next_offset}
        if view == 'source':
            return {**result, 'revision': _work_revision(content),
                    'hint': 'Complete matching logical lines have text_complete=true. Nearby context is a preview.'}
        if view == 'text':
            return {
                **result, 'view': view,
                'hint': (
                    'Use read(view=text, offset=text_offset) to start at the match. '
                    'grep offsets count prose lines. Edits can change offsets.'
                ),
            }
        return {**result, 'hint': 'Matches/context are previews. Read at the returned line for the full text. '
                                  'Use physical_page, when present, to inspect a PDF page with view_image.'}

    def write(self, path, content, append=False):
        path = self.normalize(path)
        if not path.startswith('/work/'):
            raise ToolExecutionError('Only /work files are writable. Source files are read-only.')
        if ('[Already applied payload omitted;' in content
                or '[Obsolete work-file read omitted:' in content):
            raise ToolExecutionError(
                'Refusing to write an omitted-history placeholder into /work; provide the real replacement text instead.'
            )
        files = dict(self.state.get('files', {}))
        if any(name.startswith(path + '/') or path.startswith(name + '/') for name in files):
            raise ToolExecutionError('A file cannot also be a directory.')
        previous = files.get(path, '')
        files[path] = previous + content if append else content
        self._save(files)
        result = {'path': path, 'bytes': len(files[path].encode('utf-8'))}
        if PurePosixPath(path).suffix.lower() in {'.htm', '.html'}:
            result.update(_html_line_changes(previous, files[path]))
        return result

    def edit(self, path, old_text=None, new_text=None, replace_all=False, edits=None, revision=None, line_edits=None):
        path = self.normalize(path)
        content = self._file(path)
        if line_edits is not None:
            if old_text is not None or new_text is not None or replace_all or edits is not None:
                raise ToolExecutionError('Use either line_edits or exact text replacements.')
            updated = _apply_line_edits(content, revision, line_edits)
            return {**self.write(path, updated), 'edits': len(line_edits)}
        if revision is not None:
            raise ToolExecutionError('Use revision with line_edits.')
        batch = edits is not None
        if batch:
            if old_text is not None or new_text is not None or replace_all:
                raise ToolExecutionError('Use either edits or old_text/new_text/replace_all, not both.')
            if not isinstance(edits, list) or not edits:
                raise ToolExecutionError('edits must be a nonempty list of replacement objects.')
        else:
            edits = [{'old_text': old_text, 'new_text': new_text, 'replace_all': replace_all}]
        replacements = 0
        for index, edit in enumerate(edits, 1):
            prefix = f'Edit {index}: No edits were saved; the whole batch is atomic. ' if batch else ''
            if (not isinstance(edit, dict) or not {'old_text', 'new_text'} <= edit.keys()
                    or edit.keys() - {'old_text', 'new_text', 'replace_all'}):
                raise ToolExecutionError(prefix + 'Each edit needs old_text, new_text and optional replace_all only.')
            old, new, all_matches = edit['old_text'], edit['new_text'], edit.get('replace_all', False)
            if not isinstance(old, str) or not old:
                raise ToolExecutionError(prefix + 'old_text must be nonempty; use write with append for additions.')
            if not isinstance(new, str) or not isinstance(all_matches, bool):
                raise ToolExecutionError(prefix + 'new_text must be a string and replace_all must be a boolean.')
            count = content.count(old)
            if not count:
                line = _edit_source_line(self._file(path), old)
                hint = 'Read the current file before editing.'
                if line is not None:
                    hint = ('A unique fragment remains in the saved source. '
                            f"Inspect it with read(path={path!r}, offset={line}, view='source').")
                raise ToolExecutionError(prefix + 'old_text was not found. ' + hint)
            if count > 1 and not all_matches:
                raise ToolExecutionError(
                    prefix + 'old_text occurs more than once. Provide more context or set replace_all.'
                )
            content = content.replace(old, new, -1 if all_matches else 1)
            replacements += count if all_matches else 1
        # Persist once: validation failure must not alter files or invalidate a pending publication.
        result = {**self.write(path, content), 'replacements': replacements}
        return {**result, 'edits': len(edits)} if batch else result

    @contextmanager
    def _source_original(self, path):
        if path.startswith('/sources/figures/'):
            name = path.removeprefix('/sources/figures/')
            if not re.fullmatch(r'[0-9a-f]{64}\.png', name):
                raise ToolExecutionError('Unknown original figure.')
            original = self.path.parent / 'source-figures' / name
            if not original.is_file() or original.is_symlink():
                raise ToolExecutionError('This figure is unavailable in this conversation.')
            yield original, {}
            return
        if path.startswith('/sources/web/'):
            manifest = self._web_resource(path)
            root = Path(self._web_store().workspace).resolve()
            original = (root / str(manifest.get('original_path') or '')).resolve()
            if not original.is_relative_to(root) or not original.is_file() or original.suffix.lower() != '.pdf':
                raise ToolExecutionError('The original PDF is unavailable in this conversation.')
            yield original, {'name': manifest.get('display_name'), 'source_url': manifest['source_url']}
            return
        source, document = self._source(path)
        if document:
            with self._knowledge_lock:
                if self._knowledge_directory is None:
                    self._knowledge_directory = TemporaryDirectory(prefix='lazymind-source-')
                name = hashlib.sha256(path.encode()).hexdigest()
                original = Path(self._knowledge_directory.name) / name
                try:
                    if original.exists():
                        # Recheck the caller's current ACL before reusing the stable source snapshot.
                        get_core_api(f'/datasets/{quote(source, safe="")}/documents/{quote(document, safe="")}',
                                     user_id=self.owner)
                    else:
                        try:
                            with original.open('wb') as output:
                                download_document_file(source, document, output, user_id=self.owner,
                                                       max_bytes=64 * 1024**2)
                        except Exception:
                            original.unlink(missing_ok=True)
                            raise
                except Exception as exc:
                    raise ToolExecutionError('The original knowledge-base document is unavailable.') from exc
            yield original, {'document_id': document}
            return
        attachment = self.attachments[int(source.removeprefix('attachment-')) - 1]
        local, = validate_and_resolve_files([attachment])
        yield Path(local), {'name': Path(attachment).name}

    def source_image(self, path, page=0, pdf_region=None):
        """Rasterize only a conversation-authorized source for the model or the publication."""
        path = self.normalize(path)
        region = pdf_region_tuple(pdf_region)
        if type(page) is not int or page < 0 or (region is not None and not page):
            raise ToolExecutionError('PDF figures need a positive physical page number.')
        with self._source_original(path) as (original, _):
            stamp = original.stat()
            key = (path, stamp.st_ino, stamp.st_size, stamp.st_mtime_ns, page, region)
            with self._source_pixels_lock:
                if key in self._source_pixels:
                    self._source_pixels.move_to_end(key)
                    return self._source_pixels[key]
            try:
                if page:
                    pixels = render_pdf_image(original, page, region)
                elif path.startswith('/sources/figures/'):
                    pixels = original.read_bytes()
                else:
                    pixels = raster_png(original)
            except ToolExecutionError:
                raise
            except (ValueError, RuntimeError, OSError) as exc:
                raise ToolExecutionError('Use a readable source image or specify the physical PDF page.') from exc
            with self._source_pixels_lock:
                self._source_pixels[key] = pixels
                while sum(map(len, self._source_pixels.values())) > 16 * 1024**2:
                    self._source_pixels.popitem(last=False)
            return pixels

    def _image_receipt(self, ref):
        key = hashlib.sha256(json.dumps(ref, sort_keys=True).encode()).hexdigest()[:24]
        self.author_image_refs[key] = ref
        return {'author_image_id': key, 'source_image': ref}

    def _pdf_layout(self, local_path, path, page, offset, region=None):
        if type(page) is not int or page <= 0:
            raise ToolExecutionError('PDF state preview needs a positive physical page number.')
        key = ('pdf_text_layout', path, page, region)
        if key not in self.visual_cache:
            try:
                self.visual_cache[key] = _read_pdf_text_layout(local_path, page, region)
            except ToolExecutionError:
                raise
            except Exception as exc:
                raise ToolExecutionError('The requested PDF text layer could not be read.') from exc
        result = self.visual_cache[key]
        observation, next_offset = serialized_text_window(result['observation'], max(1, offset) - 1)
        return {**result, 'path': path, 'physical_page': page, 'observation': observation,
                'source_kind': 'pdf_text_layout',
                'next_offset': next_offset + 1 if next_offset is not None else None,
                'source_note': 'Boxes use [left, top, right, bottom] in PDF points from the unrotated page top left. '
                               'A local region also lists explicit vector rectangles wholly inside it. Use the '
                               'diagram and source prose together to infer dependencies. Use mode="image" to read '
                               'arrowheads, other drawn shapes and raster labels.'}

    def view(self, path, page=0, question='', offset=1, selector='', controls=None, mode='auto', measure=None,
             pdf_region=None):
        path = self.normalize(path)
        controls = validate_controls(controls)
        measure = validate_measure(measure)
        if mode not in ('auto', 'image', 'state'):
            raise ToolExecutionError('mode must be auto, image or state.')
        pdf_region = pdf_region_tuple(pdf_region)
        if pdf_region is not None and (not path.startswith('/sources/') or not page):
            raise ToolExecutionError('pdf_region is only supported on a source PDF page.')
        if measure and (mode != 'state' or not path.startswith('/work/')):
            raise ToolExecutionError('measure is only supported in HTML state previews.')
        if path.startswith('/work/'):
            if mode == 'auto':
                mode = 'image'
            if page != 0 or not path.lower().endswith(('.html', '.htm')):
                raise ToolExecutionError('Use page=0 and an HTML work file for a rendered preview.')
            if mode == 'state' and not selector.strip():
                raise ToolExecutionError('HTML state preview needs a selector.')
            if len(question) > 400 or len(selector) > 500:
                raise ToolExecutionError('Use a question of at most 400 characters and selector of at most 500.')
            _, html = prepare_html(self._file(path), path, self._file, source_image=self.source_image)
            key = ('html', mode, hashlib.sha256(html.encode()).hexdigest(), selector, question.strip(),
                   json.dumps(controls, sort_keys=True), tuple(measure))
            if mode == 'state':
                if key not in self.visual_cache:
                    self.visual_cache[key] = render_html(html, selector, None, controls, measure)
                result = self.visual_cache[key]
                observation, next_offset = serialized_text_window(result['observation'], max(1, offset) - 1)
                return {**result, 'path': path, 'selector': selector, 'observation': observation,
                        'next_offset': next_offset + 1 if next_offset is not None else None,
                        'source_kind': 'rendered_html_state',
                        'source_note': 'DOM text and SVG labels after control changes. Measurements are CSS pixels '
                                       'relative to the region. SVG paths report drawing order and configured '
                                       'markers; use an image to judge overall appearance.'}
            if key not in self.visual_cache:
                self.visual_cache[key] = inspect_work_html(
                    html, selector, question.strip(), self.request.runtime.priority or 0,
                    vision_model=self.vision_model,
                    **({'controls': controls} if controls else {}),
                )
            result = self.visual_cache[key]
            observation, next_offset = serialized_text_window(result['observation'], max(1, offset) - 1)
            return {**result, 'path': path, 'selector': selector, 'observation': observation,
                    'source_kind': 'rendered_html_vision_observation',
                    'next_offset': next_offset + 1 if next_offset is not None else None,
                    'source_note': (
                        'Fallible visual observation of this rendered state, '
                        'not proof of all interaction behavior.'
                    )}
        if controls:
            raise ToolExecutionError('controls are only supported for /work HTML previews.')
        if selector:
            raise ToolExecutionError('selector is only supported for /work HTML previews.')
        question = question.strip()
        if len(question) > 400:
            raise ToolExecutionError('Use a visual question of at most 400 characters.')
        if type(page) is not int or page < 0 or (not page and (mode == 'state' or path.startswith('/sources/web/'))):
            raise ToolExecutionError('Visual reading needs a positive physical page number.')
        image_ref = {'path': path, 'page': page, 'pdf_region': list(pdf_region) if pdf_region else None}
        if mode != 'state' and self.author_can_view and self.author_can_view():
            self.source_image(**image_ref)
            return {'path': path, 'source_kind': 'original_image', **self._image_receipt(image_ref),
                    'physical_page': page or None,
                    'source_note': 'The original pixels accompany this tool result in a separate image block. '
                                   'Read that image now and retain relevant visual details for the draft. '
                                   'For precise PDF label coordinates, use mode=state.'}
        with self._source_original(path) as (original, metadata):
            if mode == 'state':
                return {**self._pdf_layout(original, path, page, offset, pdf_region), **metadata}
            key = path, page, pdf_region, question
            if key not in self.visual_cache:
                try:
                    if page:
                        self.visual_cache[key] = _read_pdf_visual(
                            str(original), page, question, self.request.runtime.priority or 0,
                            vision_model=self.vision_model, region=pdf_region,
                        )
                    elif original.suffix and is_chat_image_file(str(original)):
                        self.visual_cache[key] = _visual_observation(
                            str(original), self.request.runtime.priority or 0, self.vision_model,
                            instruction=question or None)
                    elif metadata.get('document_id'):
                        with TemporaryDirectory(prefix='lazymind-source-image-') as temp:
                            image = Path(temp) / 'source.png'
                            image.write_bytes(raster_png(original))
                            self.visual_cache[key] = _visual_observation(
                                str(image), self.request.runtime.priority or 0, self.vision_model,
                                instruction=question or None)
                    else:
                        raise ToolExecutionError('For an attached PDF, specify a positive page number.')
                except ToolExecutionError as exc:
                    if page and mode == 'auto' and isinstance(exc.__cause__, VisionModelUnavailable):
                        return {**self._pdf_layout(original, path, page, offset, pdf_region), **metadata}
                    raise
                except (ValueError, RuntimeError, OSError) as exc:
                    raise ToolExecutionError('The requested source could not be inspected visually.') from exc
            observation, next_offset = serialized_text_window(self.visual_cache[key], max(1, offset) - 1)
            return {'path': path, **metadata, 'physical_page': page or None,
                    'source_kind': 'vision_model_observation', **self._image_receipt(image_ref),
                    'observation': observation,
                    'next_offset': next_offset + 1 if next_offset is not None else None,
                    'source_note': 'Check the original figure when precision matters. This is a model observation.'}

    def publish(self, path, title='', language='zh-CN'):
        path = self.normalize(path)
        title, html = prepare_html(self._file(path), path, self._file, title, language, source_image=self.source_image)
        self.pending = {'version': (self.state.get('published') or {}).get('version', 0) + 1,
                        'path': path, 'title': title, 'language': language, 'html': html}
        return 'Publication prepared.'

    def commit(self):
        if self.pending is None:
            return None
        self.state = self.store.update(self.path, self.state, published=self.pending)
        self.pending = None
        return self.state['published']['html']

    def tools(self, *, source_request=None):
        @fc_register(host_file='NONE', exclusive=False)
        def list(path: str = '/', page_token: str = '') -> dict:
            """List files/directories. /sources holds read-only attachments, knowledge bases and web PDFs;
            /templates/architecture holds the optional paper-figure guide and examples; /work is writable.
            Follow next_page_token within the same directory. Paths are virtual, never host filesystem paths.
            """
            return self.listing(path, page_token)

        @fc_register(host_file='NONE', exclusive=False, write_keys=lambda args: (
            'explainer_source_cache', self.normalize(args['path']),
        ))
        def read(path: str, offset: int = 1, limit: int = 150, view: str = 'source') -> dict:
            """Read numbered logical lines from a source or work file. Follow next_offset until null for completeness.
            offset is 1-based; windows fit a byte budget, so fewer than limit lines may be returned.
            Long physical lines are split into logical lines. Published HTML is authored in /work files.
            For prose review use view=text on /work. It keeps paragraphs, formulas, table rows and figure
            labels, omitting styling and scripts. Returns up to 12 KiB; offsets count characters, limit is unused.
            The continue_with object supplies arguments for the next prose window.
            The first prose window of HTML includes the published contents and each heading's character offset.
            Reuse those offsets with view=text to jump to a passage. Edits can change offsets.
            Source view is the default and uses 1-based LINES. Work-file source reads include a revision for
            edit(..., revision=..., line_edits=[...]).
            """
            return self.read(path, offset, limit, view)

        @fc_register(host_file='NONE', exclusive=False, write_keys=lambda args: (
            'explainer_source_cache', self.normalize(args['path']),
        ))
        def grep(path: str, pattern: str, offset: int = 1, limit: int = 10, context_lines: int = 2,
                 view: str = 'preview') -> dict:
            """Search one file with a case-insensitive regex; return line numbers and nearby previews.
            offset is a 1-based starting line. Follow next_offset to continue. Use read around hits for full context.
            For /work only, view="source" returns complete matching lines when they fit and the file revision.
            Use the line number and revision for a local line edit. Nearby context remains a preview.
            For /work only, view="text" searches paragraphs in prose view. A match's text_offset opens
            that paragraph with read(view="text"); continue grep itself with next_offset as a line number.
            """
            return self.grep(path, pattern, offset, limit, context_lines, view)

        @fc_register(host_file='NONE', exclusive=True)
        def write(path: str, content: str, append: bool = False) -> dict:
            """Create/replace a UTF-8 file under /work, or append content. Parent directories are implicit.
            Choose any filenames and structure. Notes are ordinary files; no plan or chapter schema is required.
            """
            return self.write(path, content, append)

        @fc_register(host_file='NONE', exclusive=True)
        def edit(path: str, old_text: str | None = None, new_text: str | None = None,
                 replace_all: bool = False, edits: List[dict] | None = None, revision: str | None = None,
                 line_edits: List[_LineEdit] | None = None) -> dict:
            """Edit one /work file using exact substrings or line ranges.
            Use old_text/new_text for one exact edit, or edits for a batch.
            Each edits item has nonempty old_text, string new_text, and optional boolean replace_all (default false).
            Exact edits run in order against prior results. Ambiguous matches fail unless replace_all=true.
            For line_edits, copy the revision from a current source read. Each item has start_line, end_line
            (inclusive), and new_text. Use the displayed logical lines, no number prefixes. All ranges refer
            to that same revision and cannot overlap. The separator after the range stays in the file.
            Use one form per call. Saves only if all edits succeed. Returns path, bytes and counts.
            """
            return self.edit(path, old_text, new_text, replace_all, edits, revision, line_edits)

        @fc_register(host_file='NONE', exclusive=False, write_keys=lambda args: (
            'explainer_visual_cache', self.normalize(args['path']),
            args.get('page', 0), args.get('question', '').strip(),
            args.get('selector', ''), args.get('mode', 'auto'),
            json.dumps(args.get('controls') or [], sort_keys=True),
            json.dumps(args.get('measure') or []),
            json.dumps(args.get('pdf_region')),
        ))
        def view_image(path: str, page: int = 0, question: str = '', offset: int = 1, selector: str = '',
                       controls: List[dict] | None = None, mode: str = 'auto',
                       measure: List[str] | None = None, pdf_region: List[float] | None = None) -> dict:
            """Inspect an attached or selected KB original image, or an attached, selected KB or fetched PDF page.
            For PDFs, specify a 1-based page.
            Supplies original pixels to a visual author or returns a fallible vision-model observation.
            offset/next_offset are 1-based observation characters.
            Use page=0 for an image or /work HTML file. For HTML, selector is a CSS selector matching one
            diagram/region (empty shows the first viewport). Renders with publication styles and math at
            1440x1000, then inspects the screenshot. Large regions are clipped: choose a smaller selector.
            Optional controls=[{selector,value}] sets up to 8 visible form controls before capture without changing
            the saved file. Use a string/number for an input or single select, boolean for a checkbox/radio (radio=true).
            Range controls dispatch input/change events; actual applied values are returned. Omit for initial state.
            For /work HTML, mode="state" with a selector returns bounded DOM text and SVG labels after the
            controls run. Optional measure lists up to 8 descendant selectors. It returns each matched element's
            left, right, top and bottom in CSS pixels relative to the region, without vision.
            For an SVG line, path or polyline it also returns the path's start/end points in the same
            coordinates and which ends have markers set. Measure the path alongside the boxes it should connect.
            For a source PDF, mode="state" with page=N returns native text labels and page coordinates
            without vision; use read/grep to locate a page. For a fetched PDF, the default auto mode returns
            this layout if no vision model is configured. Use mode="image" to require visual inspection.
            In PDF image or state mode, pdf_region=[left,top,right,bottom] in unrotated PDF points limits the
            visible region. State lists up to 40 explicit rectangles. Embed the same original offline with
            <img data-source-path="/sources/..." data-page="2" data-pdf-region="20,30,400,350" alt="...">.
            Omit the region for a whole page and both numeric attributes for a standalone image.
            No buttons, navigation or remote resources. One observed state does not validate all behavior.
            """
            return self.view(path, page, question, offset, selector, controls, mode, measure, pdf_region)

        @fc_register(host_file='NONE', exclusive=True)
        def publish(path: str, title: str = '', language: str = 'zh-CN') -> str:
            """Publish a /work HTML file after reading and checking it. Ends the current generation.
            Use a complete HTML document or fragment; any article structure is allowed. Headings supply navigation.
            Local CSS/JS file references are inlined. Remote resources are disabled. Only this file and its explicit
            assets are published; other notes/files remain private. TeX is converted to offline MathML.
            """
            return self.publish(path, title, language)

        @fc_register(host_file='NONE', exclusive=False)
        def url_fetch(url: str, offset: int = 0, limit: int | None = None, links_offset: int = 0,
                      representation: str = 'auto') -> dict:
            """Read a public HTTP(S) page or ingest a PDF using the existing web fetcher.
            Use URLs from the user, search results or returned links. For pages, follow content_read.next_offset
            while more is true; offset and limit count characters (default 12000, maximum 24000), but a
            serialized-byte budget may return fewer. Always use the returned next_offset. Links page separately:
            pass links_read.next_offset as links_offset to continue the complete returned link inventory.
            Pages use a stable snapshot for this request. A PDF returns a /sources/web path with native text
            when available and the original pages accessible to view_image. HTML links with kind=figure
            identify embedded images. Fetch their target_url for a reusable /sources/figures path.
            Official arXiv PDF and abstract URLs try the same paper's HTML first in auto mode. The arXiv HTML
            result includes a pdf_url for its paper. For the exact
            linked file, such as a PDF needed for figures, set representation="requested". The resolved
            final_url identifies the source read.
            Download truncation is not complete reading. Authenticated cloud files are unsupported.
            """
            if source_request is not None and url not in supplied_urls:
                raise ToolExecutionError('Before outline confirmation, only fetch a URL supplied by the user.')
            return self.fetch(url, offset, limit, links_offset, representation)

        if source_request is not None:
            supplied_urls = set()
            for match in re.finditer(r"""https?://[^\s<>"'‘’“”，。；！？（）]+""", source_request):
                url = match.group().rstrip('.,;!:')
                while url.endswith(')') and url.count(')') > url.count('('):
                    url = url[:-1]
                supplied_urls.add(url)
            return [list, read, grep, view_image, *([url_fetch] if supplied_urls else [])]
        return [list, read, grep, write, edit, view_image, publish, url_fetch]
