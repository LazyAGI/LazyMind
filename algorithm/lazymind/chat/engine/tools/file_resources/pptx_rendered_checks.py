"""Conservative, cross-object findings from the final renderer's text geometry."""
import re


def _normal(text):
    return re.sub(r'\s+', ' ', text).strip()


def _intersection(first, second):
    return (min(first[2], second[2]) - max(first[0], second[0]),
            min(first[3], second[3]) - max(first[1], second[1]))


def page_findings(traces, drawings, layout):
    """Ignore backgrounds/containers and ambiguous ownership; do not certify aesthetics.

    PDF text spans can split a single line at font/encoding boundaries. Only
    different, uniquely identified native text objects are compared. Filled
    rectangles are considered occluders only when painted after the text.
    """
    # Native boxes are unrotated. A rotated/vertical span's axis-aligned PDF bbox
    # is not comparable to that box, nor a reliable cross-object intersection.
    # Keep those cases in the pixel review instead of inventing hard conflicts.
    shapes = [shape for shape in layout['shapes'] if (shape.get('text') or shape.get('paragraphs'))
              and abs(shape.get('rotation', 0) % 360) < .0001]
    spans = []
    for span in traces:
        if (span.get('type') == 3 or span.get('opacity', 1) < .95
                or tuple(span.get('dir', (1, 0))) != (1, 0)):
            continue
        text = _normal(''.join(chr(char[0]) for char in span['chars']))
        if not text:
            continue
        owners = [shape for shape in shapes if text in _normal('\n'.join(
            shape.get('paragraphs') or [shape.get('text', '')]))]
        if len(owners) != 1:
            continue
        spans.append({**span, 'text': text, 'shape_id': owners[0]['shape_id']})
    findings, pairs = [], set()
    for span in spans:
        owner = next(shape for shape in shapes if shape['shape_id'] == span['shape_id'])
        x, y, width, height = [value * 72 for value in owner['box']]
        box = span['bbox']
        key = ('overflow', span['shape_id'])
        if (key not in pairs and (box[0] < x - 3 or box[1] < y - 3
                                  or box[2] > x + width + 3 or box[3] > y + height + 3)):
            pairs.add(key)
            findings.append({
                'shape_ids': [span['shape_id']], 'kind': 'rendered_text_overflow',
                'problem': f'Rendered text extends outside its allocated box: {span["text"][:100]!r}',
                'fix': 'Allocate the actual rendered text height/width and reflow neighbouring blocks.',
            })
    for index, first in enumerate(spans):
        for second in spans[index + 1:]:
            if first['shape_id'] == second['shape_id']:
                continue
            width, height = _intersection(first['bbox'], second['bbox'])
            pair = tuple(sorted((first['shape_id'], second['shape_id'])))
            key = ('text', *pair)
            if width <= 8 or height <= 3 or key in pairs:
                continue
            pairs.add(key)
            findings.append({
                'shape_ids': list(pair), 'kind': 'rendered_text_overlap',
                'problem': f'Rendered text objects overlap: {first["text"][:100]!r} / {second["text"][:100]!r}',
                'fix': 'Reflow these text blocks using their rendered line heights, then render the PPTX again.',
                'intersection_pt': [round(width, 3), round(height, 3)],
            })
        for drawing in drawings:
            if (drawing.get('seqno', -1) <= first.get('seqno', -1) or drawing.get('fill') is None
                    or drawing.get('fill_opacity', 1) < .95
                    or len(drawing.get('items', [])) != 1 or drawing['items'][0][0] != 're'):
                continue
            rectangle = list(drawing['rect'])
            width, height = _intersection(first['bbox'], rectangle)
            if width <= 8 or height <= 3:
                continue
            key = ('rectangle', first['shape_id'], drawing['seqno'])
            if key in pairs:
                continue
            pairs.add(key)
            findings.append({
                'shape_ids': [first['shape_id']], 'kind': 'rendered_text_occlusion',
                'problem': f'A later opaque rectangle covers rendered text: {first["text"][:100]!r}',
                'fix': 'Move the following panel or reflow the body text; do not hide or delete the text.',
                'intersection_pt': [round(width, 3), round(height, 3)],
            })
    return findings
