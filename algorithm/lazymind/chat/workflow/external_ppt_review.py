"""Final-PPTX review and local geometry repair, using the external host's model."""
from __future__ import annotations

import base64
import hashlib
import io
import json
import logging
from pathlib import Path
import tempfile
import time
import xml.etree.ElementTree as ET
from zipfile import ZipFile


def _renderable(raw):
    """Office must not resolve linked images, linked objects or macros."""
    with ZipFile(io.BytesIO(raw)) as archive:
        names = archive.namelist()
        if len(names) != len(set(names)):
            raise ValueError('Duplicate PPTX package entries')
        for name in names:
            if 'vbaproject' in name.lower():
                raise ValueError('Macro-enabled presentations cannot be rendered by this tool')
            if name.endswith('.rels'):
                for rel in ET.fromstring(archive.read(name)):
                    if rel.get('TargetMode') == 'External' and not rel.get('Type', '').endswith('/hyperlink'):
                        raise ValueError('Embed linked resources before rendering the PPTX')
            if name.startswith('ppt/slides/') and name.endswith('.xml'):
                if any(el.tag.endswith('}oleObj') for el in ET.fromstring(archive.read(name)).iter()):
                    raise ValueError('Embedded or linked OLE objects are not supported for rendering')


def ppt_review_pptx(content_base64: str, generation_responses: list[dict] | None = None,
                    max_repairs: int = 2) -> dict:
    """Review the FINAL PPTX, then repair only geometry on problem pages.

    Pass the exported PPTX bytes. A generation_required result includes PNG
    files rendered from those bytes and a generation_request. Inspect the PNGs
    with the same external model, then replay the same input with accumulated
    {request_hash,text} generation_responses. This tool never calls a provider.
    Review JSON follows the returned prompt; repair JSON contains only moves
    with page, shape_id, expected_box and box in inches. Text, notes, charts and
    unrelated pages retain their original package bytes. Candidates are adopted
    only after rendered re-review passes. On failure the original PPTX remains
    downloadable with a non-passed quality_status. max_repairs is 0..4.
    """
    from .external_ppt_tools import ExternalToolError, _file, ppt_inspect_pptx
    from .action_generation import GenerationRequired, generate, generation_scope
    from lazymind.chat.engine.tools.file_resources.pptx_visual_review import render_pages, review_pages
    from lazymind.chat.engine.tools.file_resources.pptx_layout_edit import layout_snapshot, apply_layout_repairs

    inspection = ppt_inspect_pptx(content_base64)
    if inspection['page_count'] > 100 or type(max_repairs) is not int or not 0 <= max_repairs <= 4:
        raise ExternalToolError('INVALID_ARGUMENT', 'Review supports 1..100 pages and max_repairs 0..4.', public=True)
    responses = generation_responses if generation_responses is not None else []
    if (not isinstance(responses, list) or len(responses) > 129
            or any(not isinstance(item, dict) or set(item) != {'request_hash', 'text'}
                   or not isinstance(item['request_hash'], str) or not isinstance(item['text'], str)
                   or len(item['text'].encode()) > 1024 * 1024 for item in responses)
            or sum(len(item['text'].encode()) for item in responses) > 4 * 1024 * 1024):
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide bounded {request_hash,text} review responses.', public=True)
    raw = base64.b64decode(content_base64, validate=True)
    try:
        _renderable(raw)
    except (ValueError, ET.ParseError) as exc:
        raise ExternalToolError('INVALID_ARGUMENT', str(exc), public=True) from exc
    source_hash = hashlib.sha256(raw).hexdigest()
    started = time.monotonic()
    cost = {'render_calls': 0, 'render_seconds': 0.0, 'model_requests': 0, 'provider_cost': None}
    history, requested_images = [], []
    mime = 'application/vnd.openxmlformats-officedocument.presentationml.presentation'
    with tempfile.TemporaryDirectory(prefix='pptx-delivery-review-') as directory:
        root = Path(directory)
        source = root / 'presentation.pptx'
        source.write_bytes(raw)
        current, repairs = source, 0

        def model(system, prompt, images):
            nonlocal requested_images
            requested_images = [
                _file(Path(image).read_bytes(), Path(image).name, 'image/png') for image in images
            ]
            evidence = [{'name': item['name'], 'sha256': item['sha256']} for item in requested_images]
            # Stable bytes/hashes, not temporary paths, bind replay to the pixels.
            prompt += '\nRENDERED_EVIDENCE: ' + json.dumps({
                'pptx_sha256': hashlib.sha256(current.read_bytes()).hexdigest(), 'images': evidence,
            }, sort_keys=True)
            cost['model_requests'] += 1
            return generate(system, prompt, request_name=f'pptx-delivery:{cost["model_requests"]}')

        def outcome(status, review=None, error=None, pending=None):
            selected = current if status == 'passed' else source
            data = selected.read_bytes()
            cost['wall_seconds'] = round(time.monotonic() - started, 6)
            cost['new_model_requests'] = int(pending is not None)
            cost['supplied_model_responses'] = len(responses)
            result = {
                'status': 'generation_required' if pending else status, 'quality_status': status,
                'validation_owner': 'external-agent', 'source_sha256': source_hash,
                'final_sha256': None if pending else hashlib.sha256(data).hexdigest(),
                'reviewing_sha256': hashlib.sha256(current.read_bytes()).hexdigest(),
                'fallback_sha256': source_hash, 'page_count': inspection['page_count'],
                'repair_adopted': status == 'passed' and repairs > 0, 'repairs': repairs,
                'fallback_preserved': True, 'review': review, 'checks': history, 'cost': cost,
                'files': requested_images if pending else [_file(data, 'presentation.pptx', mime)],
            }
            if pending:
                result['generation_request'] = {**pending.request, 'evidence_files': [
                    {'name': item['name'], 'sha256': item['sha256']} for item in requested_images
                ]}
            if error:
                result['error'] = str(error)[:800]
            return result

        try:
            with generation_scope(responses):
                while True:
                    render_started = time.monotonic()
                    cost['render_calls'] += 1
                    try:
                        images = render_pages(current, root / f'render-{repairs}')
                    finally:
                        cost['render_seconds'] += time.monotonic() - render_started
                    layout = layout_snapshot(current)
                    if len(images) != inspection['page_count'] or len(layout) != len(images):
                        raise ValueError('Final PPTX rendering did not cover every requested page')
                    review = review_pages(images, model, layout,
                                          source_sha256=hashlib.sha256(current.read_bytes()).hexdigest())
                    history.append({'pptx_sha256': hashlib.sha256(current.read_bytes()).hexdigest(),
                                    'status': review['status'], 'reviewed_pages': review['reviewed_pages']})
                    if review['status'] == 'passed':
                        if len(responses) != cost['model_requests']:
                            raise ValueError('Unused review responses do not match this execution')
                        return outcome('passed', review)
                    if repairs >= max_repairs:
                        return outcome('needs_revision', review, 'Local repair budget exhausted')
                    problem_pages = {page['page'] for page in review['pages'] if page['issues']}
                    problem_layout = [page for page in layout if page['page'] in problem_pages]
                    request = json.dumps({'findings': review['pages'], 'layout': problem_layout}, ensure_ascii=False)
                    plan = model(
                        'Repair only the geometry of the reported problem pages using the rendered images. '
                        'Preserve all text, notes, data and the page count. Return JSON only: '
                        '{"moves":[{"page":1,"shape_id":2,"expected_box":[x,y,w,h],"box":[x,y,w,h]}]}. '
                        'Use the exact inspected IDs and boxes in inches. Do not shrink fonts or remove content.',
                        request, [image for n, image in enumerate(images, 1) if n in problem_pages],
                    ).strip()
                    if plan.startswith('```'):
                        plan = plan.split('\n', 1)[1].rsplit('```', 1)[0].strip()
                    candidate = root / f'candidate-{repairs + 1}.pptx'
                    apply_layout_repairs(current, candidate, json.loads(plan),
                                         source_sha256=hashlib.sha256(current.read_bytes()).hexdigest(),
                                         allowed_pages=problem_pages)
                    current, repairs = candidate, repairs + 1
        except GenerationRequired as pending:
            return outcome('pending', pending=pending)
        except Exception as exc:
            # Original bytes survive missing renderer, invalid patches and failed re-review.
            logging.getLogger(__name__).warning('Final PPTX check or repair failed: %s', exc)
            return outcome('unavailable' if not history else 'needs_revision',
                           error='Final PPTX check or local repair failed; original bytes retained. '
                           'Inspect the host response or configure the renderer, then retry.')
