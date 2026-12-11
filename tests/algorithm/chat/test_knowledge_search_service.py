import gzip
import importlib
import json
from pathlib import Path
from unittest.mock import Mock

import lazyllm
import pytest
import httpx
from fastapi import FastAPI
from fastapi.testclient import TestClient

from lazymind.chat.api import knowledge_search_routes as routes
from lazymind.chat.api.knowledge_search_routes import router
from lazymind.chat.engine.tools import kb
from lazymind.chat.request_scope import request_configuration_scope
from lazymind.chat.service import knowledge_search_service as svc
from lazymind.router.api import proxy_routes


@pytest.fixture(autouse=True)
def configured_embedding(monkeypatch):
    monkeypatch.setattr(svc, 'is_model_role_available', lambda role: True)


def test_missing_embedding_fails_before_loading_vector_runtime(monkeypatch):
    monkeypatch.setattr(svc, 'is_model_role_available', lambda role: False)
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: pytest.fail('loaded vector runtime'))
    with pytest.raises(svc.KnowledgeSearchError) as exc:
        svc.search('user', 'query', ['kb'], 3)
    assert exc.value.code == 'CAPABILITY_REQUIRED'
    assert '默认向量模型' in str(exc.value)


class Node:
    def __init__(self, **kwargs):
        self.__dict__.update(kwargs)


def create_search_app():
    app = FastAPI()
    app.include_router(router)
    return app


@pytest.fixture
def static_embedding(monkeypatch, tmp_path):
    path = tmp_path / 'models.yaml'
    path.write_text('embed_main:\n  source: openai\n  type: embed\n  name: static-embed\n', encoding='utf-8')
    monkeypatch.setenv('LAZYMIND_MODEL_CONFIG_PATH', str(path))
    return path


@pytest.fixture
def dynamic_embedding(monkeypatch, tmp_path):
    path = tmp_path / 'models.yaml'
    path.write_text('embed_main:\n  source: dynamic\n  type: embed\n', encoding='utf-8')
    monkeypatch.setenv('LAZYMIND_MODEL_CONFIG_PATH', str(path))


def test_search_calls_search_kb_without_chat_agent(monkeypatch, dynamic_embedding):
    calls = {}

    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: (['retriever'], None, 'image'))

    def fake_search_kb(payload, **kwargs):
        calls['payload'] = payload
        calls['kwargs'] = kwargs
        calls['models'] = lazyllm.globals['config']['dynamic_model_configs']
        return [
            Node(
                uid='chunk-1',
                text='hello',
                relevance_score=0.42,
                global_metadata={'kb_id': 'kb_backend_901', 'docid': 'lazy_doc_1', 'file_name': 'doc.txt'},
            )
        ]

    monkeypatch.setattr(svc, 'search_kb', fake_search_kb)

    model_config = {
        'llm': {'source': 'openai', 'model': 'llm'},
        'embed_main': {'source': 'openai', 'model': 'embed'},
    }
    hits = svc.search('user-1', ' query ', ['kb_backend_901'], 3, llm_config=model_config)

    assert calls['models']['llm']['chat']['model'] == 'llm'
    assert calls['models']['embed_main']['embed']['model'] == 'embed'
    assert calls['payload']['user_id'] == 'user-1'
    assert calls['payload']['filters']['kb_id'] == ['kb_backend_901']
    assert calls['payload']['query'] == 'query'
    assert calls['payload']['llm_config'] == model_config
    assert calls['kwargs']['k_max'] == 3
    assert calls['kwargs']['image_topk'] == 0
    assert hits == [
        svc.KnowledgeSearchHit(
            kb_id='kb_backend_901',
            doc_id='lazy_doc_1',
            chunk_id='chunk-1',
            text='hello',
            score=0.42,
            title='doc.txt',
            source_url='',
        )
    ]


def test_search_normalizes_topk_and_empty_hits(monkeypatch, static_embedding):
    captured = {}
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: ([], None, None))

    def fake_search_kb(payload, **kwargs):
        captured['k_max'] = kwargs['k_max']
        return []

    monkeypatch.setattr(svc, 'search_kb', fake_search_kb)

    assert svc.search('user-1', 'q', ['kb'], 0) == []
    assert captured['k_max'] == 10
    svc.search('user-1', 'q', ['kb'], 500)
    assert captured['k_max'] == 50


def test_search_filters_image_only_and_unsafe_fields(monkeypatch, static_embedding):
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: ([], None, None))
    monkeypatch.setattr(
        svc,
        'search_kb',
        lambda payload, **kwargs: {
            'items': [
                {
                    'kb_id': 'kb',
                    'docid': 'lazy-image',
                    'uid': 'img',
                    'group': 'image',
                    'text': '/var/lib/lazymind/uploads/a.png',
                    'local_path': '/var/lib/lazymind/uploads/a.png',
                },
                {
                    'kb_id': 'kb',
                    'docid': 'lazy-doc',
                    'uid': 'chunk',
                    'text': 'text',
                    'score': 7,
                    'file_name': 'doc.txt',
                    'source_url': 'file:///tmp/doc.txt',
                    'metadata': {'local_path': '/tmp/doc.txt'},
                    'global_metadata': {'secret': 'x'},
                },
            ]
        },
    )

    hits = svc.search('user-1', 'q', ['kb'], 10)

    assert len(hits) == 1
    assert hits[0].doc_id == 'lazy-doc'
    assert hits[0].source_url == ''


@pytest.mark.parametrize('group', ['block', 'line'])
def test_prebuilt_markdown_provenance_preserves_search_hit(group, monkeypatch, tmp_path):
    monkeypatch.setenv('LAZYMIND_UPLOAD_ROOT', str(tmp_path))
    monkeypatch.setenv('LAZYMIND_FILE_URL_SIGN_SECRET', 'fixture-signing-key')
    fixture = Path(__file__).resolve().parents[3] / 'backend/core/knowledge_market/testdata/local_prebuilt_demo'
    manifest = json.loads((fixture / 'releases/v1/manifest.json').read_text(encoding='utf-8'))
    doc = next(item for item in manifest['documents'] if item['id'] == 'reading-room')
    with gzip.open(fixture / doc['object_path'], 'rt', encoding='utf-8') as stream:
        row = next(item for item in map(json.loads, stream) if item['group'] == group and '蓝羽书签' in item['text'])
    node = Node(uid=row['id'], group=group, text=row['text'], metadata=row['metadata'],
                global_metadata={'kb_id': 'kb', 'docid': 'room'})

    serialized = svc._serialize_kb_result([node])
    result = serialized['items'][0]
    assert result['text'] == row['text']
    assert result['metadata']['source_path'] == 'reading-room.md'
    assert 'image_markdown' not in result and 'local_path' not in result
    assert 'image_url' not in result['metadata'] and 'local_path' not in result['metadata']
    hits = svc._hits_from_serialized(serialized, ['kb'], 10)
    assert [(hit.doc_id, hit.text) for hit in hits] == [('room', row['text'].strip())]


@pytest.mark.parametrize(('group', 'metadata', 'asset'), [
    ('image', {'source_path': 'scan-without-extension'}, 'scan-without-extension'),
    ('block', {'source_path': 'ocr/legacy.JPEG'}, 'ocr/legacy.JPEG'),
    ('block', {'source_path': 'ocr/legacy.png', 'normalized_source_path': 'normalized/scan.jpg'},
     'normalized/scan.jpg'),
])
def test_search_serialization_preserves_existing_image_preview(group, metadata, asset, monkeypatch, tmp_path):
    monkeypatch.setenv('LAZYMIND_UPLOAD_ROOT', str(tmp_path))
    monkeypatch.setenv('LAZYMIND_FILE_URL_SIGN_SECRET', 'fixture-signing-key')
    node = Node(uid='image-node', group=group, text='image', metadata=metadata,
                global_metadata={'kb_id': 'kb', 'docid': 'image-doc', 'file_name': 'scan'})

    serialized = svc._serialize_kb_result([node])
    result = serialized['items'][0]
    assert result['text'].startswith(f'/static-files/{asset}?')
    assert result['image_markdown'] == f'![scan]({result["text"]})'
    assert result['local_path'] == asset
    assert svc._hits_from_serialized(serialized, ['kb'], 10) == []


def test_search_validation_and_backend_error(monkeypatch):
    with pytest.raises(svc.KnowledgeSearchError) as invalid:
        svc.search('user-1', '', ['kb'], 10)
    assert invalid.value.code == 'INVALID_ARGUMENT'

    with pytest.raises(svc.KnowledgeSearchError) as missing_user:
        svc.search('', 'q', ['kb'], 10)
    assert missing_user.value.code == 'INVALID_ARGUMENT'

    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: (_ for _ in ()).throw(RuntimeError('down')))
    with pytest.raises(svc.KnowledgeSearchError) as unavailable:
        svc.search('user-1', 'q', ['kb'], 10)
    assert unavailable.value.code == 'BACKEND_UNAVAILABLE'
    assert isinstance(unavailable.value.cause, RuntimeError)


def test_search_isolates_embedding_config_after_backend_failure(monkeypatch, static_embedding):
    observed = []

    def runtime():
        config = lazyllm.globals['config']
        model = config.get('dynamic_model_configs', {}).get('embed_main', {}).get('embed', {}).get('model')
        observed.append((model, dict(lazyllm.locals.curr_key)))
        if model:
            lazyllm.locals.curr_key['embed_main'] = 'embedding-key'
            raise RuntimeError('backend failure with private provider details')
        return [], None, None

    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', runtime)
    monkeypatch.setattr(svc, 'search_kb', lambda *_args, **_kwargs: [])
    model_config = {'embed_main': {'source': 'openai', 'model': 'request-embed', 'api_key': 'embedding-key'}}

    with request_configuration_scope() as caller_sid:
        lazyllm.locals.curr_key['caller'] = 'caller-key'
        with pytest.raises(svc.KnowledgeSearchError) as unavailable:
            svc.search('user-a', 'q', ['kb'], 10, llm_config=model_config)
        assert unavailable.value.code == 'BACKEND_UNAVAILABLE'
        assert str(unavailable.value) == 'knowledge search backend unavailable'
        assert svc.search('user-b', 'q', ['kb'], 10) == []
        assert lazyllm.globals._sid == lazyllm.locals._sid == caller_sid
        assert lazyllm.locals.curr_key == {'caller': 'caller-key'}
        assert 'dynamic_model_configs' not in lazyllm.globals['config']

    assert observed == [('request-embed', {}), (None, {})]


def test_search_does_not_share_default_user_context(monkeypatch, static_embedding):
    seen_users = []
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: ([], None, None))

    def fake_search_kb(payload, **kwargs):
        seen_users.append(payload['user_id'])
        return []

    monkeypatch.setattr(svc, 'search_kb', fake_search_kb)

    svc.search('user-a', 'q', ['kb'], 10)
    svc.search('user-b', 'q', ['kb'], 10)

    assert seen_users == ['user-a', 'user-b']


def test_search_rejects_missing_dynamic_embedding_before_building_retrievers(monkeypatch, dynamic_embedding):
    from lazymind.model_config import is_model_role_available
    monkeypatch.setattr(svc, 'is_model_role_available', is_model_role_available)
    build_runtime = Mock(return_value=([], None, None))
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', build_runtime)
    monkeypatch.setattr(svc, 'search_kb', lambda *_args, **_kwargs: [])

    with pytest.raises(svc.KnowledgeSearchError) as unavailable:
        svc.search('user-1', 'q', ['kb'], 10, llm_config={'llm': {'source': 'openai', 'model': 'chat-only'}})

    assert unavailable.value.code == 'CAPABILITY_REQUIRED'
    assert unavailable.value.cause is None
    build_runtime.assert_not_called()


def test_text_only_service_does_not_construct_image_retriever(monkeypatch, static_embedding):
    with static_embedding.open('a', encoding='utf-8') as config:
        config.write('embed_image:\n  source: openai\n  type: cross_modal_embed\n  name: static-image-embed\n')

    def retriever(_doc, *, group_name, **_kwargs):
        if group_name == 'image':
            raise RuntimeError('remote image group is unavailable')
        return object()

    monkeypatch.setattr(kb, '_kb_retrievers', None)
    monkeypatch.setattr(kb, '_kb_image_retriever', None)
    monkeypatch.setattr(kb, 'Retriever', retriever)
    monkeypatch.setattr(svc, 'search_kb', lambda *_args, **_kwargs: [])

    assert svc.search('user-1', 'q', ['kb'], 10) == []


def test_internal_route_returns_structured_hits(monkeypatch):
    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'secret-token')
    app = create_search_app()

    def fake_search(user_id, query, kb_ids, top_k, llm_config):
        assert user_id == 'user-1'
        assert query == 'q'
        assert kb_ids == ['kb']
        assert top_k == 2
        assert llm_config == {'embed_main': {'source': 'openai', 'model': 'embed'}}
        return [svc.KnowledgeSearchHit(kb_id='kb', doc_id='lazy', chunk_id='chunk', text='text', score=1.5)]

    monkeypatch.setattr(svc, 'search', fake_search)
    client = TestClient(app)

    resp = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'secret-token'},
        json={
            'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2,
            'llm_config': {'embed_main': {'source': 'openai', 'model': 'embed'}},
        },
    )

    assert resp.status_code == 200
    assert resp.json()['hits'][0]['doc_id'] == 'lazy'


@pytest.mark.parametrize(('code', 'status'), [
    ('BACKEND_UNAVAILABLE', 503),
    ('INVALID_ARGUMENT', 400),
    ('CAPABILITY_REQUIRED', 422),
])
def test_internal_route_maps_service_errors(monkeypatch, code, status):
    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'secret-token')
    app = create_search_app()
    monkeypatch.setattr(
        svc,
        'search',
        lambda **kwargs: (_ for _ in ()).throw(svc.KnowledgeSearchError(code, 'request unavailable')),
    )
    client = TestClient(app)

    resp = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'secret-token'},
        json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2},
    )

    assert resp.status_code == status
    assert resp.json()['detail'] == {'code': code, 'message': 'request unavailable'}


def test_internal_route_requires_service_token(monkeypatch):
    app = create_search_app()
    client = TestClient(app)

    monkeypatch.setattr(routes, 'expected_internal_token', lambda: '')
    payload = {'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2}
    resp = client.post('/internal/knowledge:search', json=payload)
    assert resp.status_code == 503

    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'secret-token')
    resp = client.post('/internal/knowledge:search', json=payload)
    assert resp.status_code == 401

    resp = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'wrong-token'},
        json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2},
    )
    assert resp.status_code == 401
    assert 'wrong-token' not in resp.text
    assert 'secret-token' not in resp.text

    resp = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'secret-token'},
        json={'query': 'q', 'kb_ids': ['kb'], 'top_k': 2},
    )
    assert resp.status_code == 422


def test_internal_route_offloads_sync_search(monkeypatch):
    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'secret-token')
    calls = {}

    def fake_search(**kwargs):
        raise AssertionError('service.search should be invoked through asyncio.to_thread')

    async def fake_to_thread(func, *args, **kwargs):
        calls['func'] = func
        calls['kwargs'] = kwargs
        return [svc.KnowledgeSearchHit(kb_id='kb', doc_id='lazy', chunk_id='chunk', text='text', score=1.5)]

    monkeypatch.setattr(svc, 'search', fake_search)
    monkeypatch.setattr(routes.asyncio, 'to_thread', fake_to_thread)
    client = TestClient(create_search_app())

    resp = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'secret-token'},
        json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2},
    )

    assert resp.status_code == 200
    assert calls['func'] is fake_search
    assert calls['kwargs'] == {
        'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2, 'llm_config': {},
    }


def test_search_kb_forwards_model_config_to_algorithm_document_calls(monkeypatch):
    search_module = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')
    calls = []

    monkeypatch.setattr(search_module, 'get_vocab_manager', lambda user_id: lambda query: query)
    monkeypatch.setattr(
        search_module,
        'parallel',
        lambda *retrievers: lambda query, **kwargs: [retriever(query, **kwargs) for retriever in retrievers],
    )
    monkeypatch.setattr(
        search_module,
        '_search_text',
        lambda expanded, retrieve_fn, reranker, rerank_topk, k_max: retrieve_fn(expanded),
    )

    def retriever(query, **kwargs):
        calls.append(('text', kwargs))
        return []

    def image_retriever(query, **kwargs):
        calls.append(('image', kwargs))
        return []

    config = {'embed_main': {'source': 'openai', 'model': 'embed'}}
    search_module.search_kb(
        {'query': 'q', 'user_id': 'user', 'filters': {'kb_id': ['kb']}, 'llm_config': config},
        retrievers=[retriever], reranker=None, image_retriever=image_retriever,
    )

    assert calls[0][1]['llm_config'] == config
    assert calls[1][1]['llm_config'] == config


@pytest.mark.parametrize('image_topk', [0, -1])
def test_search_kb_skips_image_retrieval_for_nonpositive_topk(monkeypatch, image_topk):
    search_module = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')
    node = Node(text='text evidence')
    monkeypatch.setattr(search_module, 'get_vocab_manager', lambda _user_id: lambda query: query)
    monkeypatch.setattr(search_module, '_search_text', lambda *_args: [node])
    monkeypatch.setattr(search_module, 'filter_active_nodes', lambda nodes, **_kwargs: nodes)
    image_retriever = Mock(return_value=[])

    result = search_module.search_kb(
        {'query': 'q', 'user_id': 'user'}, retrievers=[], reranker=None,
        image_retriever=image_retriever, image_topk=image_topk,
    )

    assert result == [node]
    image_retriever.assert_not_called()


def test_algorithm_document_call_injects_and_strips_model_config(monkeypatch):
    build_document = importlib.import_module('lazymind.parsing.service.build_document')
    model_config = importlib.import_module('lazymind.model_config')
    calls = {}

    monkeypatch.setattr(model_config, 'inject_model_config', lambda config: calls.setdefault('injected', config))

    def backend(*args, **kwargs):
        calls['backend_args'] = args
        calls['backend_kwargs'] = kwargs
        return 'ok'

    config = {'embed_main': {'source': 'openai', 'model': 'embed'}}
    result = build_document._quiet_trace({'general_algo': backend})(
        'general_algo', 'query', llm_config=config, filters={'kb_id': ['kb']},
    )

    assert result == 'ok'
    assert calls['injected'] == config
    assert calls['backend_args'] == ('query',)
    assert calls['backend_kwargs'] == {'filters': {'kb_id': ['kb']}}


def test_router_internal_proxy_requires_and_replaces_service_token(monkeypatch):
    app = FastAPI()
    app.include_router(proxy_routes.router)
    captured = {}

    class Instance:
        url = 'http://child.test'
        host = 'child-host'

    async def fake_select_instance(caller_algo_id):
        return 'algo-1', Instance()

    class FakeAsyncClient:
        def __init__(self, **kwargs):
            captured['client_kwargs'] = kwargs

        async def __aenter__(self):
            return self

        async def __aexit__(self, exc_type, exc, tb):
            return False

        async def request(self, method, url, headers, content):
            captured['method'] = method
            captured['url'] = url
            captured['headers'] = dict(headers)
            captured['content'] = content
            return httpx.Response(200, json={'hits': []})

    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'server-token')
    monkeypatch.setattr(proxy_routes, 'expected_internal_token', lambda: 'server-token')
    monkeypatch.setattr(proxy_routes, '_select_instance', fake_select_instance)
    monkeypatch.setattr(proxy_routes.httpx, 'AsyncClient', FakeAsyncClient)
    client = TestClient(app)

    missing = client.post('/internal/knowledge:search', json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb']})
    assert missing.status_code == 401

    wrong = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'wrong-token'},
        json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb']},
    )
    assert wrong.status_code == 401
    assert 'wrong-token' not in wrong.text
    assert 'server-token' not in wrong.text

    ok = client.post(
        '/internal/knowledge:search',
        headers={routes.INTERNAL_TOKEN_HEADER: 'server-token'},
        json={'user_id': 'user-1', 'query': 'q', 'kb_ids': ['kb']},
    )
    assert ok.status_code == 200
    assert captured['headers'][routes.INTERNAL_TOKEN_HEADER] == 'server-token'
    assert captured['url'] == 'http://child.test/internal/knowledge:search'
    assert captured['client_kwargs']['timeout'] == 30.0


def test_internal_route_reports_missing_embedding_as_dependency_error(monkeypatch):
    monkeypatch.setattr(routes, 'expected_internal_token', lambda: 'secret-token')
    monkeypatch.setattr(svc, 'is_model_role_available', lambda role: False)
    monkeypatch.setattr(svc, '_ensure_kb_search_runtime', lambda: pytest.fail('loaded vector runtime'))
    response = TestClient(create_search_app()).post(
        '/internal/knowledge:search', headers={routes.INTERNAL_TOKEN_HEADER: 'secret-token'},
        json={'user_id': 'user', 'query': 'q', 'kb_ids': ['kb'], 'top_k': 2},
    )
    assert response.status_code == 422
    assert response.json()['detail']['code'] == 'CAPABILITY_REQUIRED'
    assert '默认向量模型' in response.json()['detail']['message']
