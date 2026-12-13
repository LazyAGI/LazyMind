"""Model-context-percentage review batching with co-citation clustering and lossless chunking."""
from __future__ import annotations

import json
import re

from lazymind.common.token_estimation import estimate_tokens

from ..fact_checks import literature_coverage

WORKING_BUDGET_RATIO = 0.90
FIXED_PREFIX_OVERHEAD_TOKENS = 12000
FIXED_PREFIX_OVERHEAD_MAX_RATIO = 0.45
PREFIX_MANUSCRIPT_MAX_RATIO = 0.45
MIN_POST_PREFIX_RATIO = 0.14
MAX_PAPERS_PER_BATCH = 8
MAX_INITIAL_MATERIALS_PER_BATCH = 6
MAX_CHARTS_PER_BATCH = 6


def _extract_svg_text_labels(svg: str) -> list[str]:
    if not svg:
        return []
    labels: list[str] = []
    for raw in re.findall(r'<text[^>]*>(.*?)</text>', svg, re.S):
        cleaned = re.sub(r'\s*\n\s*', '', re.sub(r'<[^>]+>', '', raw)).strip()
        if cleaned:
            labels.append(cleaned)
    return labels


def _compact_charts(charts: list[dict]) -> list[dict]:
    items: list[dict] = []
    for idx, chart in enumerate(charts):
        if not isinstance(chart, dict):
            continue
        entry = {
            'chart_index': idx,
            'id': chart.get('id') or f'chart-{idx + 1}',
            'title': chart.get('title') or '',
            'style': chart.get('style'),
            'columns': chart.get('columns'),
            'caption': chart.get('caption') or '',
            'svg_text_labels': _extract_svg_text_labels(chart.get('svg') or ''),
            'caption_path': f'/charts/{idx}/caption',
            'svg_path': f'/charts/{idx}/svg',
        }
        items.append({k: v for k, v in entry.items() if v not in (None, '')})
    return items


def _canonical_json(value) -> str:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':'))


def _paper_matches_text(paper: dict, text: str) -> bool:
    identifier = paper.get('id')
    if identifier and re.search(
        r'(?:#paper-ref-' + re.escape(identifier) + r'(?![\w.-])|\[(?:文献:)?' + re.escape(identifier) + r'\])',
        text,
    ):
        return True
    return any(
        isinstance(paper.get(k), str) and paper[k].strip() and paper[k].strip() in text
        for k in ('title', 'citation', 'doi', 'url')
    )


def _chunk_text(text: str, max_tokens: int) -> list[dict]:
    """Split text losslessly along line (or char) boundaries within max_tokens."""
    if not text or estimate_tokens(text) <= max_tokens:
        return [{'start_line': 1, 'end_line': max(1, len(text.splitlines())), 'text': text}]
    chunks: list[tuple[int, int, str]] = []
    buf: list[str] = []
    buf_tokens, start_ln, cur_ln = 0, 1, 1
    step_chars = max(512, int(max_tokens * 0.7))
    for raw in text.splitlines(keepends=True) or [text]:
        tok = estimate_tokens(raw)
        if tok > max_tokens:
            if buf:
                chunks.append((start_ln, cur_ln - 1, ''.join(buf).rstrip('\r\n')))
                buf, buf_tokens = [], 0
            pos = 0
            while pos < len(raw):
                piece = raw[pos:pos + step_chars]
                while len(piece) > 128 and estimate_tokens(piece) > max_tokens:
                    piece = piece[:len(piece) // 2]
                chunks.append((cur_ln, cur_ln, piece))
                pos += len(piece)
            cur_ln += 1
            start_ln = cur_ln
            continue
        if buf and buf_tokens + tok > max_tokens:
            chunks.append((start_ln, cur_ln - 1, ''.join(buf).rstrip('\r\n')))
            buf, buf_tokens, start_ln = [raw], tok, cur_ln
        else:
            buf.append(raw)
            buf_tokens += tok
        cur_ln += 1
    if buf:
        chunks.append((start_ln, max(start_ln, cur_ln - 1), ''.join(buf).rstrip('\r\n')))
    total = len(chunks)
    return [
        {'start_line': s, 'end_line': e, **({'chunk': f'{i}/{total}'} if total > 1 else {}), 'text': body}
        for i, (s, e, body) in enumerate(chunks, 1)
    ]


def _pack_groups(clusters: list[list[dict]], key: str, max_items: int | None, budget: int) -> list[list[dict]]:
    """Pack unit clusters into bounded batches, keeping co-cited clusters together when they fit."""
    groups: list[list[dict]] = []
    cur: list[dict] = []
    for cluster in clusters:
        units = [cluster] if (
            (max_items is None or len(cluster) <= max_items)
            and estimate_tokens(_canonical_json({key: cluster})) <= budget
        ) else [[u] for u in cluster]
        for block in units:
            trial = [*cur, *block]
            over_count = max_items is not None and len(trial) > max_items
            over_budget = estimate_tokens(_canonical_json({key: trial})) > budget
            if cur and (over_count or over_budget):
                groups.append(cur)
                cur = list(block)
            else:
                cur = trial
    if cur:
        groups.append(cur)
    return groups


def _co_citation_clusters(manuscript: str, papers: list[dict]) -> list[list[tuple[int, dict]]]:
    """Group papers co-cited in the same manuscript paragraph so cross-referenced works stay in one batch."""
    indexed = list(enumerate(papers))
    remaining = {idx: paper for idx, paper in indexed}
    clusters: list[list[tuple[int, dict]]] = []
    for paragraph in re.split(r'\n\s*\n', manuscript):
        if not remaining or not paragraph.strip():
            continue
        hits = [(idx, remaining.pop(idx)) for idx in list(remaining) if _paper_matches_text(remaining[idx], paragraph)]
        if hits:
            clusters.append(hits)
    if remaining:
        clusters.extend([[(idx, paper)] for idx, paper in remaining.items()])
    return clusters


def _citing_excerpts(paragraphs: list[str], papers_by_id: dict[str, dict], paper_ids: list[str],
                     max_tokens: int) -> list[str]:
    """Collect verbatim manuscript paragraphs citing any paper in paper_ids within max_tokens."""
    targets = [papers_by_id[pid] for pid in paper_ids if pid in papers_by_id]
    excerpts, used = [], 0
    for para in paragraphs:
        if not any(_paper_matches_text(paper, para) for paper in targets):
            continue
        tok = estimate_tokens(para)
        if excerpts and used + tok > max_tokens:
            break
        if tok > max_tokens:
            para = _chunk_text(para, max_tokens)[0]['text']
            tok = estimate_tokens(para)
        excerpts.append(para)
        used += tok
    return excerpts


def plan_review_batches(inputs: dict, *, prompt_token_limit: int) -> dict:
    """Plan bounded review batches scaled to the configured model's effective input budget."""
    manuscript = inputs['manuscript']
    papers = inputs.get('papers') or []
    charts = _compact_charts(inputs.get('charts') or [])
    initial_materials = inputs.get('initial_materials') or []

    fixed_overhead = min(FIXED_PREFIX_OVERHEAD_TOKENS, int(prompt_token_limit * FIXED_PREFIX_OVERHEAD_MAX_RATIO))
    usable_budget = max(1024, int(prompt_token_limit * WORKING_BUDGET_RATIO) - fixed_overhead)
    manuscript_tokens = estimate_tokens(manuscript)
    include_full_manuscript = (
        manuscript_tokens <= max(1024, int(prompt_token_limit * PREFIX_MANUSCRIPT_MAX_RATIO))
        and (usable_budget - manuscript_tokens) >= max(1024, int(prompt_token_limit * MIN_POST_PREFIX_RATIO))
    )
    remaining = (usable_budget - manuscript_tokens) if include_full_manuscript else usable_budget
    # Leave room for accumulated review notes and the final report.
    batch_ratio = 0.60 if include_full_manuscript else 0.50
    batch_budget = max(1024, int(remaining * batch_ratio))
    unit_cap = max(512, int(batch_budget * 0.85))
    raw_batches: list[tuple[dict, dict]] = []

    charts_embedded = False
    if include_full_manuscript:
        core_payload: dict = {'scope': 'complete_manuscript_in_shared_prefix'}
        if charts and estimate_tokens(_canonical_json({**core_payload, 'charts': charts})) <= batch_budget:
            core_payload['charts'] = charts
            charts_embedded = True
        raw_batches.append((
            {'batch_id': 'manuscript_core', 'batch_type': 'manuscript_core',
             'focus': 'Research question, methods, internal consistency, figures, structure and expression',
             'paper_ids': [], 'initial_material_ids': []},
            core_payload,
        ))
    else:
        ms_chunks = [[chunk] for chunk in _chunk_text(manuscript, unit_cap)]
        for i, group in enumerate(_pack_groups(ms_chunks, 'manuscript_chunks', None, batch_budget), 1):
            raw_batches.append((
                {'batch_id': f'manuscript_core_{i}', 'batch_type': 'manuscript_core',
                 'focus': 'Manuscript section chunk: methods, results consistency, structure and figures',
                 'paper_ids': [], 'initial_material_ids': []},
                {'manuscript_chunks': group},
            ))

    if charts and not charts_embedded:
        chart_clusters = [[item] for item in charts]
        for i, group in enumerate(_pack_groups(chart_clusters, 'charts', MAX_CHARTS_PER_BATCH, batch_budget), 1):
            raw_batches.append((
                {'batch_id': f'charts_{i}', 'batch_type': 'charts',
                 'focus': 'Verify figure captions, axes, and displayed SVG numeric labels against manuscript claims',
                 'paper_ids': [], 'initial_material_ids': []},
                {'charts': group},
            ))

    if initial_materials:
        init_clusters = [
            [{**{k: v for k, v in mat.items() if k != 'table' or pos == 1},
              **chunk, 'material_index': idx, 'text_path': f'/initial_materials/{idx}/text'}
             for pos, chunk in enumerate(_chunk_text(mat.get('text') or '', unit_cap), 1)]
            for idx, mat in enumerate(initial_materials)
        ]
        for i, group in enumerate(
            _pack_groups(init_clusters, 'initial_materials', MAX_INITIAL_MATERIALS_PER_BATCH, batch_budget), 1,
        ):
            raw_batches.append((
                {'batch_id': f'init_mat_{i}', 'batch_type': 'initial_materials',
                 'focus': ('Compare manuscript against initial research materials '
                           '(question, methods, data/status, scope, omissions/additions)'),
                 'paper_ids': [], 'initial_material_ids': list(dict.fromkeys(item['id'] for item in group))},
                {'initial_materials': group},
            ))

    if papers:
        excerpt_budget = 0 if include_full_manuscript else max(256, int(batch_budget * 0.25))
        lit_budget = max(512, batch_budget - excerpt_budget)
        lit_unit_cap = max(512, int(lit_budget * 0.85))
        paragraphs = [p.strip() for p in re.split(r'\n\s*\n', manuscript) if p.strip()]
        papers_by_id = {p['id']: p for p in papers}
        lit_clusters = []
        for cluster in _co_citation_clusters(manuscript, papers):
            units = []
            for p_idx, paper in cluster:
                raw_text = (paper.get('text') or '').strip()
                raw_abs = (paper.get('abstract') or '').strip()
                path = f'/papers/{p_idx}/text' if raw_text else (f'/papers/{p_idx}/abstract' if raw_abs else None)
                base = {'paper_index': p_idx, 'id': paper['id'], 'title': paper.get('title', ''),
                        'citation': paper.get('citation'), 'coverage': literature_coverage(paper), 'text_path': path}
                for chunk in _chunk_text(raw_text or raw_abs, lit_unit_cap):
                    units.append({**base, **chunk})
            lit_clusters.append(units)
        for i, group in enumerate(
            _pack_groups(lit_clusters, 'papers', MAX_PAPERS_PER_BATCH, lit_budget), 1,
        ):
            paper_ids = list(dict.fromkeys(item['id'] for item in group))
            payload: dict = {'papers': group}
            if excerpt_budget:
                excerpts = _citing_excerpts(paragraphs, papers_by_id, paper_ids, excerpt_budget)
                if excerpts:
                    payload['citing_manuscript_excerpts'] = excerpts
            raw_batches.append((
                {'batch_id': f'lit_{i}', 'batch_type': 'literature',
                 'focus': 'Verify cited claims, support scope, and conflicts against supplied reference texts',
                 'paper_ids': paper_ids, 'initial_material_ids': []},
                payload,
            ))

    total = len(raw_batches)
    batches = []
    for idx, (spec, payload) in enumerate(raw_batches, 1):
        next_read = f'review_batch:{raw_batches[idx][0]["batch_id"]}' if idx < total else None
        enriched = {
            **spec, 'read_id': f'review_batch:{spec["batch_id"]}',
            'progress': f'{idx}/{total}', 'next_batch': next_read,
        }
        batches.append((enriched, payload))

    return {
        'model_input_budget': prompt_token_limit,
        'batch_token_budget': batch_budget,
        'include_full_manuscript': include_full_manuscript,
        'batches': batches,
    }
