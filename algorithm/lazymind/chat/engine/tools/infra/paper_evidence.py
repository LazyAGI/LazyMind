"""Focused reads from the same authorized PDF representation as the reader."""

import re


def focused_read(read, path, kb_id, doc_id, query):
    original = read(path + ':read')
    if not query or not query.strip() or not isinstance(original, dict):
        return original
    if ((original.get('dataset_id'), original.get('document_id')) != (kb_id, doc_id)
            or not str(original.get('file_name') or '').lower().endswith('.pdf')):
        return original
    from lazymind.chat.service.paper_answer import _evidence_document, _ir_passages, _rank
    from .core_api_client import CoreAPIError

    try:
        state = read(path + '/pdf-ir?evidence_pages=true')
    except CoreAPIError as exc:
        if exc.status_code != 404:
            raise
        return original
    document = _evidence_document(state)
    digest = document.get('source_sha256')
    if (state.get('status') != 'ready' or document.get('version') != 1
            or not isinstance(digest, str) or not re.fullmatch('[a-f0-9]{64}', digest)
            or digest != state.get('source_sha256')
            or original.get('source_sha256', digest) != digest):
        return original
    pages = {p['index'] for p in document.get('pages') or ()
             if isinstance(p, dict) and type(p.get('index')) is int}
    passages = _ir_passages(document, include_locators=False)
    positions = {id(p): i for i, p in enumerate(passages)}
    hits = [{'text': p.text, 'parsed_page': p.page, 'position': positions[id(p)]}
            for p in _rank(passages, query[:512]) if p.page and p.page - 1 in pages]
    if not hits:
        return original
    return {'dataset_id': kb_id, 'document_id': doc_id, 'file_name': original['file_name'],
            'source_sha256': digest, 'passages': hits,
            'scope': 'Selected excerpts only. Cite each ref with section or table if available. '
                     'Do not state physical page numbers from these excerpts. A paragraph may span pages.'}
