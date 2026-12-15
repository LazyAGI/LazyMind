import json

import pytest

from lazymind.chat.service.utils.citations import (
    build_source_node_from_item,
    citation_source,
    register_citation_item,
    reset_citation_state,
)


VERSIONED_DOC = 'prebuiltv_' + '1' * 32
CORE_DOC = 'doc_' + '2' * 32
ALGORITHM_KB = 'algorithm-library'
CORE_DATASET = 'personal-library'


def prebuilt_result(docid=VERSIONED_DOC):
    return {
        'docid': docid,
        'kb_id': ALGORITHM_KB,
        'group': 'block',
        'number': 1,
        'text': 'The reading room opens at 15:00.',
        'global_metadata': {
            'docid': docid,
            'kb_id': ALGORITHM_KB,
            'core_document_id': CORE_DOC,
            'dataset_id': CORE_DATASET,
        },
    }


@pytest.mark.parametrize('raw_docid', [True, False])
def test_versioned_prebuilt_source_opens_the_stable_core_document(raw_docid):
    item = prebuilt_result()
    if not raw_docid:
        item.pop('docid')
    item['uid'] = 'imported-block'

    source = build_source_node_from_item('1.1', item)

    assert source['document_id'] == CORE_DOC
    assert source['dataset_id'] == CORE_DATASET
    assert source['segement_id'] == 'imported-block'
    assert source['content'] == item['text']
    assert item['global_metadata']['docid'] == VERSIONED_DOC
    assert 'url' not in source


@pytest.mark.parametrize(('raw_id', 'core_metadata'), [
    ('ordinary-document', CORE_DOC),
    (VERSIONED_DOC, ''),
    (VERSIONED_DOC, 123),
])
def test_citation_keeps_existing_route_without_versioned_core_metadata(raw_id, core_metadata):
    item = prebuilt_result(raw_id)
    item['global_metadata']['core_document_id'] = core_metadata
    # Per-segment metadata is sourced from the content, unlike the global
    # metadata stamped by Core when it submits the document.
    item['metadata'] = {'core_document_id': 'untrusted-document', 'dataset_id': 'untrusted-library'}

    source = build_source_node_from_item('1.1', item)

    assert source['document_id'] == raw_id
    assert source['dataset_id'] == ALGORITHM_KB


def test_prebuilt_citation_groups_keep_distinct_raw_document_versions():
    config = {}
    reset_citation_state(config)
    v1 = prebuilt_result()
    v2 = prebuilt_result('prebuiltv_' + '3' * 32)
    v2['text'] = 'The reading room now opens at 16:00.'

    index_v1 = register_citation_item(v1, config)['citation_index']
    index_v2 = register_citation_item(v2, config)['citation_index']

    assert (index_v1, index_v2) == ('1.1', '2.1')
    assert register_citation_item(v1, config)['citation_index'] == index_v1
    assert citation_source(config, index_v1)['document_id'] == CORE_DOC
    assert citation_source(config, index_v2)['document_id'] == CORE_DOC


def test_same_native_file_in_two_libraries_has_distinct_reusable_citations(tmp_path):
    from lazymind.common.base_ingestion import prepare_document

    config = {}
    reset_citation_state(config)
    hits = []
    for library in ('lab', 'personal'):
        path = tmp_path / library / 'paper.txt'
        path.parent.mkdir()
        path.write_text('A shared source with identical bytes.', encoding='utf-8')
        chunk = prepare_document(path, tmp_path)['chunks'][0]
        hits.append({'dataset_id': library, 'document_id': 'doc-' + library, 'uid': chunk['id'],
                     'text': chunk['text'], 'file_name': path.name, 'group': 'block', 'number': 0})

    assert hits[0]['uid'] == hits[1]['uid']
    assert [register_citation_item(hit, config)['ref'] for hit in hits] == ['[[1.1]]', '[[2.1]]']
    for hit in reversed(hits):
        index = hit['citation_index']
        source = citation_source(config, index)
        assert source['dataset_id'] == hit['dataset_id']
        assert source['document_id'] == hit['document_id']
        assert source['segement_id'] == hit['uid']
        assert register_citation_item(dict(source), config)['citation_index'] == index
        again = {'global_metadata': {'kb_id': hit['dataset_id'], 'docid': hit['document_id']},
                 'uid': hit['uid'], 'text': 'shorter snippet'}
        assert register_citation_item(again, config)['citation_index'] == index


def test_prebuilt_versions_sharing_one_uid_do_not_collapse_to_the_stable_route():
    config = {}
    reset_citation_state(config)
    v1 = dict(prebuilt_result(), uid='same-block')
    v2 = dict(prebuilt_result('prebuiltv_' + '3' * 32), uid='same-block')
    assert register_citation_item(v1, config)['ref'] == '[[1.1]]'
    assert register_citation_item(v2, config)['ref'] == '[[2.1]]'
    for index in ('1.1', '2.1'):
        assert citation_source(config, index)['document_id'] == CORE_DOC


@pytest.mark.parametrize('locator', [{'uid': 'same'}, {'group': 'block', 'number': 0}, {}])
def test_identical_document_ids_and_text_in_different_libraries_remain_distinct(locator):
    config = {}
    reset_citation_state(config)
    item = {'docid': 'same', 'text': 'shared content', **locator}
    assert register_citation_item(dict(item, kb_id='a'), config)['ref'] == '[[1.1]]'
    assert register_citation_item(dict(item, kb_id='b'), config)['ref'] == '[[2.1]]'
    assert register_citation_item(dict(item, kb_id='a'), config)['ref'] == '[[1.1]]'


def test_legacy_uid_map_is_reused_only_for_the_same_document():
    config = {}
    reset_citation_state(config)
    original = {'kb_id': 'alpha', 'docid': 'a', 'uid': 'shared', 'text': 'one'}
    register_citation_item(dict(original), config)
    config['_citation_key_map'] = {'uid:shared': '1.1'}
    assert register_citation_item(dict(original, docid='b'), config)['ref'] == '[[2.1]]'
    assert register_citation_item(dict(original), config)['ref'] == '[[1.1]]'
    assert citation_source(config, '1.1')['document_id'] == 'a'
    assert citation_source(config, '2.1')['document_id'] == 'b'


def test_first_numbered_segment_round_trips_without_uid():
    config = {}
    reset_citation_state(config)
    hit = {'kb_id': 'lab', 'docid': 'paper', 'group': 'block', 'number': 0, 'text': 'one'}
    assert register_citation_item(dict(hit), config)['ref'] == '[[1.1]]'
    source = citation_source(config, '1.1')
    assert source['segment_number'] == 0
    assert register_citation_item(dict(source), config)['ref'] == '[[1.1]]'
    assert register_citation_item(dict(hit, text='new excerpt'), config)['ref'] == '[[1.1]]'
    assert register_citation_item(dict(hit, number=1), config)['ref'] == '[[1.2]]'


def test_imported_identifiers_keep_library_document_boundary():
    config = {}
    reset_citation_state(config)
    hit = {'uid': 'hash:0:0:5', 'text': 'paper'}
    assert register_citation_item(dict(hit, kb_id='a:b', docid='c'), config)['ref'] == '[[1.1]]'
    assert register_citation_item(dict(hit, kb_id='a', docid='b:c'), config)['ref'] == '[[2.1]]'


def _legacy_snapshot(item, *, document_only=False, escaped=False):
    config = {}
    reset_citation_state(config)
    dataset_id = item['kb_id']
    if escaped:
        dataset_id = dataset_id.replace('%', '%25').replace(':', '%3A')
    key = f"doc:{dataset_id}:{item['docid']}"
    chunk_key = f"uid:{item.get('uid')}"
    if escaped:
        chunk_key = f'chunk:{len(key)}:{key}:{chunk_key}'
    config['_citation_sources']['1.1'] = build_source_node_from_item('1.1', item)
    config['_citation_key_map']['read:' + key if document_only else chunk_key] = '1.1'
    config['_citation_doc_key_map'][key] = 1
    config['_citation_next_chunk_index_map'][key] = 2
    config['_citation_next_doc_index'] = 2
    return json.loads(json.dumps(config))


@pytest.mark.parametrize(('old_kb', 'old_doc', 'kb', 'doc'), [
    ('a:b', 'c', 'a', 'b:c'),
    ('a%3Ab', 'c', 'a:b', 'c'),
])
@pytest.mark.parametrize('document_only', [False, True])
def test_snapshot_requires_both_source_route_and_raw_group(old_kb, old_doc, kb, doc, document_only):
    original = {'kb_id': old_kb, 'docid': old_doc}
    if not document_only:
        original.update(uid='same', text='same')
    config = _legacy_snapshot(original, document_only=document_only)
    incoming = dict(original, kb_id=kb, docid=doc)
    assert register_citation_item(incoming, config, document_only=document_only)['ref'] == '[[2.1]]'
    assert register_citation_item(original, config, document_only=document_only)['ref'] == '[[1.1]]'
    for index, item in [('1.1', original), ('2.1', incoming)]:
        source = citation_source(config, index)
        assert (source['dataset_id'], source['document_id']) == (item['kb_id'], item['docid'])
    config = json.loads(json.dumps(config))
    assert register_citation_item(dict(original, uid='next', text='new'), config)['ref'] == '[[1.2]]'
    assert register_citation_item(dict(incoming, uid='next', text='new'), config)['ref'] == '[[2.2]]'


@pytest.mark.parametrize('document_only', [False, True])
def test_global_dataset_id_distinguishes_sources_without_kb_id(document_only):
    config = {}
    reset_citation_state(config)
    for library, expected in [('a', '1.1'), ('b', '2.1'), ('a', '1.1')]:
        item = {'global_metadata': {'dataset_id': library, 'docid': 'doc'}}
        if not document_only:
            item.update(uid='same', text='same')
        assert register_citation_item(item, config, document_only=document_only)['citation_index'] == expected
        assert citation_source(config, expected)['dataset_id'] == library


@pytest.mark.parametrize('escaped', [False, True])
def test_snapshot_preserves_prebuilt_version_despite_shared_route(escaped):
    original = dict(prebuilt_result(), uid='same', kb_id='kb:special')
    config = _legacy_snapshot(original, escaped=escaped)
    other = dict(prebuilt_result('prebuiltv_' + '3' * 32), uid='same', kb_id='kb:special')
    assert register_citation_item(other, config)['ref'] == '[[2.1]]'
    assert register_citation_item(original, config)['ref'] == '[[1.1]]'
    assert register_citation_item(dict(original, uid='next'), config)['ref'] == '[[1.2]]'


@pytest.mark.parametrize('escaped', [False, True])
def test_legacy_prebuilt_raw_libraries_are_distinct_even_with_same_route_and_uid(escaped):
    kb, other = ('a:b', 'a%3Ab') if escaped else ('a%3Ab', 'a:b')
    original = dict(prebuilt_result(), uid='same', kb_id=kb)
    config = _legacy_snapshot(original, escaped=escaped)
    assert register_citation_item(dict(original, kb_id=other), config)['ref'] == '[[2.1]]'
    assert register_citation_item(original, config)['ref'] == '[[1.1]]'


def test_mixed_legacy_group_is_preserved_without_absorbing_new_sources():
    one = {'kb_id': 'a:b', 'docid': 'c', 'uid': 'first', 'text': 'original'}
    two = {'kb_id': 'a', 'docid': 'b:c', 'uid': 'second', 'text': 'second'}
    config = _legacy_snapshot(one)
    config['_citation_sources']['1.2'] = build_source_node_from_item('1.2', two)
    config['_citation_key_map']['uid:second'] = '1.2'
    assert register_citation_item(dict(one, uid='new'), config)['ref'] == '[[2.1]]'
    assert register_citation_item(two, config)['ref'] == '[[3.1]]'
    assert citation_source(config, '1.2')['content'] == 'second'


def test_snapshot_without_chunk_counter_does_not_reassign_prior_indices():
    original = {'kb_id': 'a', 'docid': 'doc', 'uid': 'first', 'text': 'one'}
    config = _legacy_snapshot(original)
    config['_citation_next_chunk_index_map'].clear()
    assert register_citation_item(dict(original, uid='new', text='new'), config)['ref'] == '[[1.2]]'
    assert citation_source(config, '1.1')['content'] == 'one'


def test_snapshot_without_document_counter_keeps_original_reference():
    original = {'kb_id': 'a:b', 'docid': 'c', 'uid': 'shared', 'text': 'original'}
    config = _legacy_snapshot(original)
    config.pop('_citation_next_doc_index')
    incoming = dict(original, kb_id='a', docid='b:c', text='new')
    assert register_citation_item(incoming, config)['ref'] == '[[2.1]]'
    assert citation_source(config, '1.1')['content'] == 'original'
