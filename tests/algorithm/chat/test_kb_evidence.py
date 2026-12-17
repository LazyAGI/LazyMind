"""Offline provenance regression tests. Pass an OpenSearch hits JSON on stdin with --replay."""
import importlib
import json
import sys
import unittest
from collections import defaultdict
from types import SimpleNamespace
from unittest.mock import patch

from lazyllm.tools.rag import DocNode
from lazyllm.tools.rag.rank_fusion.reciprocal_rank_fusion import RRFFusion

from lazymind.chat.engine.tools.algo.kb_context_expansion import ContextExpansionComponent
from lazymind.chat.engine.tools.algo.search_kb import _fuse_retriever_results


def node(uid, doc, text='same', kb='kb'):
    return DocNode(uid=uid, text=text, global_metadata={'kb_id': kb, 'docid': doc})


class EvidenceTest(unittest.TestCase):
    def test_equal_text_different_origins(self):
        a, b, c = node('1', 'a'), node('1', 'b'), node('1', 'a', kb='other')
        result = _fuse_retriever_results([[a, b], [c]])
        self.assertEqual([id(n) for n in result], [id(a), id(c), id(b)])

    def test_line_hits_vote_once_for_parent(self):
        a, b = node('1', 'a', 'first'), node('2', 'a', 'second')
        result = _fuse_retriever_results([[a, a, a, b], [], [node('2', 'a', 'second')]])
        self.assertEqual([n.uid for n in result], ['2', '1'])
        self.assertAlmostEqual(result[0].score, 1 / 62 + 1 / 61)
        self.assertAlmostEqual(result[1].score, 1 / 61)

    def test_stale_results_cannot_fill_the_candidate_limit(self):
        search = importlib.import_module('lazymind.chat.engine.tools.algo.search_kb')
        stale = [node(str(i), 'stale', str(i)) for i in range(50)]
        current = node('1', 'current', '1')
        allowed = {'response': {'items': [{'knowledge_id': 'kb', 'document_id': 'current'}]}}
        with (
            patch.object(search, 'parallel', return_value=lambda *a, **kw: [stale + [current]]),
            patch.object(search, 'get_vocab_manager', return_value=lambda query: query),
            patch.object(search, '_ctx_expand', side_effect=lambda nodes: nodes),
            patch('lazymind.chat.engine.tools.infra.kb_ownership.post_core_api', return_value=allowed) as core,
        ):
            results = search.search_kb({'query': 'test', 'user_id': 'user'},
                                       retrievers=[], reranker=None, image_retriever=None)
        self.assertEqual(results, [current])
        self.assertEqual(core.call_count, 2)
        self.assertTrue(all(call.args[1]['require_current_index'] for call in core.call_args_list))

    def test_window_scopes_identity_and_deduplicates_before_charging(self):
        seed, other = node('a', '1'), node('b', '2')
        valid = node('b', '1')
        duplicate, foreign = node('b', '1'), node('d', '1', kb='foreign')
        last = node('z', '1')
        document = SimpleNamespace(get_window_nodes=lambda *a, **kw: [valid, duplicate, foreign, last])
        result = ContextExpansionComponent(document, token_budget=2, max_seeds=1)([seed, other])
        self.assertEqual([id(n) for n in result], [id(seed), id(other), id(valid), id(last)])

    def test_table_and_text_share_one_budget(self):
        table, paragraph = node('a', '1'), node('b', '2')
        table.metadata['type'] = 'table'
        oversized = node('c', '1', 'x' * 100)
        fitting = node('d', '1', 'abcd')
        extra = node('e', '2', 'abcd')
        document = SimpleNamespace(get_window_nodes=lambda seed, **kw: [oversized, fitting]
                                   if seed is table else [extra])
        result = ContextExpansionComponent(document, token_budget=1)([table, paragraph])
        self.assertEqual([n.uid for n in result], ['a', 'b', 'd'])

    def test_neighbor_does_not_displace_second_direct_hit(self):
        first, second, neighbor = node('a', '1'), node('b', '2'), node('c', '1')
        first.relevance_score, second.relevance_score = 0.9, 0.75
        document = SimpleNamespace(get_window_nodes=lambda *a, **kw: [neighbor])
        result = ContextExpansionComponent(document, max_seeds=1)([second, first])
        self.assertEqual([n.uid for n in result], ['a', 'b', 'c'])
        self.assertLessEqual(neighbor.relevance_score, second.relevance_score)


def replay(hits):
    # Controlled stress test: for every identical text with multiple source docs,
    # take two real chunks. Each in turn represents the only still-active document.
    groups = defaultdict(dict)
    for hit in hits:
        row = hit['_source']
        md = row['global_meta']
        text = row['content']
        if isinstance(text, str) and text.strip():
            groups[text][md['docid']] = node(row['uid'], md['docid'], text, md.get('kb_id'))
    baseline = RRFFusion(top_k=50)
    totals = {'pairs': 0, 'legacy_sources': 0, 'new_sources': 0}
    for group in groups.values():
        if len(group) < 2:
            continue
        left, right = [group[key] for key in sorted(group)[:2]]
        totals['pairs'] += 1
        routes = ([left], [right])
        for key, fuse in [('legacy_sources', baseline), ('new_sources', _fuse_retriever_results)]:
            totals[key] += len({n.global_metadata['docid'] for n in fuse(routes)})
    print(json.dumps(totals))


if __name__ == '__main__':
    if '--replay' in sys.argv:
        replay(json.load(sys.stdin)['hits']['hits'])
    else:
        unittest.main()
