"""Optional server adapter; the external host owns vision and all model responses."""
from __future__ import annotations

import base64
from pathlib import Path
import tempfile
import time

from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview, MAX_REPAIRS, ReviewPending


def ppt_review_pptx(content_base64: str, generation_responses: list[dict] | None = None,
                    max_repairs: int = MAX_REPAIRS) -> dict:
    """Optional fallback when the host cannot render/repair the final PPTX itself.

    The host inspects actual PNGs with its own model and replays accumulated
    {request_hash,text} responses. This adapter never calls another provider.
    All adapters share the same final-file geometry-only policy and a maximum
    of two repair attempts. Failed/unavailable results preserve the original
    file with ok=false. A generation_required response is pending, not passed.
    """
    from .external_ppt_tools import ExternalToolError, _file, ppt_inspect_pptx
    from .action_generation import GenerationRequired, generate, generation_scope

    started = time.monotonic()
    inspection = ppt_inspect_pptx(content_base64)
    if inspection['page_count'] > 100 or type(max_repairs) is not int or not 0 <= max_repairs <= MAX_REPAIRS:
        raise ExternalToolError('INVALID_ARGUMENT', 'Review supports 1..100 pages and max_repairs 0..2.', public=True)
    responses = generation_responses if generation_responses is not None else []
    if (not isinstance(responses, list) or len(responses) > 77
            or any(not isinstance(item, dict) or set(item) != {'request_hash', 'text'}
                   or not isinstance(item['request_hash'], str) or not isinstance(item['text'], str)
                   or len(item['text'].encode()) > 1024 * 1024 for item in responses)
            or sum(len(item['text'].encode()) for item in responses) > 4 * 1024 * 1024):
        raise ExternalToolError('INVALID_ARGUMENT', 'Provide bounded {request_hash,text} review responses.', public=True)
    with tempfile.TemporaryDirectory(prefix='pptx-delivery-review-') as directory:
        source = Path(directory) / 'presentation.pptx'
        source.write_bytes(base64.b64decode(content_base64, validate=True))
        session = DeliveryReview(source, Path(directory) / 'review', max_repairs=max_repairs)
        requested_images, pending = [], None

        def model(system, prompt, images):
            nonlocal requested_images, pending
            requested_images = [_file(Path(image).read_bytes(), Path(image).name, 'image/png') for image in images]
            try:
                return generate(system, prompt, request_name=f'pptx-delivery:{session.cost["model_requests"]}')
            except GenerationRequired as request:
                pending = request
                raise ReviewPending() from request

        try:
            with generation_scope(responses):
                session.run(model)
        except ReviewPending:
            pass
        if session.status == 'passed' and len(responses) != session.cost['model_requests']:
            session.status, session.error = 'needs_revision', 'Unused review responses do not match this execution'
        result = session.receipt()
        # Paths and upstream exception text are private; only bounded bytes leave
        # the service. The common state machine owns policy, prompts and budget.
        result.pop('screenshots', None)
        result['repair_error'] = (
            'Final PPTX review or repair did not pass; original retained.' if session.error else None)
        result.update(ok=session.status == 'passed', status='generation_required' if pending else session.status,
                      validation_owner='external-agent', page_count=inspection['page_count'],
                      files=requested_images if pending else [_file(
                          session.selected.read_bytes(), 'presentation.pptx',
                          'application/vnd.openxmlformats-officedocument.presentationml.presentation')])
        result['cost'].update(new_model_requests=int(pending is not None), supplied_model_responses=len(responses))
        if pending:
            result['final_sha256'] = None
            result['generation_request'] = {**pending.request, 'evidence_files': [
                {'name': item['name'], 'sha256': item['sha256']} for item in requested_images]}
    result['cost']['wall_seconds'] = round(time.monotonic() - started, 6)
    return result
