"""Request-thread citation processing for completed tool results."""

from __future__ import annotations

import copy
from dataclasses import replace
from typing import Any

import lazyllm
from lazyllm.tools.agent import ToolExecutionBatch
from lazyllm.tools.tools.search import SearchBase

from lazymind.chat.engine.tools.lazy_kb import KBToolkit
from lazymind.chat.service.utils.citations import (
    annotate_citations,
    register_citation_item,
    register_external_search_result,
    upsert_external_source,
)

from .tool_result_budget import bound_external_search_result


_EXTERNAL_SEARCH_METHODS = {
    'search', 'meta_search', 'get_content', 'get_contents',
}
_FETCHED_METHODS = {'get_content', 'get_contents'}
_KNOWLEDGE_SEARCH_METHODS = {
    'kb_get_parent_node',
    'kb_get_window_nodes',
    'kb_keyword_search',
}
_KNOWLEDGE_FUNCTIONS: set[str] = set()
_PAGE_FUNCTIONS = {'url_fetch'}


def _citation_state() -> dict[str, Any]:
    agentic_config = lazyllm.globals.get('agentic_config') or {}
    state = agentic_config.get('citation_state')
    return state if isinstance(state, dict) else {}


def _annotate_external_item(item: Any, state: dict[str, Any], roles: Any) -> Any:
    if not isinstance(item, dict):
        return item
    annotated = dict(item)
    register_external_search_result(annotated, state, roles=roles)
    return annotated


def _annotate_external_results(value: Any, state: dict[str, Any], roles: Any) -> Any:
    if isinstance(value, list):
        return [_annotate_external_item(item, state, roles) for item in value]
    if isinstance(value, dict) and isinstance(value.get('items'), list):
        annotated = dict(value)
        annotated['items'] = [
            _annotate_external_item(item, state, roles)
            for item in value['items']
        ]
        return annotated
    if isinstance(value, dict) and any(
        key in value
        for key in ('url', 'doi', 'doc_id', 'document_id', 'source', 'provider')
    ):
        return _annotate_external_item(value, state, roles)
    return value


def _annotate_page_results(value: Any, state: dict[str, Any], roles: Any) -> Any:
    annotated = copy.deepcopy(value)
    if isinstance(annotated, dict):
        upsert_external_source(annotated, state, roles=roles)
    return annotated


def _annotate_document_read(value: Any, state: dict[str, Any], roles: Any) -> Any:
    if not isinstance(value, dict):
        return value
    identity = {key: value.get(key) for key in ('dataset_id', 'document_id', 'file_name')}
    if not all(isinstance(field, str) and field.strip() for field in identity.values()):
        return value
    if value.get('passages') and value.get('source_sha256'):
        annotated = []
        for hit in value['passages']:
            item = {**identity, 'group': 'paper_ir', 'text': hit['text'], 'number': hit['position'],
                    'metadata': {'page': hit['parsed_page'] - 1, 'source_sha256': value['source_sha256']}}
            source = register_citation_item(item, state, roles)
            annotated.append({**hit, 'ref': source['ref'], 'citation_index': source['citation_index']})
        return {**value, 'passages': annotated}
    if not isinstance(value.get('content'), dict):
        return value
    text = value['content'].get('text')
    if not isinstance(text, str) or not text.strip():
        return value
    source = register_citation_item({**identity, 'group': 'document'}, state, roles, document_only=True)
    # Keep the marker ahead of the full text when the result spills to a file.
    return {'ref': source['ref'], 'citation_index': source['citation_index'], **value}


def _model_search_result(value: Any) -> Any:
    """Keep all ranked evidence; storage and layout data stay in the citation registry."""
    if not isinstance(value, dict) or not isinstance(value.get('items'), list):
        return value
    items = []
    for hit in value['items']:
        if not isinstance(hit, dict) or not isinstance(hit.get('global_metadata'), dict):
            items.append(hit)
            continue
        item = dict(hit)
        provenance = item.pop('global_metadata')
        title = provenance.get('display_name')
        if isinstance(title, str) and title.strip():
            item['file_name'] = title.strip()
        if not item.get('docid') and provenance.get('docid'):
            item['docid'] = provenance['docid']
        if not item.get('kb_id') and provenance.get('kb_id'):
            item['kb_id'] = provenance['kb_id']
        if str(item.get('docid', '')).startswith('prebuiltv_') and provenance.get('core_document_id'):
            item['core_document_id'] = provenance['core_document_id']
            item['core_dataset_id'] = provenance.get('dataset_id')
        if isinstance(item.get('metadata'), dict):
            # Unverified layout pages are not physical PDF page numbers.
            # The verified pdf_page and signed image URL remain available.
            item['metadata'] = {k: v for k, v in item['metadata'].items()
                                if k in ('type', 'node_type', 'image_url')}
        items.append(item)
    return {**value, 'items': items}


class CitationResultMiddleware:
    """Register citations after ToolManager returns ordered results."""

    def __init__(self, manager: Any):
        self._manager = manager

    def __getattr__(self, name: str) -> Any:
        return getattr(self._manager, name)

    def _resolve_tool(self, name: str) -> tuple[str, set[str]] | None:
        tool = (getattr(self._manager, 'tools_info', None) or {}).get(name)
        instance = getattr(tool, '_instance', None)
        method = str(getattr(tool, '_method_name', '') or '')
        if isinstance(instance, SearchBase) and method in _EXTERNAL_SEARCH_METHODS:
            roles = {'fetched'} if method in _FETCHED_METHODS else {'searched'}
            return 'external_search', roles
        if isinstance(instance, KBToolkit) and method == 'read_document':
            return 'document_read', {'fetched'}
        if isinstance(instance, KBToolkit) and method == 'kb_search':
            return 'knowledge_search', {'searched'}
        if isinstance(instance, KBToolkit) and method in _KNOWLEDGE_SEARCH_METHODS:
            return 'knowledge_base', {'searched'}
        if name in _KNOWLEDGE_FUNCTIONS:
            return 'knowledge_base', {'searched'}
        if name in _PAGE_FUNCTIONS:
            return 'external_page', {'fetched'}
        return None

    def _process_result(
        self,
        tool_call: dict[str, Any],
        result: Any,
        state: dict[str, Any],
        *,
        collect_only: bool = False,
    ) -> Any:
        if not isinstance(result, dict) or result.get('ok') is not True:
            return result
        function = tool_call.get('function') or {}
        name = str(function.get('name') or '')
        resolved = self._resolve_tool(name)
        if resolved is None:
            return result
        kind, roles = resolved
        value = result.get('value')
        if not state:
            processed = value
        elif kind == 'external_search':
            processed = _annotate_external_results(value, state, roles)
        elif kind == 'document_read':
            processed = _annotate_document_read(value, state, roles)
        elif kind in ('knowledge_base', 'knowledge_search'):
            processed = copy.deepcopy(value)
            annotate_citations(processed, state, roles=roles)
        else:
            processed = _annotate_page_results(value, state, roles)
        # Register the full source before reducing model context. Delegated
        # tasks consume the unannotated hits, not raw storage metadata or refs.
        visible = value if collect_only else processed
        # Only the reader needs the parsed start page. A paragraph may span a page break.
        if kind == 'document_read' and isinstance(visible, dict) and visible.get('passages'):
            passages = [
                {k: v for k, v in hit.items() if k in ('text', 'ref', 'citation_index')}
                for hit in visible['passages']
            ]
            visible = {**visible, 'passages': passages}
        if kind == 'knowledge_search':
            visible = _model_search_result(visible)
        processed_result = {**result, 'value': visible}
        if kind == 'external_search' and roles == {'searched'}:
            return bound_external_search_result(processed_result)
        return processed_result

    def _process_batch(self, batch: ToolExecutionBatch):
        results = list(batch.results)
        state = _citation_state()
        agentic_config = lazyllm.globals.get('agentic_config') or {}
        collect_only = agentic_config.get('citation_mode') == 'collect_only'
        processed = [
            self._process_result(
                record.prepared.tool_call, result, state, collect_only=collect_only,
            )
            for record, result in zip(batch.records, results)
        ]
        records = tuple(
            replace(record, result=result)
            for record, result in zip(batch.records, processed)
        )
        return ToolExecutionBatch(
            results=processed,
            records=records,
            duration_ms=batch.duration_ms,
        )

    def execute_with_records(self, tools: Any, verbose: bool = False,
                             allowed_tool_names: set[str] | None = None,
                             *, dispatch_selector=None):
        del verbose
        batch = self._manager.execute_with_records(
            tools,
            allowed_tool_names=allowed_tool_names,
            dispatch_selector=dispatch_selector,
        )
        return self._process_batch(batch)

    def execute_prepared(self, prepared, *, selected_indices=None, approved_indices=(), execution_context=None):
        return self._process_batch(self._manager.execute_prepared(
            prepared, selected_indices=selected_indices, approved_indices=approved_indices,
            execution_context=execution_context,
        ))

    def __call__(self, tools: Any, verbose: bool = False,
                 allowed_tool_names: set[str] | None = None) -> Any:
        return self.execute_with_records(
            tools,
            verbose=verbose,
            allowed_tool_names=allowed_tool_names,
        ).stamped_results()
