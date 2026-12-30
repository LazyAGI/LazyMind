"""Audited model-free image tools for external workflow steps."""
import base64
from contextvars import ContextVar
from io import BytesIO

from lazyllm.tools.agent import ToolExecutionError

from .external_ppt_tools import ExternalToolError, MAX_FILE_BYTES, _file
from .image_request import effective_image_request
from .image_validation import validate_image_classification, validate_meme_brief_data


IMAGE_BINDING = '''"""Audited image validation publishers; Core owns bound inputs and publication."""
from lazymind.chat.workflow.image_publishers import classify_image_request, save_validated_meme_brief  # noqa: F401
'''
TOOL_STEPS = {'classify_image_request': ('classify_request', 'route_plan'),
              'save_validated_meme_brief': ('meme_brief', 'meme_brief_data')}
_context = ContextVar('external_image_publisher_context')


def meme_add_caption(content_base64: str, caption: str, caption_box: list[float] | None = None,
                     text_color: str = '#FFFFFF', stroke_color: str = '#000000',
                     stroke_width_ratio: float = 0.08) -> dict:
    """Render the exact caption on one still image. Use normalized [left, top, right, bottom] coordinates.

    Supply the prepared image bytes as content_base64 via arguments_file. Set result_directory
    and publish files[0].local_path as the final image in the declared slot, preserving item order.
    """
    from PIL import Image
    from lazymind.chat.engine.tools.infra.image_workflow_support import _render_caption_frame

    if len(content_base64) > MAX_FILE_BYTES * 4 // 3:
        raise ExternalToolError('INVALID_ARGUMENT', 'The image exceeds 24 MiB.', public=True)
    try:
        raw = base64.b64decode(content_base64, validate=True)
        with Image.open(BytesIO(raw), formats=('PNG', 'JPEG', 'WEBP', 'GIF')) as source:
            if source.width * source.height > 32_000_000 or getattr(source, 'is_animated', False):
                raise ValueError
            source.load()
    except (ValueError, OSError, Image.DecompressionBombError) as exc:
        raise ExternalToolError('INVALID_ARGUMENT', 'Supply one static PNG, JPEG, WebP or GIF up to 32 MP.',
                                public=True) from exc
    try:
        rendered, layout = _render_caption_frame(source, caption, caption_box, text_color, stroke_color,
                                                 stroke_width_ratio)
    except ValueError as exc:
        raise ExternalToolError('INVALID_ARGUMENT', 'Check the caption, box, colors and stroke width.',
                                public=True) from exc
    except RuntimeError as exc:
        raise ExternalToolError('DEPENDENCY_MISSING', 'Install a font that supports the caption characters.',
                                public=True) from exc
    output = BytesIO()
    rendered.save(output, format='PNG')
    return {'status': 'ok', 'caption': caption, 'text_bbox_px': layout['text_bbox_px'],
            'files': [_file(output.getvalue(), 'captioned.png', 'image/png')]}


def _publication(slot, value, **details):
    return {'status': 'ok', **details, 'publication_outputs': [
        {'slot': slot, 'content_type': 'json', 'seq': 1, 'value': value},
    ]}


def classify_image_request(route: str, rationale: str, delivery_mode: str = 'not_applicable',
                           needs_external_material: bool = False) -> dict:
    """Validate the final deliverable using Core-owned source bindings and publish its route."""
    context = _context.get()
    value = validate_image_classification(
        effective_image_request(context), context['source_count'], route, rationale,
        delivery_mode, needs_external_material,
    )
    return _publication('route_plan', value, route_plan=value)


def save_validated_meme_brief(meme_brief_data: dict) -> dict:
    """Validate the complete ordered meme brief against the immutable request, then publish it."""
    validation = validate_meme_brief_data(meme_brief_data, effective_image_request(_context.get()))
    return _publication('meme_brief_data', meme_brief_data, validation=validation)


def call(request, function, arguments):
    context = request.trusted_context
    expected_step, _ = TOOL_STEPS[request.tool_name]
    if (not isinstance(context, dict) or context.get('revision') != request.revision_id
            or context.get('step_id') != request.step_id or request.step_id != expected_step
            or type(context.get('source_count')) is not int or context['source_count'] < 0
            or not isinstance(context.get('launch_user_input'), str)
            or not isinstance(context.get('current_user_input'), str)):
        raise ExternalToolError('TOOL_NOT_ALLOWED', 'A matching Core-owned image context is required.')
    token = _context.set(context)
    try:
        return {'result': function(**arguments)}
    except ToolExecutionError as exc:
        raise ExternalToolError('INVALID_ARGUMENT', str(exc), public=True) from exc
    finally:
        _context.reset(token)
