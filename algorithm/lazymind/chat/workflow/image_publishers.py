"""Native image publishers sharing the external adapter's deterministic validators."""
from __future__ import annotations
from typing import Any

from .image_request import effective_image_request
from .image_validation import validate_image_classification, validate_meme_brief_data


def classify_image_request(
    route: str,
    rationale: str,
    delivery_mode: str = 'not_applicable',
    needs_external_material: bool = False,
) -> dict[str, Any]:
    """Validate and publish the executing Agent's semantic classification.

    Args:
        route: Final deliverable: ordinary (new image), edit (change an existing
            source), or meme (reaction image/sticker, including uploaded sources).
        rationale: Reason grounded in the complete user request and actual inputs.
        delivery_mode: For meme: static, dynamic, or unspecified. Otherwise not_applicable.
        needs_external_material: Whether the user requests external source retrieval.

    Image presence comes exclusively from bound source_image inputs, never from
    wording such as "this card" or an Agent's claim of an upload. This validator
    makes no model call; the current step Agent performs semantic reasoning.
    """
    from lazymind.chat.engine.subagent.context import require_context
    from lazymind.chat.engine.subagent.tools import _save_artifact

    ctx = require_context()
    route_plan = validate_image_classification(
        effective_image_request(ctx.params or {}), len(_bound_image_refs('source_image')),
        route, rationale, delivery_mode, needs_external_material,
    )
    saved = _save_artifact(
        'route_plan',
        route_plan,
        content_type='json',
        source_tool='classify_image_request',
        internal_publish=True,
    )
    return {'status': 'ok', 'route_plan': route_plan, 'artifact': saved}


def _bound_image_refs(key: str) -> list[str]:
    from lazymind.chat.engine.subagent.context import require_context

    value = (require_context().params.get('remote_inputs') or {}).get(key)
    values = value if isinstance(value, list) else [value]
    refs = []
    for value in values:
        ref = (value.get('path') or value.get('image_url') or value.get('url')) if isinstance(value, dict) else value
        if ref and str(ref) not in refs:
            refs.append(str(ref))
    return refs


def save_validated_meme_brief(meme_brief_data: dict[str, Any]) -> dict[str, Any]:
    """Validate and save the only authoritative meme brief for this Attempt.

    The original Workflow launch request is read from the trusted SubAgent
    context, so callers cannot lower the expected count supplied by the user.

    Args:
        meme_brief_data: Complete Meme Brief JSON object.

    Returns:
        Validation counters and the artifact-save result.
    """
    from lazymind.chat.engine.subagent.context import require_context
    from lazymind.chat.engine.subagent.tools import _save_artifact

    ctx = require_context()
    original_request = effective_image_request(ctx.params or {})
    validation = validate_meme_brief_data(
        meme_brief_data,
        original_request,
    )
    saved = _save_artifact(
        'meme_brief_data',
        meme_brief_data,
        content_type='json',
        source_tool='save_validated_meme_brief',
        internal_publish=True,
    )
    return {'status': 'ok', 'validation': validation, 'artifact': saved}
