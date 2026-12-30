"""Audited, model-free PPT primitives for external Workflow executors.

Inputs and outputs cross the boundary as values, never server filesystem paths.
The renderer/exporter is a configured deployment executable, not package code.
"""
from __future__ import annotations

import base64
import hashlib
from html.parser import HTMLParser
import io
import json
import os
from pathlib import Path
import posixpath
import re
import shutil
import signal
import subprocess
import sys
import tempfile
from typing import Any
import xml.etree.ElementTree as ET
import zipfile

from pydantic import ConfigDict, Field
from typing_extensions import Annotated, NotRequired, TypedDict


class ExternalToolError(ValueError):
    def __init__(self, code: str, message: str, public: bool = False):
        super().__init__(code, message, public)
        self.code = code
        self.public_message = message if public else None

    def __str__(self):
        return self.args[1]


MAX_FILE_BYTES = 24 * 1024 * 1024
MAX_HTML_BYTES = 16 * 1024 * 1024


def ppt_compute_timing(total_minutes: float, pages: list[dict[str, Any]]) -> dict[str, Any]:
    """Use native weighted timing for ordered {title, weight} pages; return exact seconds and notes prefixes."""
    from .ppt_planning import plan_timing
    try:
        return plan_timing(total_minutes, json.dumps(pages, ensure_ascii=False))
    except (TypeError, ValueError) as exc:
        raise ExternalToolError('INVALID_ARGUMENT', str(exc)) from exc


def ppt_order_papers(
    papers: list[dict[str, Any]],
    dependencies: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Use native prerequisite ordering for {source_id,title} papers and {prerequisite,dependent,evidence} edges."""
    from .ppt_planning import plan_paper_order
    if not isinstance(papers, list) or not 1 <= len(papers) <= 200:
        raise ExternalToolError(
            'INVALID_ARGUMENT', 'papers must contain between 1 and 200 selected papers.', public=True,
        )
    if dependencies is not None and (not isinstance(dependencies, list) or len(dependencies) > 1000):
        raise ExternalToolError(
            'INVALID_ARGUMENT', 'dependencies may contain at most 1000 paper dependencies.', public=True,
        )
    try:
        return plan_paper_order(json.dumps(papers, ensure_ascii=False),
                                json.dumps(dependencies if dependencies is not None else [], ensure_ascii=False))
    except (TypeError, ValueError) as exc:
        raise ExternalToolError('INVALID_ARGUMENT', str(exc)) from exc


def _package_page_prompt() -> str:
    """Read the native prompt from the verified snapshot, never live package code."""
    from .external_tool_context import get_external_package_files
    files = get_external_package_files()
    remaining = 1024 * 1024

    def expand(name: str, stack: tuple[str, ...] = ()) -> str:
        nonlocal remaining
        if name in stack or len(stack) >= 16:
            raise ExternalToolError('INVALID_PACKAGE', 'Page prompt includes are recursive or too deep.')
        raw = files.get(name)
        if not isinstance(raw, bytes) or len(raw) > 1024 * 1024:
            raise ExternalToolError('INVALID_PACKAGE', 'The pinned package is missing its native page prompt.')
        try:
            prompt = raw.decode('utf-8')
        except UnicodeDecodeError as exc:
            raise ExternalToolError('INVALID_PACKAGE', 'The native page prompt must be UTF-8 text.') from exc
        pattern = r'<<<INLINE:\s*([^>]+)>>>'
        # Account for each repeated include before re.sub accumulates its
        # replacement strings. Checking only the final joined string permits
        # an otherwise small package to allocate an unbounded expanded prompt.
        remaining -= len(prompt.encode()) - sum(
            len(match.group(0).encode()) for match in re.finditer(pattern, prompt)
        )
        if remaining < 0:
            raise ExternalToolError('INVALID_PACKAGE', 'The expanded page prompt exceeds the 1 MiB limit.')

        def include(match: re.Match) -> str:
            reference = match.group(1).strip()
            name = posixpath.normpath('runtime/' + reference)
            if (reference.startswith('/') or '\\' in reference or '\0' in reference
                    or name == '..' or name.startswith('../')):
                raise ExternalToolError('INVALID_PACKAGE', 'Page prompt includes must stay inside the package.')
            return expand(name, (*stack, name_of_prompt))

        name_of_prompt = name
        prompt = re.sub(pattern, include, prompt)
        if len(prompt.encode()) > 1024 * 1024:
            raise ExternalToolError('INVALID_PACKAGE', 'The expanded page prompt exceeds the 1 MiB limit.')
        return prompt

    return expand('runtime/prompts/page_html.md')


def ppt_prepare_page(
    page_no: int,
    brief: str,
    generation_responses: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Prepare or accept one page using the native PPT generation contract.

    Pass the approved complete page brief, including its language, content,
    shared style and inline material assets. The first call returns a
    generation_request for the external agent's model. Call again with the
    same inputs and generation_responses=[{request_hash, text}] to accept its
    HTML; the result contains one HTML file for rendering and deck export.
    This adapter never calls a model. The external agent owns content/visual
    validation; LazyMind owns prompt assembly, HTML normalization and export.
    """
    from .action_generation import GenerationRequired, generate, generation_scope
    from .ppt_generation import (
        HTML_DOCUMENT, page_generation_query, page_generation_system, sanitize_page_html,
    )
    if type(page_no) is not int or not 1 <= page_no <= 100:
        raise ExternalToolError('INVALID_ARGUMENT', 'page_no must be between 1 and 100.', public=True)
    if not isinstance(brief, str) or not brief.strip() or len(brief.encode()) > MAX_HTML_BYTES:
        raise ExternalToolError(
            'INVALID_ARGUMENT', 'Provide a complete page brief within the 16 MiB limit.', public=True,
        )
    responses = generation_responses if generation_responses is not None else []
    if (not isinstance(responses, list) or len(responses) > 1
            or any(not isinstance(item, dict) or set(item) != {'request_hash', 'text'}
                   or not isinstance(item['request_hash'], str) or not isinstance(item['text'], str)
                   or len(item['text'].encode()) > MAX_HTML_BYTES for item in responses)):
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide at most one {request_hash, text} generation response.',
                                public=True)
    system_prompt = page_generation_system(_package_page_prompt()) + (
        '\n\nOFFLINE TRANSFER CONTRACT: Return a standalone HTML page with all assets inline. '
        'Use static HTML/CSS or self-contained SVG for charts. Scripts, ECharts initialization, '
        'external URLs, local file paths, decorative asset placeholders and active elements are unavailable '
        'in this transfer. If an approved image is supplied as a data URI, preserve it inline. '
        'For managed PPT image bindings supplied by Core, place each exact data-ppt-image marker '
        'on a foreground img without src and include the specified background layer. '
        'Core inserts the saved image bytes. Do not invent or fetch missing assets. This transfer '
        'rule takes priority over optional script-based chart or named-asset examples in the package prompt.'
    )
    query = page_generation_query(brief, prompt_mode='complete-page-prompt', language='')
    try:
        with generation_scope(responses):
            html = generate(system_prompt, query, request_name=f'page-html:{page_no}')
    except GenerationRequired as pending:
        return {'status': 'generation_required', 'page_no': page_no,
                'generation_request': pending.request, 'validation_owner': 'external-agent'}
    except ValueError as exc:
        raise ExternalToolError('INVALID_ARGUMENT',
                                'Generation response does not match this pinned page request.', public=True) from exc
    html = sanitize_page_html(html)
    if not HTML_DOCUMENT.fullmatch(html.strip()):
        raise ExternalToolError('INVALID_ARGUMENT',
                                'Regenerate a complete HTML document; the page is truncated or invalid.', public=True)
    if re.search(r'\bdata-ppt-asset\s*=', html, re.I):
        raise ExternalToolError('INVALID_ARGUMENT',
                                'Inline actual assets instead of unresolved named asset placeholders.', public=True)
    html = _html(html)
    return {'status': 'ready', 'page_no': page_no,
            'files': [_file(html.encode(), f'page_{page_no:03d}.html', 'text/html')],
            'validation_owner': 'external-agent'}


class _OfflineHTML(HTMLParser):
    def handle_starttag(self, tag, attrs):
        if tag.lower() in {'script', 'iframe', 'object', 'embed', 'link', 'base'}:
            raise ExternalToolError('INVALID_ARGUMENT', f'Remove the <{tag.lower()}> element from the HTML.',
                                    public=True)
        if tag.lower() == 'meta' and set(dict(attrs)) != {'charset'}:
            raise ExternalToolError('INVALID_ARGUMENT', 'Use only charset metadata in HTML meta tags.', public=True)
        for name, value in attrs:
            key, value = name.lower(), (value or '').strip()
            if key.startswith('on') or key in {'srcdoc', 'srcset'}:
                raise ExternalToolError('INVALID_ARGUMENT', 'Remove event handler, srcdoc and srcset attributes.',
                                        public=True)
            if key in {'src', 'href', 'xlink:href', 'action', 'formaction', 'poster'}:
                if value and not value.startswith(('data:', '#')):
                    raise ExternalToolError('INVALID_ARGUMENT',
                                            'Embed HTML assets inline as data URLs.', public=True)
        if tag.lower() == 'form':
            raise ExternalToolError('INVALID_ARGUMENT', 'Remove forms from the slide HTML.', public=True)

    handle_startendtag = handle_starttag


def _html(value: str) -> str:
    if not isinstance(value, str) or not value.strip() or len(value.encode()) > MAX_HTML_BYTES:
        raise ExternalToolError('INVALID_ARGUMENT', 'html must be a nonempty HTML slide within 16 MiB.', public=True)
    if not re.search(r'<html\b', value, re.I):
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide a complete html document with an <html> element.',
                                public=True)
    # CSS escapes can disguise URL schemes; this conservative offline profile
    # accepts plain CSS and inline assets, not arbitrary browser applications.
    if re.search(r'@import|expression\s*\(|javascript\s*:|\\[0-9a-f]{1,6}', value, re.I):
        raise ExternalToolError('INVALID_ARGUMENT', 'Remove active and escaped external CSS from html.', public=True)
    for url in re.findall(r'url\s*\(\s*[\'\"]?([^\)\'\"]+)', value, re.I):
        if not url.strip().startswith(('data:', '#')):
            raise ExternalToolError('INVALID_ARGUMENT', 'Embed CSS assets inline as data URLs.', public=True)
    parser = _OfflineHTML(convert_charrefs=True)
    parser.feed(value)
    parser.close()
    return value


def _file(raw: bytes, name: str, mime: str) -> dict[str, Any]:
    if not raw or len(raw) > MAX_FILE_BYTES:
        raise ExternalToolError('OUTPUT_LIMIT', 'The generated file is empty or exceeds the 24 MiB transfer limit.')
    return {'name': name, 'mime_type': mime, 'content_base64': base64.b64encode(raw).decode(),
            'sha256': hashlib.sha256(raw).hexdigest(), 'size_bytes': len(raw)}


def _cli(render: bool = False) -> tuple[str, Path]:
    configured = os.environ.get('LAZYMIND_PPT_EXPORT_CLI', '').strip()
    node = shutil.which(os.environ.get('LAZYMIND_PPT_EXPORT_NODE', '').strip() or 'node')
    cli = Path(configured) if configured else None
    if render and cli is not None:
        cli = cli.with_name('screenshot.mjs')
    if not node:
        raise ExternalToolError('DEPENDENCY_MISSING', 'PPT renderer requires an executable Node.js.', public=True)
    if cli is None or not cli.is_file():
        raise ExternalToolError('DEPENDENCY_MISSING',
                                'Configure the PPT export dependency in LazyMind, then retry this tool.', public=True)
    deps = Path(os.environ.get('LAZYMIND_PPT_EXPORT_DEPS', '').strip() or str(cli.parent))
    if not any((root / 'node_modules' / 'playwright').is_dir() for root in (deps, cli.parent)):
        raise ExternalToolError('DEPENDENCY_MISSING', 'PPT renderer requires Playwright.', public=True)
    return node, cli


def _run(command: list[str], timeout: int) -> dict[str, Any]:
    from .phase_metrics import workflow_phase

    # File-backed output avoids waiting for pipe EOF from an orphan Chromium
    # child after the launcher exits. Own and reap the entire process group.
    env = os.environ.copy()
    env['LAZYMIND_PPT_EXTERNAL_OFFLINE'] = '1'
    env['LAZYMIND_FONT_SUBSET_PYTHON'] = env.get('LAZYMIND_FONT_SUBSET_PYTHON') or sys.executable
    if env.get('LAZYMIND_NODE_RUN_AS_NODE', '').strip().lower() == 'true':
        env['ELECTRON_RUN_AS_NODE'] = '1'
    try:
        with workflow_phase('renderer_process', timeout_seconds=timeout) as measured:
            with tempfile.TemporaryFile(mode='w+t') as output, tempfile.TemporaryFile(mode='w+t') as errors:
                process = subprocess.Popen(
                    command, stdout=output, stderr=errors, start_new_session=os.name != 'nt', env=env,
                )
                try:
                    process.wait(timeout=timeout)
                except subprocess.TimeoutExpired as exc:
                    measured['failure'] = 'deadline'
                    raise ExternalToolError('RENDER_TIMEOUT',
                                            f'The configured renderer exceeded {timeout} seconds.', public=True) from exc
                finally:
                    if os.name == 'nt':
                        if process.poll() is None:
                            subprocess.run(['taskkill.exe', '/PID', str(process.pid), '/T', '/F'],
                                           capture_output=True, check=False, timeout=10)
                            process.kill()
                    else:
                        try:
                            os.killpg(process.pid, signal.SIGKILL)
                        except ProcessLookupError:
                            pass
                    process.wait(timeout=5)
                measured['returncode'] = process.returncode
                output.seek(0)
                payload = {}
                for line in output:
                    try:
                        candidate = json.loads(line)
                        if isinstance(candidate, dict):
                            payload = candidate
                    except ValueError:
                        continue
                if (process.returncode or payload.get('status') in {'skipped', 'failed'}
                        or payload.get('success') is False):
                    # Preserve a content-free failure category, never raw stderr,
                    # document text, paths, URLs or credentials in the tool result.
                    errors.seek(0)
                    detail = str(payload.get('error', '')) + errors.read()
                    category = ('no_capture_target' if 'no capture target' in detail
                                else 'browser_missing' if "Executable doesn't exist" in detail
                                else 'browser_timeout' if re.search(r'Timeout|timed out|timeout.*exceeded', detail, re.I)
                                else 'browser_closed' if re.search(r'closed|crash', detail, re.I)
                                else 'process_exit')
                    measured['failure'] = category
                    raise ExternalToolError('RENDER_' + category.upper(),
                                            f'The configured renderer failed ({category}, exit {process.returncode}).',
                                            public=True)
                return payload
    except OSError as exc:
        raise ExternalToolError('RENDER_LAUNCH_FAILED',
                                'The configured renderer could not be launched.', public=True) from exc


def _review_export(output: Path, filename: str, page_count: int) -> dict[str, Any]:
    from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview

    inspection = ppt_inspect_pptx(base64.b64encode(output.read_bytes()).decode())
    if inspection['page_count'] != page_count:
        raise ExternalToolError('TOOL_EXECUTION_FAILED', 'The exported slide count differs from the input.')
    session = DeliveryReview(output, output.parent / 'final-review')
    review = session.run()  # No provider or semantic decision on behalf of the host.
    file = _file(session.selected.read_bytes(), filename,
                 'application/vnd.openxmlformats-officedocument.presentationml.presentation')
    review.pop('screenshots', None)
    return {**review, 'ok': review['quality_status'] == 'passed', 'files': [file],
            'page_count': page_count, 'validation_owner': 'external-agent'}


class NativeTextSlide(TypedDict):
    __pydantic_config__ = ConfigDict(extra='forbid')

    title: Annotated[str, Field(min_length=1, max_length=4096)]
    bullets: Annotated[list[Annotated[str, Field(max_length=16384)]], Field(max_length=100)]
    notes: NotRequired[Annotated[str, Field(max_length=65536)]]


def ppt_build_native_text(
    slides: Annotated[list[NativeTextSlide], Field(min_length=1, max_length=100)],
    font_family: Annotated[str, Field(min_length=1, max_length=128)] | None = None,
) -> dict[str, Any]:
    """Build an editable, template-free title-and-bullets PPTX in one call.

    Pass the approved slides in order, including each slide's exact notes.
    Omit font_family unless the brief requires a specific font.
    Use only for plain native text decks. Templates, figures, backgrounds,
    charts, tables and custom layouts require another authoring capability.
    Returns a retained file, checked page count and final-file quality outcome.
    Without host pixel review this is an unaccepted fallback, not a passed delivery.
    """
    from lazymind.chat.engine.tools.file_resources.font_library import FontUnavailableError
    from lazymind.chat.engine.tools.file_resources.native_presentation import build_native_pptx

    if any(not slide['title'].strip() for slide in slides) or (font_family is not None and not font_family.strip()):
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide a visible title and a font family.', public=True)
    size = 0
    for slide in slides:
        try:
            size += sum(len(text.encode('utf-8')) for text in
                        (slide['title'], *slide['bullets'], slide.get('notes', '')))
        except UnicodeEncodeError as exc:
            raise ExternalToolError('INVALID_ARGUMENT', 'Slide text must be valid Unicode.', public=True) from exc
        if size > MAX_FILE_BYTES:
            raise ExternalToolError('INVALID_ARGUMENT', 'Reduce the deck input to within 24 MiB.', public=True)
    with tempfile.TemporaryDirectory(prefix='external-native-ppt-') as directory:
        output = Path(directory) / 'presentation.pptx'
        try:
            build_native_pptx(slides, output, font_family=font_family)
        except FontUnavailableError as exc:
            message = ('The requested font is unavailable for editable embedding. Install it in LazyMind or choose '
                       'an available font.' if font_family is not None else
                       'Install an embeddable default CJK font such as Noto Sans CJK SC in LazyMind.')
            raise ExternalToolError('FONT_UNAVAILABLE', message, public=True) from exc
        except ValueError as exc:
            raise ExternalToolError('TOOL_EXECUTION_FAILED',
                                    'The native PPTX could not be built from the supplied slides.',
                                    public=True) from exc
        return _review_export(output, output.name, len(slides))


def ppt_export_html(pages: list[dict[str, Any]], filename: str = 'presentation.pptx') -> dict[str, Any]:
    """Export 1–100 ordered {html, notes} pages to a downloadable PPTX file.

    Supply complete HTML with inline data assets and static HTML/CSS/SVG.
    Scripts, remote URLs and server file paths are not accepted by this offline
    adapter. Render active charts with an available host tool before transfer.
    Text and table text/lines are editable; this exporter does not promise native
    PowerPoint chart/table objects. Use another authorized authoring capability
    when those object types are required. Returns file bytes and checked page
    count and final-file findings; the executing agent owns content fidelity
    and pixel inspection. Conversion alone is never a passed delivery.
    """
    if not isinstance(pages, list) or not 1 <= len(pages) <= 100:
        raise ExternalToolError('INVALID_ARGUMENT', 'pages must contain between 1 and 100 slides.', public=True)
    prepared = []
    total = 0
    for page in pages:
        if not isinstance(page, dict) or set(page) - {'html', 'notes'}:
            raise ExternalToolError('INVALID_ARGUMENT', 'Each item in pages accepts only html and notes.', public=True)
        html = _html(page.get('html'))
        notes = page.get('notes', '')
        if not isinstance(notes, str) or len(notes.encode()) > 1024 * 1024:
            raise ExternalToolError('INVALID_ARGUMENT', 'notes must be text within 1 MiB per slide.', public=True)
        total += len(html.encode()) + len(notes.encode())
        prepared.append((html, notes))
    if total > MAX_FILE_BYTES:
        raise ExternalToolError('INVALID_ARGUMENT', 'Reduce the deck input to within 24 MiB.', public=True)
    name = Path(filename).name
    if (name != filename or not name.lower().endswith('.pptx') or not Path(name).stem
            or len(name) > 200 or any(char in name for char in '\\\0\r\n')):
        raise ExternalToolError('INVALID_ARGUMENT', 'filename must be a plain .pptx filename.', public=True)
    node, cli = _cli()
    with tempfile.TemporaryDirectory(prefix='external-ppt-') as directory:
        root = Path(directory)
        (root / 'pages').mkdir()
        for number, (html, notes) in enumerate(prepared, 1):
            (root / 'pages' / f'page_{number:03d}.html').write_text(html)
            (root / 'pages' / f'page_{number:03d}.notes.txt').write_text(notes)
        (root / 'task_pack.json').write_text(json.dumps({'deck_id': root.name, 'deck_dir': str(root)}))
        (root / 'review.md').write_text('External agent owns validation.\n')
        result = _run([node, str(cli), '--deck-dir', str(root), '--output', 'result.pptx', '--force'], 300)
        path = root / 'result.pptx'
        if not path.is_file() or result.get('failed', 0):
            raise ExternalToolError('TOOL_EXECUTION_FAILED', 'The exporter did not produce every requested slide.')
        return _review_export(path, name, len(pages))


def ppt_render_html(html: str) -> dict[str, Any]:
    """Render one complete offline HTML slide at 1600×900 and return a PNG file.

    Embed assets as data URLs; use static HTML/CSS/SVG without scripts, remote
    URLs or server file paths. Rendering does not inspect pixels or approve the
    design: inspect the returned image with the executing model or an available
    image-understanding tool before reporting a visual-review result.
    """
    html = _html(html)
    node, cli = _cli(render=True)
    with tempfile.TemporaryDirectory(prefix='external-ppt-preview-') as directory:
        source, output = Path(directory) / 'slide.html', Path(directory) / 'slide.png'
        source.write_text(html)
        _run([node, str(cli), '--html', str(source), '--out', str(output), '--viewport', '1600x900'], 60)
        if not output.is_file():
            raise ExternalToolError('RENDER_NO_PREVIEW', 'The renderer did not produce a preview.', public=True)
        return {'files': [_file(output.read_bytes(), 'slide.png', 'image/png')],
                'validation_owner': 'external-agent'}


def ppt_inspect_pptx(content_base64: str, include_layout: bool = False) -> dict[str, Any]:
    """Inspect an inline PPTX without rendering or calling a model.

    Use include_layout=true when analyzing a template: returns every page's
    editable slots, shape geometry, effective typography, layout checks and
    canvas size through the same inspector used by template authoring.
    The default returns ordered slide text/count and notes presence for delivery
    checks. Neither mode verifies rendered pixels or claims visual approval.
    """
    if not isinstance(content_base64, str) or len(content_base64) > MAX_FILE_BYTES * 4 // 3 + 4:
        raise ExternalToolError('INVALID_ARGUMENT', 'PPTX input exceeds the transfer limit.')
    try:
        raw = base64.b64decode(content_base64, validate=True)
        with zipfile.ZipFile(io.BytesIO(raw)) as archive:
            infos = archive.infolist()
            if len(infos) > 10000 or sum(item.file_size for item in infos) > 128 * 1024 * 1024:
                raise ExternalToolError('INVALID_ARGUMENT', 'PPTX expanded contents exceed the inspection limit.')
            names = [item.filename for item in infos]
            if 'ppt/presentation.xml' not in names or '[Content_Types].xml' not in names:
                raise ValueError('missing presentation parts')
            presentation = ET.fromstring(archive.read('ppt/presentation.xml'))
            relationships = ET.fromstring(archive.read('ppt/_rels/presentation.xml.rels'))
            slide_targets = {}
            for relationship in relationships:
                target = relationship.attrib.get('Target', '')
                # OPC permits both presentation-relative and package-absolute
                # targets. Artifact Tool uses /ppt/slides/slideN.xml.
                if target.startswith('/ppt/slides/'):
                    target = target[len('/ppt/'):]
                if (relationship.attrib.get('Type', '').endswith('/slide')
                        and relationship.attrib.get('TargetMode') != 'External'
                        and re.fullmatch(r'slides/slide\d+\.xml', target)):
                    slide_targets[relationship.attrib['Id']] = 'ppt/' + target
            slides = [slide_targets[element.attrib[
                '{http://schemas.openxmlformats.org/officeDocument/2006/relationships}id']]
                for element in presentation.iter()
                if element.tag == '{http://schemas.openxmlformats.org/presentationml/2006/main}sldId']
            if len(slides) != len(set(slides)):
                raise ValueError('duplicate slide identities')
            pages = []
            for number, name in enumerate(slides, 1):
                document = ET.fromstring(archive.read(name))
                texts = [element.text or '' for element in document.iter()
                         if element.tag == '{http://schemas.openxmlformats.org/drawingml/2006/main}t']
                pages.append({'page': number, 'texts': texts})
            if not pages:
                raise ValueError('no slides')
            result = {'page_count': len(pages), 'pages': pages,
                      'has_notes': any(re.fullmatch(r'ppt/notesSlides/notesSlide\d+\.xml', name) for name in names)}
        if include_layout:
            from lazymind.chat.engine.tools.file_resources.pptx_template_fill import inspect_template
            with tempfile.TemporaryDirectory(prefix='ppt-template-') as directory:
                root = Path(directory)
                source = root / 'template.pptx'
                source.write_bytes(raw)
                result['template'] = inspect_template(source, cache_workspace=root / 'cache', all_pages=True)
        return result
    except (ValueError, KeyError, OSError, zipfile.BadZipFile, ET.ParseError) as exc:
        if isinstance(exc, ExternalToolError):
            raise
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide a valid base64 PPTX file.') from exc
