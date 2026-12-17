import re
from math import isfinite
from mimetypes import guess_type
from typing import Any, Dict, List, Literal, Optional

from urllib.parse import quote

import lazyllm
from lazyllm import AutoModel, LOG
from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.rag import Reranker, Retriever

from lazymind.chat.engine.tools.infra import (
    get_core_api,
    post_core_api,
    resolve_index,
)
from lazymind.chat.engine.tools._utils import (
    iter_lookup_ids,
    parse_json_dict,
    truncate_text,
)
from lazymind.chat.engine.tools.algo import DOCUMENT, search_kb
from lazymind.chat.engine.tools.infra.kb_ownership import filter_active_nodes
from lazymind.chat.engine.tools.temporary_files import kb_tmp_search  # noqa: F401
from lazymind.chat.service.utils import (
    basename_from_path,
    local_path_from_static_file_url,
    static_file_url_from_any,
)
from lazymind.config import EMBED_IMAGE, EMBED_MAIN, config as _cfg
from lazymind.model_config import is_model_role_available

_MAX_TEXT_LEN = 1200
_MAX_SHARED_TEXT_LEN = 1500
_MAX_RESULT_ITEMS = 50
_DEFAULT_RETRIEVER_TOPK = 20
_DEFAULT_RERANK_TOPK = 20
_DEFAULT_K_MAX = 10
_DEFAULT_IMAGE_TOPK = 3
_ACCESSIBLE_KB_IDS_CACHE_KEY = '_accessible_kb_ids'
_RERANKER_MODULE = 'ModuleReranker'
_RERANKER_MODEL = 'reranker'
_KB_RETRIEVER_CONFIGS = [
    {'group_name': 'line', 'embed_keys': [EMBED_MAIN], 'target': 'block'},
    {'group_name': 'block', 'embed_keys': [EMBED_MAIN]},
]
_KB_IMAGE_RETRIEVER_CONFIG = {
    'group_name': 'image',
    'embed_keys': [EMBED_IMAGE],
}
_kb_retrievers = None
_kb_image_retriever = None


def _build_reranker() -> Optional[Reranker]:
    return (
        Reranker(_RERANKER_MODULE, model=AutoModel(model=_RERANKER_MODEL))
        if is_model_role_available(_RERANKER_MODEL)
        else None
    )


def _ensure_kb_search_runtime(*, include_images: bool = True) -> tuple[
    List[Retriever], Optional[Reranker], Optional[Retriever],
]:
    global _kb_retrievers, _kb_image_retriever
    if _kb_retrievers is None:
        _kb_retrievers = [Retriever(DOCUMENT, **cfg) for cfg in _KB_RETRIEVER_CONFIGS]
    image_retriever = None
    if include_images and is_model_role_available(EMBED_IMAGE):
        if _kb_image_retriever is None:
            _kb_image_retriever = Retriever(DOCUMENT, **_KB_IMAGE_RETRIEVER_CONFIG)
        image_retriever = _kb_image_retriever
    # Model availability belongs to the current request, not the first search.
    return _kb_retrievers, _build_reranker(), image_retriever


def _pdf_page(group: Any, text: Any, meta: Any, global_meta: Any) -> Optional[int]:
    """Return the physical page of a native PDF table header, not continuation rows."""
    if group != 'block' or not isinstance(text, str) or not text.strip():
        return None
    if not isinstance(meta, dict) or not isinstance(global_meta, dict):
        return None
    if (global_meta.get('core_original_content_type') != 'application/pdf'
            or global_meta.get('core_parse_content_type') != 'application/pdf'
            or global_meta.get('core_convert_required') is not False):
        return None
    # MinerU and PaddleOCR emit zero-based PageRefs and section_path. A
    # paragraph may inherit the first page of a cross-page merge even after
    # re-splitting, so neither its page nor its synthetic lines are sufficient.
    page = meta.get('page')
    if (meta.get('type') != 'table' or not isinstance(meta.get('section_path'), list)
            or type(page) is not int or not 0 <= page <= 100000):
        return None
    # Captions may be detached from figures, and table captions are copied
    # onto later chunks. Only the original header has the Markdown divider.
    if not re.search(r'^\|[^\n]*\|\n\|(?: *--- *\|)+ *$', text, re.MULTILINE):
        return None
    bbox = meta.get('bbox')
    if (not isinstance(bbox, list) or len(bbox) != 4
            or not all(type(x) is int or (type(x) is float and isfinite(x)) for x in bbox)
            or bbox[0] >= bbox[2] or bbox[1] >= bbox[3]):
        return None
    lines = meta.get('lines')
    if not isinstance(lines, list) or len(lines) != 1 or not isinstance(lines[0], dict):
        return None
    line = lines[0]
    if (line.get('type') != 'table' or type(line.get('page')) is not int or line['page'] != page
            or line.get('bbox') != bbox or not isinstance(line.get('content'), str)
            or text not in line['content']):
        return None
    return page + 1


def _serialize_doc_node_like(
    node: Any, *, text_pool: Optional[List[tuple[Dict[str, Any], str]]] = None,
) -> Dict[str, Any]:
    metadata = getattr(node, 'metadata', {}) or {}
    if not isinstance(metadata, dict):
        metadata = {}
    global_md = getattr(node, 'global_metadata', {}) or {}
    if not isinstance(global_md, dict):
        global_md = {}
    compact_metadata = {
        k: metadata[k]
        for k in (
            'type',
            'node_type',
            'index',
            'file_name',
            'source',
            'source_path',
            'normalized_source_path',
            'store_num',
            'lazyllm_store_num',
            'page',
            'bbox',
            'images',
        )
        if k in metadata
    }
    group = getattr(node, 'group', None) or getattr(node, '_group', None)
    text = getattr(node, 'text', '') or ''
    raw_text = text.strip() if isinstance(text, str) else ''
    local_path = raw_text
    if raw_text.startswith('/static-files/'):
        resolved = local_path_from_static_file_url(raw_text)
        if resolved:
            local_path = resolved
    is_image = group == 'image' or (
        local_path.startswith('/var/lib/lazymind/uploads/')
        and local_path.lower().endswith(('.jpg', '.jpeg', '.png', '.gif', '.webp', '.bmp'))
    )
    image_markdown = None
    # Prefer durable normalized JPEG over volatile OCR cache (.image_cache).
    normalized_path = metadata.get('normalized_source_path')
    render_path = normalized_path.strip() if isinstance(normalized_path, str) else ''
    if not render_path:
        # Text chunks also carry source_path as document provenance.
        source_path = metadata.get('source_path')
        if isinstance(source_path, str):
            source_path = source_path.strip()
            source_type, _ = guess_type(source_path)
            if is_image or (source_type or '').startswith('image/'):
                render_path = source_path
    if render_path:
        signed = static_file_url_from_any(render_path)
        text = signed
        compact_metadata = dict(compact_metadata)
        compact_metadata['image_url'] = signed
        compact_metadata['local_path'] = render_path
        doc_file_name = global_md.get('file_name') or compact_metadata.get('file_name')
        file_label = doc_file_name or basename_from_path(signed)
        image_markdown = f'![{file_label}]({signed})'
    elif is_image and local_path:
        signed = static_file_url_from_any(local_path)
        if signed:
            text = signed
            compact_metadata = dict(compact_metadata)
            compact_metadata['image_url'] = signed
            compact_metadata['local_path'] = local_path
            file_label = (
                compact_metadata.get('file_name')
                or global_md.get('file_name')
                or basename_from_path(signed)
            )
            image_markdown = f'![{file_label}]({signed})'
    else:
        local_path = ''

    doc_file_name = (
        global_md.get('file_name') or compact_metadata.get('file_name')
        if group == 'image'
        else compact_metadata.get('file_name') or global_md.get('file_name')
    )
    serialized = {
        'uid': getattr(node, 'uid', None) or getattr(node, '_uid', None),
        'number': getattr(node, 'number', metadata.get('index')),
        'group': group,
        'parent': getattr(node, '_parent', None),
        'score': getattr(node, 'relevance_score', None),
        'text': truncate_text(text, _MAX_TEXT_LEN),
        'docid': global_md.get('docid'),
        'kb_id': global_md.get('kb_id'),
        'file_name': doc_file_name,
        'metadata': compact_metadata,
        'global_metadata': global_md,
    }
    if image_markdown:
        serialized['image_markdown'] = image_markdown
        serialized['local_path'] = render_path or local_path
    elif not is_image:
        page = _pdf_page(group, text, metadata, global_md)
        if page is not None:
            serialized['pdf_page'] = page
        if text_pool is not None and isinstance(text, str):
            text_pool.append((serialized, text))
    return serialized


def _store_dict_to_result(d: Dict[str, Any]) -> Dict[str, Any]:
    meta = d.get('meta', {})
    if isinstance(meta, str):
        meta = parse_json_dict(meta)
    global_meta = d.get('global_meta', {})
    if isinstance(global_meta, str):
        global_meta = parse_json_dict(global_meta)
    result = {
        'uid': d.get('uid'),
        'number': d.get('number'),
        'group': d.get('group'),
        'parent': d.get('parent'),
        'score': d.get('score'),
        'text': truncate_text(d.get('content', '') or '', _MAX_TEXT_LEN),
        'docid': d.get('doc_id') or global_meta.get('docid'),
        'kb_id': d.get('kb_id') or global_meta.get('kb_id'),
        'file_name': global_meta.get('file_name'),
        'metadata': meta,
        'global_metadata': global_meta,
        'highlights': d.get('highlights', []),
    }
    page = _pdf_page(d.get('group'), d.get('content'), meta, global_meta)
    if page is not None:
        result['pdf_page'] = page
    return result


def _share_text_budget(pool: List[tuple[Dict[str, Any], str]]) -> None:
    # Keep every existing prefix. Direct hits precede expanded neighbors, so
    # distribute unused characters in this order, excluding truncation markers.
    spare = sum(max(0, _MAX_TEXT_LEN - len(text)) for _, text in pool)
    for item, text in pool:
        if not spare:
            break
        if len(text) > _MAX_TEXT_LEN:
            limit = min(len(text), _MAX_SHARED_TEXT_LEN, _MAX_TEXT_LEN + spare)
            item['text'] = truncate_text(text, limit)
            spare -= limit - _MAX_TEXT_LEN


def _serialize_kb_result(result: Any, *, share_text_budget: bool = False) -> Any:
    if isinstance(result, (str, int, float, bool)) or result is None:
        return result
    if isinstance(result, dict):
        result = dict(result)
        if isinstance(result.get('items'), list):
            serialized = _serialize_kb_result(result['items'], share_text_budget=share_text_budget)
            if isinstance(serialized, dict):
                result['items'] = serialized.get('items', result['items'])
                result.setdefault('total', serialized.get('total'))
        return result
    if isinstance(result, tuple):
        result = list(result)
    if isinstance(result, list):
        serialized_items = []
        text_pool = [] if share_text_budget else None
        for item in result[:_MAX_RESULT_ITEMS]:
            if isinstance(item, (str, int, float, bool)) or item is None:
                serialized_items.append(item)
                continue
            if isinstance(item, dict):
                serialized_items.append(item)
                continue
            if getattr(item, 'uid', None) is not None or getattr(item, 'text', None) is not None:
                serialized_items.append(_serialize_doc_node_like(item, text_pool=text_pool))
                continue
            serialized_items.append(truncate_text(item, 400))
        if text_pool:
            _share_text_budget(text_pool)
        return {
            'total': len(result),
            'items': serialized_items,
        }
    return truncate_text(result, 400)


def _string_list(value: Any) -> List[str]:
    if value is None:
        return []
    if isinstance(value, str):
        return [item.strip() for item in value.split(',') if item.strip()]
    if isinstance(value, (list, tuple, set)):
        return [str(item).strip() for item in value if str(item).strip()]
    return [str(value).strip()] if str(value).strip() else []


def _bounded_page_size(value: int, default: int = 20) -> int:
    try:
        page_size = int(value)
    except (TypeError, ValueError):
        page_size = default
    if page_size <= 0:
        return default
    return min(page_size, 100)


class KBToolkit:
    """Knowledge-base discovery, inspection, search, and navigation tools.

    “资料库” is the user-facing alias of “知识库”; treat both as a knowledge
    base. Use this Toolkit when the user selects or @mentions a knowledge base, or
    explicitly asks to discover, inspect, or search knowledge bases. If only the
    gateway is visible and you decide this Toolkit is relevant, activate the
    gateway before calling its methods. Do not activate it for unrelated requests.

    Use knowledge.list to discover a knowledge base and knowledge.document.list
    or knowledge.document.aggregate to inspect metadata. Use kb_search for open-ended semantic questions,
    kb_keyword_search for an exact phrase in a known document, and the parent
    or window tools only to expand context around an existing search hit.
    Search methods require either explicit kb_ids or a knowledge-base selection
    in the current request. Retrieved evidence carries citation markers that
    must be preserved verbatim in the final answer.
    """

    __public_apis__ = [
        'read_document', 'kb_search',
        'kb_get_parent_node', 'kb_get_window_nodes', 'kb_keyword_search',
    ]

    def __init__(self, kb_scope: Optional[List[str]] = None):
        self._kb_scope = tuple(_string_list(kb_scope)) if kb_scope is not None else None

    def _check_node_scope(self, nodes: list) -> None:
        if self._kb_scope is not None:
            for node in nodes:
                metadata = getattr(node, 'global_metadata', {}) or {}
                if metadata.get('kb_id') not in self._kb_scope:
                    raise ToolExecutionError('Node is outside the inherited knowledge-base scope.')
        nodes[:] = filter_active_nodes(nodes)

    def __lazy_source__(self) -> bool:
        """Stay lazy only while the request has no explicit knowledge-base scope."""
        agentic_config = lazyllm.globals.get('agentic_config') or {}
        return not bool((agentic_config.get('filters') or {}).get('kb_id'))

    def list_knowledge_bases(
        self,
        keyword: str = '',
        tags: Optional[List[str]] = None,
        page_size: int = 20,
    ) -> Dict[str, Any]:
        """List knowledge bases the current user can read."""
        if self._kb_scope is not None:
            datasets = [get_core_api(f'/datasets/{quote(kb_id, safe="")}') for kb_id in self._kb_scope]
            tag_values = set(_string_list(tags))
            datasets = [item for item in datasets
                        if (not keyword or keyword.lower() in str(item.get('display_name') or '').lower())
                        and tag_values.issubset(item.get('tags') or [])]
            return {'datasets': datasets[:_bounded_page_size(page_size)], 'total_size': len(datasets)}
        params: Dict[str, Any] = {'page_size': _bounded_page_size(page_size)}
        if keyword:
            params['keyword'] = keyword
        tag_values = _string_list(tags)
        if tag_values:
            params['tags'] = ','.join(tag_values)
        return get_core_api('/datasets', params=params)

    def list_knowledge_base_documents(
        self,
        knowledge_base_ids: List[str],
        keyword: str = '',
        page_size: int = 20,
    ) -> Dict[str, Any]:
        """List readable documents in the selected knowledge bases."""
        payload: Dict[str, Any] = {
            'dataset_ids': (
                self._kb_ids(knowledge_base_ids) if self._kb_scope is not None else _string_list(knowledge_base_ids)
            ),
            'page_size': _bounded_page_size(page_size),
        }
        if keyword:
            payload['keyword'] = keyword
        return post_core_api('/documents:listByDatasets', payload)['response']

    def aggregate_knowledge_base_documents(
        self,
        knowledge_base_ids: Optional[List[str]] = None,
        file_types: Optional[List[str]] = None,
        document_stages: Optional[List[str]] = None,
        data_source_types: Optional[List[str]] = None,
        creators: Optional[List[str]] = None,
        tags: Optional[List[str]] = None,
        group_by: Optional[List[str]] = None,
    ) -> Dict[str, Any]:
        """Aggregate readable document counts, optionally grouped by metadata fields."""
        payload = {
            'dataset_ids': (
                self._kb_ids(knowledge_base_ids) if self._kb_scope is not None else _string_list(knowledge_base_ids)
            ),
            'file_types': _string_list(file_types),
            'document_stages': _string_list(document_stages),
            'data_source_types': _string_list(data_source_types),
            'creators': _string_list(creators),
            'tags': _string_list(tags),
            'group_by': _string_list(group_by),
        }
        return post_core_api('/system-query/documents:aggregate', payload)

    def read_document(self, knowledge_base_id: str, document_id: str, evidence_query: str = '') -> Dict[str, Any]:
        """Read a knowledge-base document through Core's authorized content service.

        This works independently of semantic retrieval and is therefore suitable
        for stored or parsed knowledge bases. Core may return cached parsed text
        when materialization is available.
        """
        kb_id = str(knowledge_base_id or '').strip()
        doc_id = str(document_id or '').strip()
        if not kb_id or not doc_id:
            raise ToolExecutionError('knowledge_base_id and document_id are required')
        if kb_id not in self._kb_ids([kb_id]):
            raise ToolExecutionError('Knowledge base is unavailable.')
        # Core owns the full read lifecycle: it starts or joins the document's
        # single parse task, waits for readable root text, and reports the
        # terminal parse error. The chat layer only performs one authorized read.
        from .infra.paper_evidence import focused_read
        path = f'/datasets/{quote(kb_id, safe="")}/documents/{quote(doc_id, safe="")}'
        return focused_read(get_core_api, path, kb_id, doc_id, evidence_query)

    @staticmethod
    def _accessible_kb_ids() -> set[str]:
        """Return the complete readable KB id set, cached for this agent run."""
        config = lazyllm.globals.get('agentic_config') or {}
        cached = config.get(_ACCESSIBLE_KB_IDS_CACHE_KEY)
        if isinstance(cached, (list, tuple, set)):
            return {str(item).strip() for item in cached if str(item).strip()}

        accessible: set[str] = set()
        page_token = ''
        seen_page_tokens: set[str] = set()
        while True:
            params: Dict[str, Any] = {'page_size': 100}
            if page_token:
                params['page_token'] = page_token
            response = get_core_api('/datasets', params=params)
            for item in response.get('datasets') or []:
                if not isinstance(item, dict):
                    continue
                dataset_id = str(item.get('dataset_id') or '').strip()
                if dataset_id:
                    accessible.add(dataset_id)

            next_page_token = str(response.get('next_page_token') or '').strip()
            if not next_page_token:
                break
            if next_page_token in seen_page_tokens:
                raise RuntimeError('knowledge-base catalog returned a repeated page token')
            seen_page_tokens.add(next_page_token)
            page_token = next_page_token

        config[_ACCESSIBLE_KB_IDS_CACHE_KEY] = sorted(accessible)
        lazyllm.globals['agentic_config'] = config
        return accessible

    def _kb_ids(self, explicit: Optional[List[str]] = None) -> List[str]:
        config = lazyllm.globals.get('agentic_config') or {}
        selected = explicit if explicit else (
            list(self._kb_scope) if self._kb_scope is not None else (config.get('filters') or {}).get('kb_id')
        )
        ids = [str(item).strip() for item in iter_lookup_ids(selected, field_name='kb_ids') if item]
        if self._kb_scope is not None and any(kb_id not in self._kb_scope for kb_id in ids):
            raise ToolExecutionError('Knowledge base is outside the inherited knowledge-base scope.')
        if not ids:
            raise ToolExecutionError(
                'kb_ids is required when no knowledge base is selected in the request'
            )
        if explicit:
            accessible = KBToolkit._accessible_kb_ids()
            if any(kb_id not in accessible for kb_id in ids):
                raise ToolExecutionError(
                    'One or more requested knowledge bases are unavailable.'
                )
        return ids

    def kb_search(
        self,
        query: str,
        retriever_topk: Optional[int] = None,
        rerank_topk: Optional[int] = None,
        k_max: Optional[int] = None,
        image_topk: Optional[int] = None,
        filters: Optional[Dict[str, Any]] = None,
        kb_ids: Optional[List[str]] = None,
        comparison_queries: Optional[List[str]] = None,
    ) -> Any:
        """Search the knowledge base and return text and image retrieval results.

        Use this semantic search method for open-ended knowledge-base questions.
        Search with the user's core question, and treat the returned text and
        image retrieval results as the primary evidence before answering.
        If evidence is insufficient and the sources use another language,
        retry the same intent once in the source language. Preserve names,
        acronyms, metrics, and experimental conditions. Do not add a guessed
        answer to the query. Report missing evidence explicitly.

        When present, pdf_page locates the table header in the PDF viewer
        (one-based). Do not assume every row is on that page. Cite it as
        given for the table. Never infer a page from metadata.page,
        which may be an inherited layout index. If pdf_page is absent,
        cite the source and table or figure label, or verify the original.

        For a comparison, set comparison_queries to one self-contained question
        per paper or experimental condition, including the metric in each. Verify
        each claim against its own results. A mention alone is not a measurement.
        Search unrelated topics separately.

        Args:
            query: The user's main question.
            comparison_queries: Optional list of 2–4 distinct comparison targets.
                Replaces the single text query. They share the same result budget.
            retriever_topk: Candidate count used by each retriever route before
                fusion. Defaults to 20.
            rerank_topk: Number of nodes the reranker keeps before adaptive-k
                trimming. Defaults to 20.
            k_max: Hard upper bound on the adaptive-k stage. Defaults to 10.
            image_topk: Top-k for the image retrieval branch. Defaults to 3; 0 disables it.
            filters: Metadata filters for retrieval, e.g.
                {'file_name': 'report.pdf'}.
            kb_ids: Knowledge-base IDs. Overrides the knowledge bases selected
                in the current request.
        """
        if comparison_queries is not None:
            if (not isinstance(comparison_queries, list) or not 2 <= len(comparison_queries) <= 4
                    or not all(isinstance(q, str) and q.strip() for q in comparison_queries)
                    or len({q.strip() for q in comparison_queries}) != len(comparison_queries)):
                raise ToolExecutionError('comparison_queries requires 2–4 distinct, non-empty questions.')
            comparison_queries = [q.strip() for q in comparison_queries]
        agentic_config = lazyllm.globals['agentic_config']
        selected_ids = self._kb_ids(kb_ids)
        if not is_model_role_available(EMBED_MAIN):
            raise ToolExecutionError('知识库检索需要可用的文本向量模型，请在设置中的默认模型配置补全服务来源后重试。')
        image_topk = _DEFAULT_IMAGE_TOPK if image_topk is None else image_topk
        retrievers, reranker, image_retriever = _ensure_kb_search_runtime(include_images=image_topk > 0)
        effective_filters = dict(filters or agentic_config.get('filters') or {})
        effective_filters['kb_id'] = selected_ids
        payload = {
            'query': query.strip(),
            'filters': effective_filters,
            'user_id': agentic_config.get('user_id', ''),
            'llm_config': lazyllm.globals.get(
                'lazymind_request_model_config', agentic_config.get('llm_config') or {},
            ),
        }

        if comparison_queries:
            payload['comparison_queries'] = comparison_queries
        result = search_kb(
            payload,
            retrievers=retrievers,
            reranker=reranker,
            image_retriever=image_retriever,
            retriever_topk=retriever_topk or _DEFAULT_RETRIEVER_TOPK,
            rerank_topk=rerank_topk or _DEFAULT_RERANK_TOPK,
            k_max=k_max or _DEFAULT_K_MAX,
            image_topk=image_topk,
        )
        return _serialize_kb_result(result, share_text_budget=True)

    def kb_get_parent_node(self, node_id: str) -> Dict[str, Any]:
        """Get the parent node of a target document node.

        Retrieves the parent node (e.g., section heading or enclosing
        paragraph) for a given chunk node. This provides the section-level
        context needed to fully understand the chunk's content.

        Args:
            node_id: Target document node uid.

        Returns:
            The matched parent node, if the current node has a parent and the
            parent can be found.
        """
        doc = DOCUMENT
        current_nodes = doc.get_nodes(uids=[node_id])
        current_nodes = current_nodes if isinstance(current_nodes, list) else []
        self._check_node_scope(current_nodes)
        if current_nodes:
            current_node = current_nodes[0]
            current = _serialize_doc_node_like(current_node)
            parent_id = current.get('parent')
            if parent_id:
                global_metadata = getattr(current_node, 'global_metadata', {}) or {}
                kb_id = global_metadata.get('kb_id') if isinstance(global_metadata, dict) else None
                parent_nodes = doc.get_nodes(uids=[parent_id], kb_id=kb_id)
                parent_nodes = parent_nodes if isinstance(parent_nodes, list) else []
                self._check_node_scope(parent_nodes)
                parent = _serialize_doc_node_like(parent_nodes[0]) if parent_nodes else None
            else:
                parent = None
            result = {
                'node_id': node_id,
                'current_node': current,
                'parent_id': parent_id,
                'total': 1 if parent else 0,
                'items': [parent] if parent else [],
            }
            return result

        result = {
            'node_id': node_id,
            'current_node': None,
            'parent_id': None,
            'total': 0,
            'items': [],
        }
        return result

    def kb_get_window_nodes(
        self,
        node_id: str,
        before: int = 5,
        after: int = 5,
    ) -> Dict[str, Any]:
        """Get neighboring nodes around a target node.

        The target node supplies its own knowledge-base, document, group, and
        position metadata, so callers only need the node id returned by search.

        Args:
            node_id: Target document node uid returned by a search method.
            before: Maximum number of preceding nodes. Defaults to 5.
            after: Maximum number of following nodes. Defaults to 5.

        Returns:
            A compact dict with node numbers and contents only.
        """
        before = int(before)
        after = int(after)
        if before < 0 or after < 0:
            raise ToolExecutionError('before and after must be non-negative')
        if before + after + 1 > _MAX_RESULT_ITEMS:
            raise ToolExecutionError(f'window cannot exceed {_MAX_RESULT_ITEMS} nodes')
        doc = DOCUMENT
        seed_nodes = doc.get_nodes(uids=[node_id])
        seed_nodes = seed_nodes if isinstance(seed_nodes, list) else []
        self._check_node_scope(seed_nodes)
        if seed_nodes:
            nodes = doc.get_window_nodes(seed_nodes[0], span=(-before, after), merge=False)
            nodes = nodes if isinstance(nodes, list) else []
            self._check_node_scope(nodes)
            result = {
                'total': len(nodes),
                'items': [_serialize_doc_node_like(n) for n in nodes],
            }
            return result

        result = {
            'total': 0,
            'items': [],
        }
        return result

    def kb_keyword_search(
        self,
        keyword: str,
        target: str,
        target_type: Literal['file_name', 'docid'] = 'file_name',
        group: str = 'block',
        phrase: bool = True,
        size: int = 10,
        sort_by: str = 'score',
        kb_ids: Optional[List[str]] = None,
    ) -> Dict[str, Any]:
        """Search for exact keyword or phrase matches within a specific document.

        Use when the user names a document file -- pass it as ``target`` with
        ``target_type='file_name'``.
        Performs full-text keyword matching inside one target document,
        useful for finding all occurrences of a term or checking whether a
        document mentions something specific.

        You must provide ``target`` to identify the document. By default
        ``target`` is treated as a file name. Use ``target_type='docid'`` only
        when a document id is already known.

        Use this method only when the user names a specific document and asks for
        an exact term or phrase inside that document. For open-ended semantic
        questions, use kb_search instead.

        Optional pdf_page is the one-based PDF viewer page of the table
        header. Never derive a page from metadata.page.

        Args:
            keyword: Keyword or phrase to search in ``content``.
            target: Target file name or document id.
            target_type: How to interpret ``target``; either ``file_name`` or
                ``docid``. Defaults to ``file_name``.
            group: Search granularity, either ``block`` or ``line``.
            phrase: Use ``match_phrase`` when true, otherwise ``match``.
            size: Maximum number of hits.
            sort_by: score for relevance first, or number for document
                order.

        Returns:
            Matching nodes with content snippets.
        """
        index_name = resolve_index(group)
        size = max(1, min(int(size), _MAX_RESULT_ITEMS))
        doc = DOCUMENT
        docid = target if target_type == 'docid' else ''
        file_name = target if target_type == 'file_name' else None
        if not keyword:
            raise ToolExecutionError('keyword is required')
        if not (target and str(target).strip()):
            raise ToolExecutionError('target is required')
        LOG.info(f'[kb_keyword_search] store={_cfg["segment_store_type"]!r} keyword={keyword!r} docid={docid!r} '
                 f'file_name={file_name!r} group={group!r} phrase={phrase} sort_by={sort_by!r} size={size}')

        for kb_id in self._kb_ids(kb_ids):
            LOG.info(f'[kb_keyword_search] trying kb_id={kb_id!r}')
            nodes = doc.keyword_search(
                group=group, keyword=keyword, doc_id=docid,
                kb_id=kb_id, phrase=phrase, sort_by=sort_by, size=size,
                file_name=file_name,
            )
            nodes = filter_active_nodes(nodes)
            LOG.info(f'[kb_keyword_search] doc.keyword_search returned {len(nodes)} nodes')
            if not nodes:
                continue
            result = {
                'index': index_name,
                'group': group,
                'docid': docid,
                'file_name': file_name,
                'keyword': keyword,
                'total': len(nodes),
                'items': [_store_dict_to_result(n) for n in nodes],
            }
            return result

        return {
            'index': index_name, 'group': group, 'docid': docid,
            'file_name': file_name, 'keyword': keyword, 'total': 0, 'items': [],
        }
