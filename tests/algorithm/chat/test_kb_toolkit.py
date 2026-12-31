import pytest
from types import SimpleNamespace
import lazyllm
from lazyllm import init_session, locals as lazyllm_locals
from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.agent.toolsManager import ToolManager
from lazyllm.tools.tools.search import SearchBase
from lazymind.chat.engine.tools.kb import KBToolkit
from lazymind.chat.engine.tools.infra import CitationResultMiddleware
from lazymind.chat.engine.tools.lazy_kb import KBToolkit as LazyKBToolkit
from lazymind.chat.service.utils.citations import (
    CITATION_REFS_KEY,
    materialize_source_views,
    reset_citation_state,
    rewrite_citations,
)


def test_kb_toolkit_is_available_without_selected_kb():
    lazyllm.globals['agentic_config'] = {'filters': {}}
    toolkit = KBToolkit()
    assert toolkit.__public_apis__ == [
        'read_document', 'kb_search', 'kb_get_parent_node', 'kb_get_window_nodes', 'kb_keyword_search',
    ]
    with pytest.raises(ToolExecutionError, match='kb_ids is required'):
        toolkit._kb_ids()


def test_read_document_delegates_parse_and_read_lifecycle_to_core(monkeypatch):
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': 'kb-one'}}
    gets = []

    monkeypatch.setattr(KBToolkit, '_accessible_kb_ids', staticmethod(lambda: {'kb-one'}))

    def read(path):
        gets.append(path)
        return {'document_id': 'doc-one', 'content': {'text': 'whole document'}}

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', read)

    result = KBToolkit().read_document('kb-one', 'doc-one')

    assert result['content']['text'] == 'whole document'
    assert gets == ['/datasets/kb-one/documents/doc-one:read']


def _kb_tool_names(manager):
    return {item['function']['name'] for item in manager.tools_description}


def test_kb_citations_are_added_by_tool_result_middleware():
    state = {}
    reset_citation_state(state)
    lazyllm.globals['agentic_config'] = {'citation_state': state}

    class FakeKnowledgeSearch(LazyKBToolkit):
        def kb_search(self, query: str):
            """Search knowledge-base fixtures."""
            return {'items': [{
                'uid': 'node-1', 'docid': 'doc-1', 'content': query,
            }]}

    manager = CitationResultMiddleware(ToolManager([FakeKnowledgeSearch()]))
    results = manager([
        {'function': {'name': 'FakeKnowledgeSearch_kb_search', 'arguments': {'query': 'knowledge'}}},
    ])

    assert results[0]['value']['items'][0]['ref'] == '[[1.1]]'
    assert len(state[CITATION_REFS_KEY]) == 1
    assert [source['source_roles'] for source in materialize_source_views(state)] == [
        ['searched'],
    ]


def test_mixed_web_and_kb_sources_share_searched_and_cited_role_semantics():
    state = {}
    reset_citation_state(state)
    lazyllm.globals['agentic_config'] = {'citation_state': state}

    class FakeWebSearch(SearchBase):
        __tool_public_apis__ = ['search']

        def __init__(self):
            super().__init__(source_name='fake', skip_auth=True)

        def search(self, query: str):
            """Search web fixtures."""
            return [{
                'title': 'Web result',
                'url': 'https://example.test/web',
                'snippet': query,
                'source': 'fake',
            }]

    class FakeKnowledgeSearch(LazyKBToolkit):
        def kb_search(self, query: str):
            """Search knowledge-base fixtures."""
            return {'items': [{
                'uid': 'node-1',
                'docid': 'doc-1',
                'kb_id': 'kb-1',
                'content': query,
            }]}

    manager = CitationResultMiddleware(ToolManager([FakeWebSearch(), FakeKnowledgeSearch()]))
    results = manager([
        {'function': {'name': 'FakeWebSearch_search', 'arguments': {'query': 'web evidence'}}},
        {'function': {'name': 'FakeKnowledgeSearch_kb_search', 'arguments': {'query': 'kb evidence'}}},
    ])
    web_item = results[0]['value'][0]
    kb_item = results[1]['value']['items'][0]

    assert [source['source_roles'] for source in materialize_source_views(state)] == [
        ['searched'], ['searched'],
    ]

    rewrite_citations(f'{web_item["ref"]} {kb_item["ref"]}', state)

    sources = materialize_source_views(state)
    assert [source['source_type'] for source in sources] == ['external', 'knowledge_base']
    assert [source['source_roles'] for source in sources] == [
        ['cited', 'searched'], ['cited', 'searched'],
    ]


def test_selected_knowledge_base_exposes_concrete_tools_directly():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': 'selected-kb'}}

    names = _kb_tool_names(ToolManager([KBToolkit()]))

    assert 'KBToolkit_kb_search' in names
    assert 'get_KBToolkit_methods' not in names


@pytest.mark.parametrize('query', [
    '请查询知识库里的发布计划',
    '请查询资料库里的发布计划',
    'search the knowledge base for the release plan',
    'search our KNOWLEDGE-BASES',
])
def test_knowledge_base_words_do_not_activate_toolkit(query):
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    manager = ToolManager([KBToolkit()])

    assert _kb_tool_names(manager) == {'get_KBToolkit_methods'}
    manager.sync_active_groups(query)

    assert _kb_tool_names(manager) == {'get_KBToolkit_methods'}


def test_knowledge_base_gateway_explicitly_activates_toolkit():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    manager = ToolManager([KBToolkit()])

    manager([{'function': {'name': 'get_KBToolkit_methods', 'arguments': {}}}])
    manager.sync_active_groups()

    assert 'KBToolkit_kb_search' in _kb_tool_names(manager)
    assert 'get_KBToolkit_methods' not in _kb_tool_names(manager)


def test_knowledge_base_rule_does_not_match_longer_word_fragment():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    manager = ToolManager([KBToolkit()])

    manager.sync_active_groups('the knowledge baseline changed')

    assert _kb_tool_names(manager) == {'get_KBToolkit_methods'}


def test_kb_search_accepts_json_encoded_kb_ids_at_its_tool_boundary():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    manager = ToolManager([LazyKBToolkit()])
    manager.sync_active_groups('请检索知识库')
    tool = manager._tool_call['KBToolkit_kb_search']

    assert tool._validate_input({
        'query': 'evidence',
        'kb_ids': '["ds_example"]',
    }) == {
        'query': 'evidence',
        'kb_ids': ['ds_example'],
    }


def test_kb_search_does_not_accept_python_literal_kb_ids_string():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    manager = ToolManager([LazyKBToolkit()])
    manager.sync_active_groups('请检索知识库')
    tool = manager._tool_call['KBToolkit_kb_search']

    assert tool.validate_parameters({
        'query': 'evidence',
        'kb_ids': "['ds_example']",
    }) is False


def test_explicit_kb_ids_override_request_selection(monkeypatch):
    calls = []

    def fake_get_core_api(path, params=None):
        calls.append((path, params))
        return {
            'datasets': [
                {'dataset_id': 'explicit-kb'},
                {'dataset_id': 'request-kb'},
            ],
            'next_page_token': '',
        }

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', fake_get_core_api)
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': 'request-kb'}}
    assert KBToolkit()._kb_ids(['explicit-kb']) == ['explicit-kb']
    assert KBToolkit()._kb_ids() == ['request-kb']
    assert len(calls) == 1


def test_request_selected_kb_ids_skip_catalog_validation(monkeypatch):
    def unexpected_get_core_api(path, params=None):
        raise AssertionError('request-selected knowledge bases should not reload the catalog')

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', unexpected_get_core_api)
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': 'request-kb'}}

    assert KBToolkit()._kb_ids() == ['request-kb']


def test_kb_ids_load_all_catalog_pages_and_cache_result(monkeypatch):
    calls = []

    def fake_get_core_api(path, params=None):
        calls.append((path, params))
        if not params.get('page_token'):
            return {
                'datasets': [{'dataset_id': 'kb-first'}],
                'next_page_token': 'page-2',
            }
        return {
            'datasets': [{'dataset_id': 'kb-second'}],
            'next_page_token': '',
        }

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', fake_get_core_api)
    lazyllm.globals['agentic_config'] = {'filters': {}}

    assert KBToolkit()._kb_ids(['kb-second']) == ['kb-second']
    assert KBToolkit()._kb_ids(['kb-first']) == ['kb-first']
    assert len(calls) == 2


def test_kb_ids_reject_unavailable_id(monkeypatch):
    monkeypatch.setattr(
        'lazymind.chat.engine.tools.kb.get_core_api',
        lambda path, params=None: {
            'datasets': [{'dataset_id': 'readable-kb'}],
            'next_page_token': '',
        },
    )
    lazyllm.globals['agentic_config'] = {'filters': {}}

    with pytest.raises(ToolExecutionError, match='requested knowledge bases are unavailable'):
        KBToolkit()._kb_ids(['unreadable-kb'])


def _node(uid, *, parent=None, number=1, kb_id='kb-one', docid='doc-one'):
    return SimpleNamespace(
        uid=uid,
        text=f'text-{uid}',
        metadata={},
        global_metadata={'kb_id': kb_id, 'docid': docid},
        group='block',
        number=number,
        _parent=parent,
    )


def _authorize_fixture_nodes(monkeypatch):
    monkeypatch.setattr(
        'lazymind.chat.engine.tools.infra.kb_ownership.post_core_api',
        lambda path, payload, **kwargs: {'response': {'items': payload['items']}},
    )


@pytest.mark.parametrize('options, expected_group, expected_sort', [
    ({}, 'block', 'score'),
    ({'group': '', 'sort_by': ''}, 'block', 'score'),
    ({'group': '  ', 'sort_by': '\t'}, 'block', 'score'),
    ({'group': 'line', 'sort_by': 'number'}, 'line', 'number'),
    ({'group': ' line ', 'sort_by': ' number '}, 'line', 'number'),
])
def test_keyword_search_uses_same_group_for_index_and_store(monkeypatch, options, expected_group, expected_sort):
    calls = []

    def search(**kwargs):
        calls.append((kwargs['group'], kwargs['sort_by']))
        return []

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', SimpleNamespace(keyword_search=search))
    result = KBToolkit(kb_scope=['kb-one']).kb_keyword_search(
        'Pathfinder', 'doc-one', target_type='docid', **options,
    )

    assert calls == [(expected_group, expected_sort)]
    assert result['group'] == expected_group
    assert result['index'] == f'col_{expected_group}'


def test_keyword_search_rejects_unknown_group():
    with pytest.raises(ValueError, match='group must be'):
        KBToolkit(kb_scope=['kb-one']).kb_keyword_search('Pathfinder', 'doc-one', group='invalid')


def test_parent_node_derives_kb_id_from_target_node(monkeypatch):
    _authorize_fixture_nodes(monkeypatch)
    current = _node('node-one', parent='parent-one')
    parent = _node('parent-one')
    calls = []

    class FakeDocument:
        def get_nodes(self, **kwargs):
            calls.append(kwargs)
            return [current] if kwargs.get('uids') == ['node-one'] else [parent]

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', FakeDocument())

    result = KBToolkit().kb_get_parent_node('node-one')

    assert result['items'][0]['uid'] == 'parent-one'
    assert calls == [
        {'uids': ['node-one']},
        {'uids': ['parent-one'], 'kb_id': 'kb-one'},
    ]


def test_window_nodes_derive_scope_and_position_from_target_node(monkeypatch):
    _authorize_fixture_nodes(monkeypatch)
    seed = _node('node-one', number=3)
    previous = _node('node-zero', number=2)
    following = _node('node-two', number=4)
    calls = []

    class FakeDocument:
        def get_nodes(self, **kwargs):
            calls.append(('get_nodes', kwargs))
            return [seed]

        def get_window_nodes(self, node, span, merge):
            calls.append(('get_window_nodes', node.uid, span, merge))
            return [previous, seed, following]

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', FakeDocument())

    result = KBToolkit().kb_get_window_nodes('node-one', before=1, after=1)

    assert [item['uid'] for item in result['items']] == [
        'node-zero', 'node-one', 'node-two',
    ]
    assert calls == [
        ('get_nodes', {'uids': ['node-one']}),
        ('get_window_nodes', 'node-one', (-1, 1), False),
    ]


@pytest.mark.parametrize('method, kwargs', [
    ('kb_search', {'query': 'evidence', 'kb_ids': ['outside-kb']}),
    ('kb_keyword_search', {'keyword': 'evidence', 'target': 'doc', 'kb_ids': ['outside-kb']}),
    ('list_knowledge_base_documents', {'knowledge_base_ids': ['inherited-kb', 'outside-kb']}),
    ('aggregate_knowledge_base_documents', {'knowledge_base_ids': ['outside-kb']}),
])
def test_scoped_kb_rejects_explicit_ids_outside_inheritance(monkeypatch, method, kwargs):
    def forbidden(*args, **kwargs):
        raise AssertionError('out-of-scope KB must be rejected before retrieval or API calls')

    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': ['outside-kb']}}
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', forbidden)
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.post_core_api', forbidden)
    monkeypatch.setattr('lazymind.chat.engine.tools.kb._ensure_kb_search_runtime', forbidden)
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.resolve_index', lambda group: group)
    with pytest.raises(ToolExecutionError, match='inherited knowledge-base scope'):
        getattr(KBToolkit(kb_scope=['inherited-kb']), method)(**kwargs)


def test_scoped_kb_discovery_and_default_filters_stay_inherited(monkeypatch):
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.is_model_role_available', lambda role: True)
    calls = []
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': ['outside-kb']}}

    def get_dataset(path, params=None):
        calls.append(path)
        assert path == '/datasets/inherited-kb'
        return {'dataset_id': 'inherited-kb', 'display_name': 'Research', 'tags': ['papers']}

    def post_documents(path, payload):
        calls.append((path, payload))
        return {'response': {'documents': []}}

    monkeypatch.setattr('lazymind.chat.engine.tools.kb.get_core_api', get_dataset)
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.post_core_api', post_documents)
    monkeypatch.setattr('lazymind.chat.engine.tools.kb._ensure_kb_search_runtime', lambda **kwargs: ([], None, None))
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.search_kb', lambda payload, **kwargs: payload)
    toolkit = KBToolkit(kb_scope=['inherited-kb'])
    assert toolkit.list_knowledge_bases(keyword='search', tags=['papers'])['datasets'][0]['dataset_id'] == 'inherited-kb'
    assert toolkit.list_knowledge_bases(tags=['missing'])['datasets'] == []
    toolkit.aggregate_knowledge_base_documents()
    assert calls[-1][1]['dataset_ids'] == ['inherited-kb']
    toolkit.list_knowledge_base_documents([])
    assert calls[-1][1]['dataset_ids'] == ['inherited-kb']
    result = toolkit.kb_search('evidence', filters={'kb_id': ['outside-kb']})
    assert result['filters']['kb_id'] == ['inherited-kb']


@pytest.mark.parametrize('method', ['kb_get_parent_node', 'kb_get_window_nodes'])
@pytest.mark.parametrize('kb_id', ['outside-kb', None])
def test_scoped_kb_node_navigation_rejects_outside_or_unknown_scope(monkeypatch, method, kb_id):
    document = SimpleNamespace(get_nodes=lambda **kwargs: [_node('outside-node', kb_id=kb_id)])
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', document)
    with pytest.raises(ToolExecutionError, match='inherited knowledge-base scope'):
        getattr(KBToolkit(kb_scope=['kb-one']), method)('outside-node')


@pytest.mark.parametrize('outside', [False, True])
def test_scoped_kb_checks_parent_and_window_results(monkeypatch, outside):
    _authorize_fixture_nodes(monkeypatch)
    seed = _node('seed', parent='parent')
    related = _node('parent', kb_id='outside-kb' if outside else 'kb-one')
    document = SimpleNamespace(
        get_nodes=lambda **kwargs: [seed] if kwargs['uids'] == ['seed'] else [related],
        get_window_nodes=lambda *args, **kwargs: [seed, related],
    )
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', document)
    toolkit = KBToolkit(kb_scope=['kb-one'])
    for method in (toolkit.kb_get_parent_node, toolkit.kb_get_window_nodes):
        if outside:
            with pytest.raises(ToolExecutionError, match='inherited knowledge-base scope'):
                method('seed')
        else:
            assert all(item['kb_id'] == 'kb-one' for item in method('seed')['items'])


def test_lazy_kb_keeps_bound_scope_when_runtime_loads(monkeypatch):
    from lazymind.chat import runtime_loader

    monkeypatch.setattr(runtime_loader, 'ensure_rag_runtime', lambda: SimpleNamespace(KBToolkit=KBToolkit))
    with pytest.raises(ToolExecutionError, match='inherited knowledge-base scope'):
        LazyKBToolkit(kb_scope=['inherited-kb']).aggregate_knowledge_base_documents(['outside-kb'])


@pytest.mark.parametrize('value', ['[1]', '{"id":"x"}', '"ds_x"', 'null', "['ds_x']"])
def test_kb_adapter_keeps_invalid_types_for_schema_rejection(value):
    from lazymind.chat.engine.tools.lazy_kb import _adapt_kb_search_input
    original = {'query': 'query', 'kb_ids': value}
    assert _adapt_kb_search_input(original) is original


def test_lazy_kb_actual_tool_call_forwards_decoded_ids(monkeypatch):
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {}}
    calls = []

    def search(*args):
        calls.append(args[-1])
        return {'items': []}
    monkeypatch.setattr(LazyKBToolkit, '_toolkit', lambda self: SimpleNamespace(kb_search=search))
    manager = ToolManager([LazyKBToolkit()])
    manager.sync_active_groups('请检索知识库')
    result = manager([{'function': {'name': 'KBToolkit_kb_search', 'arguments': {
        'query': 'evidence', 'kb_ids': '["ds_example"]',
    }}}])
    assert result[0]['ok'] is True
    assert calls == [['ds_example']]


def test_deleted_node_is_not_expanded_or_serialized(monkeypatch):
    monkeypatch.setattr(
        'lazymind.chat.engine.tools.infra.kb_ownership.post_core_api',
        lambda *args, **kwargs: {'response': {'items': []}},
    )
    calls = []

    def get_nodes(**kwargs):
        calls.append(kwargs)
        return [_node('deleted', parent='parent')]
    monkeypatch.setattr('lazymind.chat.engine.tools.kb.DOCUMENT', SimpleNamespace(get_nodes=get_nodes))
    result = KBToolkit().kb_get_parent_node('deleted')
    assert result['items'] == []
    assert result['current_node'] is None
    assert calls == [{'uids': ['deleted']}]


def test_pinned_legacy_kb_keeps_original_names_without_mutating_normal_registry():
    init_session()
    lazyllm_locals['_lazyllm_agent'] = {'workspace': {}}
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': 'kb-one'}}
    legacy = LazyKBToolkit(legacy_management=True)
    names = _kb_tool_names(ToolManager([legacy]))
    assert {'KBToolkit_list_knowledge_bases', 'KBToolkit_list_knowledge_base_documents',
            'KBToolkit_aggregate_knowledge_base_documents'} <= names
    assert len(names) == 8
    normal = _kb_tool_names(ToolManager([LazyKBToolkit()]))
    assert len(normal) == 5
    assert 'KBToolkit_list_knowledge_bases' not in normal


def test_kb_search_forwards_request_models_to_document_service(monkeypatch):
    from lazymind.chat.engine.tools import kb

    init_session()
    monkeypatch.setattr(kb, 'is_model_role_available', lambda role: True)
    config = {'embed_main': {'source': 'openai', 'model': 'request-embedding'}}
    lazyllm.globals['agentic_config'] = {
        'filters': {'kb_id': ['selected-kb']}, 'user_id': 'user', 'llm_config': config,
    }
    captured = {}
    monkeypatch.setattr(kb, '_ensure_kb_search_runtime', lambda **kwargs: ([], None, None))

    def search(payload, **kwargs):
        captured.update(payload)
        return []

    monkeypatch.setattr(kb, 'search_kb', search)
    KBToolkit().kb_search('paper evidence')
    assert captured['llm_config'] == config


def test_injected_models_override_parent_config_and_clear_on_next_request(monkeypatch, tmp_path):
    from lazymind.chat.engine.tools import kb
    from lazymind.model_config import inject_model_config, is_model_role_available

    runtime = tmp_path / 'models.yaml'
    runtime.write_text('embed_main: {source: dynamic, type: embed}\n')
    monkeypatch.setenv('LAZYMIND_MODEL_CONFIG_PATH', str(runtime))
    lazyllm.init_session()
    lazyllm.globals['agentic_config'] = {
        'filters': {'kb_id': ['selected-kb']}, 'user_id': 'user',
        'llm_config': {'embed_main': {'source': 'openai', 'model': 'stale-parent'}},
    }
    monkeypatch.setattr(kb, '_ensure_kb_search_runtime', lambda **kwargs: ([], None, None))
    captured = []
    monkeypatch.setattr(kb, 'search_kb', lambda payload, **kwargs: captured.append(payload) or [])
    config = {'embed_main': {'source': 'openai', 'model': 'fresh', 'api_key': 'request-key'}}
    try:
        inject_model_config(config)
        config['embed_main']['model'] = 'mutated-after-injection'
        KBToolkit().kb_search('paper evidence')
        assert captured[-1]['llm_config']['embed_main']['model'] == 'fresh'
        assert captured[-1]['llm_config']['embed_main']['api_key'] == 'request-key'
        inject_model_config({})
        with pytest.raises(ToolExecutionError, match='文本向量模型'):
            KBToolkit().kb_search('second request')
        assert lazyllm.globals['lazymind_request_model_config'] == {}
        assert len(captured) == 1
        assert not is_model_role_available('embed_main')
    finally:
        lazyllm.globals.clear()


def test_kb_search_missing_embedding_is_actionable_before_runtime(monkeypatch, tmp_path):
    from lazymind.chat.engine.tools import kb
    from lazymind.model_config import inject_model_config

    runtime = tmp_path / 'models.yaml'
    runtime.write_text('embed_main: {source: dynamic, type: embed}\n')
    monkeypatch.setenv('LAZYMIND_MODEL_CONFIG_PATH', str(runtime))
    init_session()
    inject_model_config({'embed_main': {'model': 'without-provider'}})
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': ['selected-kb']}}
    monkeypatch.setattr(kb, '_ensure_kb_search_runtime', lambda **kwargs: pytest.fail('loaded runtime'))
    with pytest.raises(ToolExecutionError, match='文本向量模型'):
        KBToolkit().kb_search('paper evidence')


def test_kb_search_preserves_explicit_text_only_request(monkeypatch):
    from lazymind.chat.engine.tools import kb
    init_session()
    lazyllm.globals['agentic_config'] = {'filters': {'kb_id': ['selected-kb']}}
    monkeypatch.setattr(kb, 'is_model_role_available', lambda role: True)
    calls = {}
    monkeypatch.setattr(kb, '_ensure_kb_search_runtime',
                        lambda **kwargs: calls.update(kwargs) or ([], None, None))
    monkeypatch.setattr(kb, 'search_kb', lambda payload, **kwargs: calls.update(kwargs) or [])
    KBToolkit().kb_search('text', image_topk=0)
    assert calls['include_images'] is False
    assert calls['image_topk'] == 0
