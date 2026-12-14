"""Audited model-free image publishers; Core supplies bindings and commits outputs."""
from contextvars import ContextVar

from lazyllm.tools.agent import ToolExecutionError

from .external_ppt_tools import ExternalToolError
from .image_request import effective_image_request
from .image_validation import validate_image_classification, validate_meme_brief_data


IMAGE_BINDING = '''"""Audited image validation publishers; Core owns bound inputs and publication."""
from lazymind.chat.workflow.image_publishers import classify_image_request, save_validated_meme_brief  # noqa: F401
'''
TOOL_STEPS = {'classify_image_request': ('classify_request', 'route_plan'),
              'save_validated_meme_brief': ('meme_brief', 'meme_brief_data')}
_context = ContextVar('external_image_publisher_context')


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
