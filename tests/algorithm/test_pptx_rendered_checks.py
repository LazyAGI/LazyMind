"""Cross-object collisions from rendered PDF geometry, not allocated box intersections."""
from lazymind.chat.engine.tools.file_resources.pptx_rendered_checks import page_findings


def span(text, box, seqno=1):
    return {'chars': [(ord(char), 0) for char in text], 'bbox': box, 'seqno': seqno, 'type': 0}


LAYOUT = {'shapes': [
    {'shape_id': 2, 'text': 'Upper paragraph tail', 'box': [1, 1, 4, 1]},
    {'shape_id': 3, 'text': 'Following paragraph', 'box': [1, 2, 4, 1]},
]}


def test_rendered_tail_overlap_is_caught_even_when_allocated_boxes_do_not_overlap():
    traces = [span('Upper paragraph tail', [72, 140, 250, 164]),
              span('Following paragraph', [72, 150, 250, 174])]
    result = page_findings(traces, [], LAYOUT)
    assert {item['kind'] for item in result} == {'rendered_text_overflow', 'rendered_text_overlap'}
    assert next(item for item in result if item['kind'] == 'rendered_text_overlap')['shape_ids'] == [2, 3]


def test_background_and_later_transparent_panel_are_not_opaque_occlusion():
    traces = [span('Upper paragraph tail', [72, 90, 250, 114], seqno=3)]
    background = {'seqno': 1, 'fill': (1, 1, 1), 'fill_opacity': 1,
                  'rect': [0, 0, 720, 540], 'items': [('re',)]}
    translucent = {**background, 'seqno': 4, 'fill_opacity': .2}
    assert page_findings(traces, [background, translucent], LAYOUT) == []
    late_panel = {**background, 'seqno': 4, 'rect': [72, 100, 260, 150]}
    result = page_findings(traces, [late_panel], LAYOUT)
    assert [item['kind'] for item in result] == ['rendered_text_occlusion']


def test_split_spans_in_the_same_text_object_do_not_report_cross_object_collisions():
    traces = [span('Upper paragraph', [72, 90, 250, 114]), span('tail', [230, 90, 260, 114])]
    assert page_findings(traces, [], LAYOUT) == []


def test_ambiguous_text_and_invisible_text_do_not_invent_an_object_binding():
    traces = [span('paragraph', [72, 150, 250, 174]),
              {**span('Upper paragraph tail', [72, 140, 250, 164]), 'type': 3}]
    assert page_findings(traces, [], LAYOUT) == []


def test_rotated_and_vertical_text_is_left_to_pixel_review(tmp_path):
    from pptx import Presentation
    from pptx.util import Inches
    from lazymind.chat.engine.tools.file_resources.pptx_layout_edit import layout_snapshot

    prs = Presentation()
    slide = prs.slides.add_slide(prs.slide_layouts[6])
    shape = slide.shapes.add_textbox(Inches(2), Inches(2), Inches(4), Inches(.6))
    shape.text, shape.rotation = 'Legitimate rotated label', 90
    path = tmp_path / 'rotation.pptx'
    prs.save(path)
    layout = layout_snapshot(path)[0]
    assert layout['shapes'][0]['rotation'] == 90
    trace = span(shape.text, [260, 40, 280, 320])
    assert page_findings([trace], [], layout) == []
    assert page_findings([{**span('Upper paragraph tail', [72, 140, 250, 164]), 'dir': (0, 1)}], [], LAYOUT) == []
    # The horizontal defect from the screenshots remains a hard finding.
    assert page_findings([span('Upper paragraph tail', [72, 140, 250, 164])], [], LAYOUT)
