"""Regression tests for shared-budget comparisons through the actual search function."""
import importlib
from unittest.mock import Mock

import pytest
from lazyllm.tools.rag import DocNode

from lazymind.chat.engine.tools import kb

search = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')


def node(uid, doc, value):
    item = DocNode(uid=uid, text=value, global_metadata={'kb_id': 'library', 'docid': doc})
    item.similarity_score = 1.0
    return item


def test_comparison_shares_result_budget_without_loss_of_source(monkeypatch):
    x = node('same', 'x', 'repeated')
    y = node('same', 'y', 'repeated')
    extra = node('next', 'x', 'explanation')
    hidden = node('private', 'hidden', 'secret')
    mapping = {'first': [[hidden, x, extra]], 'second': [[y, x]]}
    retrieve = Mock(side_effect=lambda q, **kwargs: mapping[q])
    monkeypatch.setattr(search, 'parallel', lambda *args: retrieve)
    monkeypatch.setattr(search, 'get_vocab_manager', lambda user: lambda q: q)
    authorize = Mock(side_effect=lambda ns, **kwargs: [n for n in ns if n is not hidden])
    monkeypatch.setattr(search, 'filter_active_nodes', authorize)
    images = Mock(return_value=[])
    expand = Mock(side_effect=lambda ns: ns)
    monkeypatch.setattr(search, '_ctx_expand', expand)
    filters = {'kb_id': ['library'], 'file_type': 'pdf'}
    args = {'query': 'compare', 'comparison_queries': ['first', 'second'], 'filters': filters, 'user_id': 'owner'}
    hits = search.search_kb(args, retrievers=[], reranker=None, image_retriever=images, k_max=2)
    assert hits == [x, y]
    assert [call.args[0] for call in retrieve.call_args_list] == ['first', 'second']
    assert all(call.kwargs['filters'] == filters for call in retrieve.call_args_list)
    assert all(call.kwargs == {'user_id': 'owner', 'require_current_index': True}
               for call in authorize.call_args_list)
    assert images.call_count == 1
    assert expand.call_count == 1


def test_duplicate_blocks_and_empty_routes_do_not_take_an_extra_slot():
    a, b, c = node('a', 'x', 'a'), node('b', 'x', 'b'), node('c', 'y', 'c')
    assert search._comparison_hits([[a, b], [], [a, c]], 4) == [a, c, b]


@pytest.mark.parametrize('value', ['bad', ['A'], ['A', ' A '], ['a', ''], [1, 2], ['a'] * 5])
def test_malformed_comparison_does_not_trigger_retrieval(value):
    with pytest.raises(kb.ToolExecutionError, match='comparison_queries'):
        kb.KBToolkit().kb_search('compare', comparison_queries=value)


def test_long_first_result_does_not_take_the_other_papers_slot():
    a, b = node('a', 'x', 'long ' * 5000), node('b', 'y', 'short')
    assert search._comparison_hits([[a], [b]], 2) == [a, b]


@pytest.mark.parametrize('length,k', [(50, 2), (9000, 10)])
def test_shared_first_match_does_not_crowd_out_another_paper(monkeypatch, length, k):
    common = node('shared', 'x', 'a' * length)
    other_a, other_b = node('more', 'x', 'a'), node('more', 'y', 'b')
    outside = DocNode(uid='out', text='readable elsewhere', global_metadata={'kb_id': 'elsewhere', 'docid': 'z'})
    mapping = {'first': [[outside, common, other_a]], 'second': [[common, other_b]]}
    monkeypatch.setattr(search, 'parallel', lambda *args: lambda q, **kwargs: mapping[q])
    monkeypatch.setattr(search, 'get_vocab_manager', lambda user: lambda q: q)
    # All nodes readable by this user. Scope still matters.
    monkeypatch.setattr(search, 'filter_active_nodes', lambda ns, **kwargs: ns)
    monkeypatch.setattr(search, '_ctx_expand', lambda ns: ns + [outside])
    def rerank(ns, query, topk):
        assert outside not in ns
        return search._pass_through_rerank(ns)
    result = search.search_kb({'query':'compare', 'user_id':'owner', 'filters':{'kb_id':['library']},
                               'comparison_queries':['first', 'second']}, retrievers=[],
                              reranker=rerank, image_retriever=lambda *args, **kwargs: [outside], k_max=k)
    assert result[:2] == [common, other_b]
    assert outside not in result
