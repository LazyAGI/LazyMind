"""Project authorized figure pixels into one authoring request, outside the stored transcript."""
import base64
import re

_IMAGE_RECEIPT = re.compile(r"""['"]author_image_id['"]\s*:\s*['"]([0-9a-f]{24})['"]""")


def with_source_images(model_input, workspace, model):
    messages = model_input.get('input') if isinstance(model_input, dict) else model_input
    if not isinstance(messages, list):
        return model_input
    parts = []
    seen = set()
    for message in messages:
        if not isinstance(message, dict) or message.get('role') != 'tool' or message.get('name') != 'view_image':
            continue
        content = message.get('content')
        if not isinstance(content, str):
            continue
        receipt = _IMAGE_RECEIPT.search(content)
        key = receipt.group(1) if receipt else None
        ref = workspace.author_image_refs.get(key)
        if ref is None or key in seen:
            continue
        seen.add(key)
        if len(seen) > 3:
            parts.append({'type': 'text', 'text': 'Request additional figures in a separate view_image call.'})
            break
        pixels = workspace.source_image(**ref)
        data = base64.b64encode(pixels).decode('ascii')
        parts.append({'type': 'text', 'text': f'Original source image from view_image {key}: {ref}'})
        # Prebuilt content blocks pass through the provider's message converter unchanged.
        # Use the active adapter's own file encoding, including after a model switch.
        parts.extend(model._format_vl_chat_image_url(data, 'image/png'))
    if not parts:
        return model_input
    projected = [*messages, {'role': 'user', 'content': parts}]
    return {**model_input, 'input': projected} if isinstance(model_input, dict) else projected
