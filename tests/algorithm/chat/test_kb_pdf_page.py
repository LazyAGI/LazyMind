"""Only native PDF layout hits with unambiguous page provenance are citable."""
from copy import deepcopy
import json

from lazyllm.tools.rag import DocNode
import pytest

from lazymind.chat.engine.tools import kb
from lazymind.chat.service.utils.citations import build_source_node_from_item


def hit(page=16, kind='table'):
    bbox = [123.624, 99.792, 486.54, 649.44]
    text = 'Table 2: Fine-grained results in Visual Genome Relation dataset.'
    text += '\n| Model | Accuracy |\n| --- | --- |\n| CLIP | 0.59 |'
    return {
        'group': 'block',
        'content': text,
        'meta': {
            'page': page, 'type': kind, 'section_path': [], 'bbox': bbox,
            'lines': [{'page': page, 'type': kind, 'content': text, 'bbox': bbox}],
        },
        'global_meta': {
            'file_name': 'paper.pdf', 'core_original_content_type': 'application/pdf',
            'core_parse_content_type': 'application/pdf', 'core_convert_required': False,
        },
    }


def serialize(row):
    node = DocNode(text=row['content'], group=row['group'], metadata=deepcopy(row['meta']),
                   global_metadata=deepcopy(row['global_meta']))
    return (kb._serialize_doc_node_like(node), kb._store_dict_to_result({
        **row, 'meta': json.dumps(row['meta']), 'global_meta': json.dumps(row['global_meta']),
    }))


@pytest.mark.parametrize('page', [0, 16])
def test_physical_page_in_semantic_and_keyword_hits(page):
    row = hit(page)
    for result in serialize(row):
        assert result['pdf_page'] == page + 1
        assert result['metadata']['page'] == page
        assert 'pdf_page' not in result['metadata']
        source = build_source_node_from_item('1.1', result)
        assert source['pdf_page'] == page + 1
        assert source['page'] == page


@pytest.mark.parametrize('page', [True, '17', -1, 0, None, 17.0])
def test_citation_never_infers_a_pdf_page_from_untrusted_metadata(page):
    item = {'metadata': {'page': 16, 'pdf_page': 17}, 'pdf_page': page}
    source = build_source_node_from_item('1.1', item)
    assert source['page'] == 16
    assert 'pdf_page' not in source


@pytest.mark.parametrize('page', [-1, True, '16', 16.0, None, 100001])
def test_unknown_index_is_not_coerced(page):
    assert all('pdf_page' not in result for result in serialize(hit(page)))


@pytest.mark.parametrize('override', [
    {'core_convert_required': True}, {'core_original_content_type': 'image/png'},
    {'core_parse_content_type': 'application/octet-stream'},
])
def test_extension_or_converted_pdf_is_not_enough(override):
    row = hit()
    row['global_meta'].update(override)
    assert all('pdf_page' not in result for result in serialize(row))


def test_inherited_layout_and_mixed_pages_are_not_citable():
    rows = [hit(kind='paragraph')]  # OCR merges paragraphs across pages, retaining only the first bbox.
    rows.append(hit(kind='figure'))
    continuation = hit()
    continuation['content'] = 'Table 2: Repeated caption\n| CLIP | 0.59 |'
    continuation['meta']['lines'][0]['content'] = continuation['content']
    rows.append(continuation)
    for bbox in [[0, 0, 0, 0], [1, 2, 3], [0, 0, 1, float('inf')]]:
        row = hit()
        row['meta']['bbox'] = row['meta']['lines'][0]['bbox'] = bbox
        rows.append(row)
    for key in ['lines', 'bbox', 'section_path', 'page']:
        row = hit()
        row['meta'].pop(key)
        rows.append(row)
    for change in [{'page': 17}, {'page': 16.0}, {'type': 'paragraph'}]:
        row = hit()
        row['meta']['lines'].append({**row['meta']['lines'][0], **change})
        rows.append(row)
    rows.extend([{**hit(), 'group': 'line'}, {**hit(), 'content': 'Unrelated inherited metadata'}])
    for row in rows:
        assert all('pdf_page' not in result for result in serialize(row))


def test_citation_preserves_the_storage_name_and_presents_the_paper_title():
    source = build_source_node_from_item('1.1', {
        'global_metadata': {'display_name': '  ARO paper  ', 'file_name': 'paper.pdf'},
        'docid': 'doc-1',
    })
    assert source['display_name'] == 'ARO paper'
    assert source['file_name'] == 'paper.pdf'
    assert source['document_id'] == 'doc-1'
