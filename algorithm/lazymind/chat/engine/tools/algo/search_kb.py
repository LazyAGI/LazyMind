from typing import Any, Callable, List, Optional

from lazyllm import Document, parallel
from lazyllm.tools.rag import Reranker, Retriever

from lazymind.chat.engine.tools.algo.kb_adaptive_topk import AdaptiveKComponent
from lazymind.chat.engine.tools.algo.kb_context_expansion import ContextExpansionComponent
from lazymind.chat.engine.tools.infra import get_vocab_manager
from lazymind.config import config as _cfg
from lazymind.chat.engine.tools.infra.kb_ownership import block_identity, document_identity, filter_active_nodes


def _adaptive_get_token_len(n: Any) -> int:
    txt = getattr(n, 'text', '') or ''
    return max(1, len(txt) // 4)


def _pass_through_rerank(nodes):
    for node in nodes or []:
        if getattr(node, 'relevance_score', None) is None:
            node.relevance_score = getattr(node, 'score', None) or getattr(node, 'similarity_score', None) or 0.0
    return nodes


DOCUMENT = Document(url=f'{_cfg["agentic_kb_url"]}/_call', name=_cfg['algo_id'])

_adaptive_k = AdaptiveKComponent(
    bias=2, gap_tau=0.2, get_token_len=_adaptive_get_token_len, max_tokens=2048,
)
_ctx_expand = ContextExpansionComponent(
    document=DOCUMENT, token_budget=1500, score_decay=0.97, max_seeds=1,
)


def _direct_hits(
    expanded: str,
    retrieve_fn: Callable[[str], Any],
    reranker: Optional[Reranker],
    rerank_topk: int,
    k_max: int,
    *, comparison=False,
) -> List[Any]:
    nodes = retrieve_fn(expanded)
    ranked = reranker(nodes, query=expanded, topk=rerank_topk) if reranker else _pass_through_rerank(nodes)
    # Cross-query deduplication must precede the shared token limit. An
    # oversized block returned on both routes could otherwise hide all others.
    if comparison:
        return list(ranked or [])[:k_max]
    return _adaptive_k(ranked or [], k_max=k_max)


def _search_text(expanded, retrieve_fn, reranker, rerank_topk, k_max):
    return _ctx_expand(_direct_hits(expanded, retrieve_fn, reranker, rerank_topk, k_max))


def _comparison_hits(routes, k_max):
    """Round-robin across intents. Scores from different reranker calls are not comparable."""
    selected, seen = [], set()
    remaining = 2048
    active = [iter(route) for route in routes]
    while active:
        next_round = []
        for route in active:
            for node in route:
                identity = block_identity(node)
                if identity in seen:
                    continue
                seen.add(identity)
                # Serialization caps each returned passage at 1,500 characters.
                cost = min(_adaptive_get_token_len(node), 1500 // 4)
                if cost > remaining:
                    continue
                selected.append(node)
                remaining -= cost
                if len(selected) >= k_max:
                    return selected
                next_round.append(route)
                break
        active = next_round
    return selected


def _fuse_retriever_results(results):
    """Reciprocal rank fusion by source block, with one vote per route.

    A line retriever can return the same parent block several times. Text
    equality, conversely, cannot establish identity across documents or KBs.
    """
    scores = {}
    blocks = {}
    for route in results:
        seen = set()
        for node in sorted(route or [], key=lambda n: n.similarity_score or 0.0, reverse=True):
            key = block_identity(node)
            if key in seen:
                continue
            seen.add(key)
            blocks.setdefault(key, node)
            scores[key] = scores.get(key, 0.0) + 1.0 / (60 + len(seen))

    for key, node in blocks.items():
        node.score = scores[key]
    return sorted(blocks.values(), key=lambda n: n.score, reverse=True)


def search_kb(
    payload: dict,
    *,
    retrievers: List[Retriever],
    reranker: Optional[Reranker],
    image_retriever: Optional[Retriever],
    retriever_topk: int = 20,
    rerank_topk: int = 20,
    k_max: int = 10,
    image_topk: int = 3,
):
    query = payload['query']
    expand_query = get_vocab_manager(payload['user_id'])

    filters = payload.get('filters') or {}
    requested = filters.get('kb_id')
    scope = {requested} if isinstance(requested, str) else set(requested or ())

    def authorized(nodes):
        # ACLs can allow more libraries than the scope of this search.
        if requested is not None:
            nodes = [node for node in nodes if document_identity(node)[0] in scope]
        return filter_active_nodes(nodes, user_id=payload['user_id'], require_current_index=True)

    def _kb_retrieve(expanded: str):
        retrieval_kwargs = {'filters': filters, 'topk': retriever_topk}
        if payload.get('llm_config'):
            retrieval_kwargs['llm_config'] = payload['llm_config']
        results = parallel(*retrievers)(
            expanded, **retrieval_kwargs
        )
        return authorized(_fuse_retriever_results(results))[:50]

    targets = payload.get('comparison_queries')
    if targets:
        # Keep model configuration and the caller's exact scope on every route.
        routes = [_direct_hits(expand_query(target), _kb_retrieve, reranker, rerank_topk, k_max, comparison=True)
                  for target in targets]
        direct = _comparison_hits(routes, k_max)
        # Expand once under the ordinary neighbor budget, preserving interleaved
        # direct hits even if context expansion sorts seeds by relevance.
        expanded = _ctx_expand(direct)
        text_nodes = direct + expanded[len(direct):]
    else:
        text_nodes = _search_text(expand_query(query), _kb_retrieve, reranker, rerank_topk, k_max)
    text_nodes = authorized(text_nodes)

    if image_topk <= 0 or image_retriever is None:
        return text_nodes

    image_kwargs = {'filters': payload.get('filters') or {}, 'topk': image_topk}
    if payload.get('llm_config'):
        image_kwargs['llm_config'] = payload['llm_config']
    image_nodes = authorized(list(image_retriever(query, **image_kwargs) or []))
    return list(text_nodes or []) + image_nodes[:image_topk]
