"""Edit the slide sequence and pictures in the selected presentation."""
from copy import deepcopy
import hashlib
import re
from io import BytesIO
from pathlib import Path

from PIL import Image
from pptx import Presentation
from pptx.dml.color import RGBColor
from pptx.enum.shapes import PP_PLACEHOLDER
from pptx.shapes.picture import Picture
from pptx.util import Inches


def _position(value, count):
    if type(value) is not int or not 1 <= value <= count:
        raise ValueError(f'Page must be between 1 and {count}')
    return value - 1


def _body(slide):
    return next((shape for shape in slide.placeholders
                 if shape.placeholder_format.type in (PP_PLACEHOLDER.BODY, PP_PLACEHOLDER.OBJECT)
                 and shape.has_text_frame), None)


def _write_text(target, reference, text):
    target.text = text
    if reference is None:
        return
    target.left, target.top, target.width, target.height = (
        reference.left, reference.top, reference.width, reference.height)
    reference_paragraph = reference.text_frame.paragraphs[0]
    paragraph = target.text_frame.paragraphs[0]
    if reference_paragraph._p.pPr is not None:
        paragraph._p.insert(0, deepcopy(reference_paragraph._p.pPr))
    if reference_paragraph.runs and paragraph.runs:
        props = reference_paragraph.runs[0]._r.rPr
        if props is not None:
            paragraph.runs[0]._r.insert(0, deepcopy(props))


def _insert_slide(deck, position, spec):
    neighbor = deck.slides[max(0, position - 1)]
    reference_page = spec.get('reference_page')
    if reference_page is not None:
        reference = deck.slides[_position(reference_page, len(deck.slides))]
    else:
        reference = next(slide for slide in deck.slides if slide.slide_layout == neighbor.slide_layout)
    slide = deck.slides.add_slide(reference.slide_layout)
    title = slide.shapes.title
    if title is None:
        title = slide.shapes.add_textbox(deck.slide_width // 16, deck.slide_height // 20,
                                         deck.slide_width * 7 // 8, deck.slide_height // 6)
    body = _body(slide)
    if body is None:
        body = slide.shapes.add_textbox(deck.slide_width // 16, deck.slide_height // 4,
                                        deck.slide_width * 7 // 8, deck.slide_height * 2 // 3)
    _write_text(title, reference.shapes.title, spec['title'])
    _write_text(body, _body(reference), spec.get('body', ''))
    if spec.get('text_color'):
        color = spec['text_color']
        if not re.fullmatch(r'#[0-9A-Fa-f]{6}', color):
            raise ValueError('New slide text color must be a six-digit hex value')
        for shape in (title, body):
            for paragraph in shape.text_frame.paragraphs:
                for run in paragraph.runs:
                    run.font.color.rgb = RGBColor.from_string(color[1:])
    if spec.get('notes'):
        slide.notes_slide.notes_text_frame.text = spec['notes']
    ids = deck.slides._sldIdLst
    ids.insert(position, ids[-1])


def edit_slides(source: Path, output: Path, source_sha256: str, edits, read_image) -> dict:
    if hashlib.sha256(source.read_bytes()).hexdigest() != source_sha256:
        raise ValueError('Deck changed. Inspect the current version again.')
    deck = Presentation(source)
    ids = deck.slides._sldIdLst
    for edit in edits:
        operation = edit['op']
        if operation == 'reorder':
            order = list(edit['order'])
            if any(type(page) is not int for page in order) or sorted(order) != list(range(1, len(ids) + 1)):
                raise ValueError('Order must contain every current page exactly once')
            previous = list(ids)
            ids[:] = [previous[page - 1] for page in order]
        elif operation == 'insert':
            position = _position(edit.get('page', len(ids) + 1), len(ids) + 1)
            _insert_slide(deck, position, edit)
        elif operation in ('replace_image', 'add_image'):
            slide = deck.slides[_position(edit['page'], len(ids))]
            image = BytesIO(read_image(edit['filename'])[1])
            if operation == 'add_image':
                box = list(edit['box'])
                if len(box) != 4 or min(box[:2]) < 0 or min(box[2:]) <= 0:
                    raise ValueError('Image box requires x, y, width and height in inches')
                with Image.open(image) as picture:
                    width, height = picture.size
                image.seek(0)
                scale = min(box[2] / width, box[3] / height)
                slide.shapes.add_picture(image, Inches(box[0]), Inches(box[1]),
                                         Inches(width * scale), Inches(height * scale))
            else:
                pictures = [shape for shape in slide.shapes if isinstance(shape, Picture)]
                if edit.get('shape_id') is not None:
                    pictures = [shape for shape in pictures if shape.shape_id == edit['shape_id']]
                if len(pictures) != 1:
                    raise ValueError('Choose one existing picture by its inspected shape ID')
                blip = pictures[0]._pic.blipFill.blip
                previous = blip.rEmbed
                _, blip.rEmbed = slide.part.get_or_add_image_part(image)
                if previous and previous not in slide._element.xpath('//@r:embed | //@r:link'):
                    slide.part.drop_rel(previous)
        else:
            raise ValueError(f'Unsupported slide edit: {operation}')
    deck.save(output)
    return {'slide_count': len(ids)}
