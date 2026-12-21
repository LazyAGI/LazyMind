import importlib
from concurrent.futures import ThreadPoolExecutor
from threading import Barrier
from types import SimpleNamespace
from unittest.mock import Mock

import lazyllm
import pytest

from lazymind.chat.engine.tools import kb
from lazymind.chat.request_scope import request_configuration_scope
from lazymind.model_config import inject_model_config


@pytest.fixture
def runtime(monkeypatch, tmp_path):
    config = tmp_path / 'models.yaml'
    config.write_text('reranker:\n  source: dynamic\n  type: rerank\n')
    monkeypatch.setenv('LAZYMIND_MODEL_CONFIG_PATH', str(config))
    monkeypatch.setattr(kb, '_kb_retrievers', None)
    monkeypatch.setattr(kb, '_kb_image_retriever', None)
    monkeypatch.setattr(kb, 'Retriever', Mock(side_effect=lambda *a, **kw: object()))
    monkeypatch.setattr(kb, 'AutoModel', Mock(side_effect=lambda **kw: SimpleNamespace(
        model_name=lazyllm.globals['config']['dynamic_model_configs']['reranker']['embed']['model'],
    )))
    monkeypatch.setattr(kb, 'Reranker', Mock(side_effect=lambda *a, model: model))
    lazyllm.init_session()
    yield config
    lazyllm.globals.clear()


def configure(model):
    lazyllm.globals.clear()
    lazyllm.init_session()
    inject_model_config({'reranker': {'source': 'openai', 'model': model, 'api_key': 'test'}} if model else {})


def test_reranker_follows_each_request_while_retrievers_are_reused(runtime):
    models = [None, 'model-a', 'model-b', None, 'model-c']
    retrievers = []
    for model in models:
        configure(model)
        text, reranker, image = kb._ensure_kb_search_runtime()
        retrievers.append((text, image))
        assert (reranker.model_name if reranker else None) == model
    assert all(text is retrievers[0][0] and image is retrievers[0][1] for text, image in retrievers)
    assert kb.Reranker.call_count == sum(model is not None for model in models)


def test_concurrent_requests_do_not_share_reranker_selection(runtime):
    configure(None)
    kb._ensure_kb_search_runtime()
    barrier = Barrier(3)

    def request(model):
        try:
            configure(model)
            barrier.wait(timeout=5)
            reranker = kb._ensure_kb_search_runtime()[1]
            return reranker.model_name if reranker else None
        finally:
            lazyllm.globals.clear()

    with ThreadPoolExecutor(max_workers=3) as pool:
        assert list(pool.map(request, [None, 'model-a', 'model-b'])) == [None, 'model-a', 'model-b']


def test_undeclared_reranker_role_is_optional(runtime):
    runtime.write_text('llm:\n  source: dynamic\n  type: llm\n')
    configure(None)
    assert kb._ensure_kb_search_runtime()[1] is None
    kb.AutoModel.assert_not_called()


def test_static_reranker_does_not_require_request_config(runtime, monkeypatch):
    runtime.write_text('reranker:\n  source: openai\n  type: rerank\n  name: static-model\n')
    model = object()
    monkeypatch.setattr(kb, 'AutoModel', Mock(return_value=model))
    configure(None)
    assert kb._ensure_kb_search_runtime()[1] is model


def test_image_retriever_is_only_available_in_configured_requests(runtime):
    runtime.write_text('embed_image:\n  source: dynamic\n  type: cross_modal_embed\n', encoding='utf-8')
    model_config = {'embed_image': {'source': 'openai', 'model': 'image-embedding'}}

    with request_configuration_scope():
        text, _, image = kb._ensure_kb_search_runtime()
        assert image is None
        assert [call.kwargs['group_name'] for call in kb.Retriever.call_args_list] == ['line', 'block']
    with request_configuration_scope(model_config=model_config):
        configured_text, _, configured_image = kb._ensure_kb_search_runtime()
        assert configured_text is text
        assert configured_image is not None
        assert kb.Retriever.call_args.kwargs['group_name'] == 'image'
    with request_configuration_scope():
        assert kb._ensure_kb_search_runtime()[2] is None
    with request_configuration_scope(model_config=model_config):
        assert kb._ensure_kb_search_runtime()[2] is configured_image
        assert kb.Retriever.call_count == 3


def test_kb_toolkit_respects_explicit_zero_image_topk(runtime, monkeypatch):
    runtime.write_text(
        'embed_main: {source: openai, type: embed, name: static-text}\n'
        'embed_image:\n  source: openai\n  type: cross_modal_embed\n  name: static-image\n', encoding='utf-8',
    )
    search = Mock(return_value=[])
    monkeypatch.setattr(kb, 'search_kb', search)

    with request_configuration_scope():
        lazyllm.globals['agentic_config'] = {'user_id': 'user', 'filters': {'kb_id': ['kb']}}
        kb.KBToolkit().kb_search('evidence', image_topk=0)

    assert search.call_args.kwargs['image_topk'] == 0
    assert search.call_args.kwargs['image_retriever'] is None
    assert [call.kwargs['group_name'] for call in kb.Retriever.call_args_list] == ['line', 'block']


def test_search_returns_evidence_without_reranking(monkeypatch):
    search = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')
    monkeypatch.setattr(search, '_ctx_expand', lambda nodes: nodes)
    nodes = [SimpleNamespace(text='retrieved evidence', score=0.8, relevance_score=None)]
    retrieve = Mock(return_value=nodes)
    assert search._search_text('query', retrieve, None, 20, 10) == nodes
    assert nodes[0].relevance_score == 0.8


def test_text_runtime_does_not_require_image_embedding(runtime):
    configure(None)
    _, _, image = kb._ensure_kb_search_runtime()
    assert image is None
    assert kb.Retriever.call_count == len(kb._KB_RETRIEVER_CONFIGS)


def test_text_only_search_skips_image_backend(monkeypatch):
    search = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')
    monkeypatch.setattr(search, 'get_vocab_manager', lambda _: lambda query: query)
    monkeypatch.setattr(search, '_search_text', lambda *args: [])
    image = Mock(side_effect=AssertionError('unexpected image request'))
    assert search.search_kb({'query': 'q', 'user_id': 'user'}, retrievers=[], reranker=None,
                            image_retriever=image, image_topk=0) == []
