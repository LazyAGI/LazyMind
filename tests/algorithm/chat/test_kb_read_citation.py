from types import SimpleNamespace

import pytest

from lazymind.chat.engine.tools.infra.tool_result_citations import CitationResultMiddleware
from lazymind.chat.engine.tools.lazy_kb import KBToolkit
from lazymind.chat.service.utils.citations import (
    annotate_citations, materialize_source_views, reset_citation_state,
)


def process(value, state, collect_only=False):
    tool = SimpleNamespace(_instance=KBToolkit(), _method_name='read_document')
    middleware = CitationResultMiddleware(SimpleNamespace(tools_info={'read': tool}))
    return middleware._process_result(
        {'function': {'name': 'read'}}, {'ok': True, 'value': value},
        state, collect_only=collect_only,
    )['value']


def test_whole_document_refs_are_distinct_from_segments_and_do_not_store_the_text():
    state = {}
    reset_citation_state(state)
    value = {'dataset_id': 'library', 'document_id': 'pdf', 'file_name': 'FA3.pdf',
             'content': {'text': 'full manuscript' * 50000, 'truncated': True}}
    result = process(value, state)
    assert list(result)[0] == 'ref'
    assert result['ref'] == process(value, state)['ref'] == '[[1.1]]'
    assert result['content'] is value['content']
    assert 'ref' not in value
    assert process({**value, 'dataset_id': 'other'}, state)['ref'] == '[[2.1]]'
    segment = annotate_citations({'kb_id': 'library', 'docid': 'pdf', 'uid': 'block',
                                  'text': 'passage'}, state)
    assert segment['ref'] == '[[1.2]]'
    doc = materialize_source_views(state)[0]
    assert doc['source_roles'] == ['fetched']
    assert doc['document_id'] == 'pdf' and doc['dataset_id'] == 'library'
    assert doc['file_name'] == 'FA3.pdf'
    assert not doc['content'] and not doc['segement_id'] and 'pdf_page' not in doc
    assert 'full manuscript' not in repr(state)


@pytest.mark.parametrize('missing', ['file_name', 'dataset_id', 'document_id', 'content'])
def test_only_register_readable_documents_and_respect_collection_mode(missing):
    state = {}
    reset_citation_state(state)
    value = {'dataset_id': 'k', 'document_id': 'd', 'file_name': 'p', 'content': {'text': 'sample'}}
    partial = {**value, missing: {} if missing == 'content' else ''}
    assert process(partial, state) == partial
    assert not materialize_source_views(state)
    assert process(value, state, collect_only=True) is value
    assert len(materialize_source_views(state)) == 1


def test_search_model_view_keeps_evidence_and_registered_locations_without_repeating_storage_metadata():
    tool = SimpleNamespace(_instance=KBToolkit(), _method_name='kb_search')
    middleware = CitationResultMiddleware(SimpleNamespace(tools_info={'search': tool}))
    state = {}
    reset_citation_state(state)
    raw = {'total': 8, 'items': [
        {'uid': f'block-{i}', 'docid': 'prebuiltv_1', 'kb_id': 'source', 'file_name':'paper.pdf',
         'text': 'a' * 1200, 'pdf_page': 17,
         'metadata': {'page': 16, 'bbox': [1, 2, 3, 4], 'type':'table'},
         'global_metadata': {'core_document_id':'doc', 'dataset_id':'library', 'display_name':'Actual title',
                             'core_parse_stored_path':'/private/' + 'x' * 1400}}
        for i in range(8)
    ]}
    call = {'function': {'name':'search'}}
    result = middleware._process_result(call, {'ok':True, 'value':raw}, state)['value']
    assert len(str(raw).encode()) > 16384 > len(str(result).encode())
    assert '/private/' not in str(result)
    assert result['items'][0]['ref'] == '[[1.1]]'
    assert result['items'][0]['file_name'] == 'Actual title'
    assert result['items'][0]['pdf_page'] == 17
    assert 'page' not in result['items'][0]['metadata']
    sources = materialize_source_views(state)
    assert len(sources) == result['total'] == 8
    assert sources[0]['document_id'] == 'doc' and sources[0]['dataset_id'] == 'library'
    assert sources[0]['page'] == 16 and sources[0]['bbox'] == [1, 2, 3, 4]
    assert all(item['text'] == 'a' * 1200 for item in result['items'])
    reset_citation_state(state)
    delegated = middleware._process_result(call, {'ok':True, 'value':raw}, state, collect_only=True)['value']
    assert len(str(delegated).encode()) < 16384
    assert all('ref' not in hit and 'global_metadata' not in hit for hit in delegated['items'])
    assert [hit['text'] for hit in delegated['items']] == [hit['text'] for hit in raw['items']]
    assert delegated['items'][0]['pdf_page'] == 17
    assert delegated['items'][0]['core_dataset_id'] == 'library'
    assert '/private/' in str(raw) and '/private/' not in str(delegated)
    assert materialize_source_views(state) == sources


def test_query_reads_register_distinct_scoped_passages_without_storing_entire_document():
    from lazymind.chat.engine.tools.infra.paper_evidence import focused_read
    state = {}
    reset_citation_state(state)
    original = {'dataset_id': 'k', 'document_id': 'd', 'file_name': 'a.PDF', 'content': {'text': 'unrelated'}}
    document = {'version': 1, 'source_sha256': 'a' * 64, 'pages': [{'index': 0}, {'index': 1}],
                'blocks': [{'page': i, 'text': f'average error reduction {i}'} for i in range(2)]}
    ir = {'status': 'ready', 'source_sha256': 'a' * 64, 'document': document}
    seen = []

    def read(path):
        seen.append(path)
        return {'/p:read': original, '/p/pdf-ir?evidence_pages=true': ir}[path]

    assert focused_read(read, '/p', 'k', 'd', '') is original
    assert seen == ['/p:read']
    result = focused_read(read, '/p', 'k', 'd', 'error reduction')
    hits = process(result, state)['passages']
    assert [hit['ref'] for hit in hits] == ['[[1.1]]', '[[1.2]]']
    assert 'unrelated' not in repr(result)
    assert 'parsed_page' not in hits[0] and 'position' not in hits[0]
    collected = process(result, state, collect_only=True)
    assert collected['passages'] == [{'text': hit['text']} for hit in hits]
    assert 'ref' not in result['passages'][0]
    sources = materialize_source_views(state)
    assert [s['page'] for s in sources] == [0, 1]
    assert all(s['metadata']['source_sha256'] == 'a' * 64 and 'pdf_page' not in s for s in sources)
    assert process(original, state)['ref'] == '[[1.3]]'
    ir['source_sha256'] = 'b' * 64
    assert focused_read(read, '/p', 'k', 'd', 'error') is original
    document['source_sha256'] = 'b' * 64
    assert process(focused_read(read, '/p', 'k', 'd', 'error'), state)['passages'][0]['ref'] == '[[1.4]]'
    assert focused_read(read, '/p', 'k', 'd', 'nonsenseword') is original
    assert focused_read(read, '/p', 'other', 'd', 'error') is original
    assert seen[-1] == '/p:read'


def test_focused_read_omits_reader_only_table_controls():
    from lazymind.chat.engine.tools.infra.paper_evidence import focused_read
    original = {'dataset_id': 'k', 'document_id': 'd', 'file_name': 'a.pdf'}
    digest = 'f' * 64
    table = {'captions': ['Table 3 precision'], 'rows': [{'cells': [{'text': '0.0091'}]}]}
    ir = {'status': 'ready', 'source_sha256': digest, 'document': {
        'version': 1, 'source_sha256': digest, 'pages': [{'index': 0}],
        'blocks': [{'type': 'table', 'page': 0, 'id': 'private-locator', 'table': table}]}}
    result = focused_read({'/p:read': original, '/p/pdf-ir?evidence_pages=true': ir}.__getitem__, '/p', 'k', 'd', 'Table 3 precision')
    assert result['passages'][0]['text'] == 'Table 3 precision\n0.0091'


def test_scoped_read_recovers_a_metric_on_the_next_physical_page():
    from copy import deepcopy
    from lazymind.chat.engine.tools.infra.paper_evidence import focused_read
    from lazymind.chat.service.paper_answer import _evidence_document, _ir_passages, _rank
    digest = 'd' * 64
    text = 'We measure training time until the target is reached.'
    result = 'Speedup was 1.70 on average.'
    block = {'id': 'body', 'page': 13, 'type': 'text', 'text': text + ' ' + result}
    ir = {'status': 'ready', 'source_sha256': digest,
          'document': {'version': 1, 'source_sha256': digest, 'blocks': [block],
                       'pages': [{'index': 13}, {'index': 14}]},
          'evidence_pages': [{'parent_block_id': 'body', 'page': 13, 'text': text},
                             {'parent_block_id': 'body', 'page': 14, 'text': result}]}
    frozen = deepcopy(ir)
    original = {'dataset_id': 'k', 'document_id': 'd', 'file_name': 'a.pdf'}
    hits = focused_read({'/p:read': original, '/p/pdf-ir?evidence_pages=true': ir}.__getitem__,
                        '/p', 'k', 'd', 'target training time')
    assert [(h['parsed_page'], h['text']) for h in hits['passages']] == [(14, text), (15, result)]
    windows = _ir_passages(_evidence_document(ir))
    assert [p.text for p in _rank(windows, 'page 14')] == [text]
    assert [p.text for p in _rank(windows, 'page 15')] == [result]
    assert ir == frozen
    for mutation in [{'page': -1}, {'page': True}, {'page': 19}, {'text': ''}, {'parent_block_id': 'other'}]:
        invalid = deepcopy(ir)
        invalid['evidence_pages'][1].update(mutation)
        assert _evidence_document(invalid) == ir['document']
