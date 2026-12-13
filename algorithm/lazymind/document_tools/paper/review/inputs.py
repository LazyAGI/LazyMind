"""Keep the reviewer focused on the submitted manuscript, its references/figures, and initial research materials."""
from copy import deepcopy
import hashlib
import json
from pathlib import Path
import re

from ..publication import chart_uri, prose


def _is_background_paper(paper: dict, linked: bool) -> bool:
    prep = paper.get('citation_preparation')
    if paper.get('review_role') == 'background' or (isinstance(prep, dict) and prep.get('role') == 'background'):
        return True
    if paper.get('source_tables'):
        return True
    suffix = Path(paper.get('filename') or paper.get('title') or '').suffix.lower()
    return paper.get('source') == 'input' and not paper.get('citation') and (suffix in {'.csv', '.tsv'} or not linked)


def _collect_initial_materials(inputs: dict, background_papers: list[dict]) -> list[dict]:
    items, seen_ids, seen_tables = [], set(), set()

    def add(item: dict) -> None:
        ident = item['id']
        while ident in seen_ids:
            ident = f'{ident}-2'
        seen_ids.add(ident)
        items.append({**item, 'id': ident})

    for raw in inputs.get('initial_materials') or []:
        item = deepcopy(raw)
        if item.get('table') is not None and not item.get('text'):
            item['text'] = json.dumps(item['table'], ensure_ascii=False)
        add(item)

    for paper in background_papers:
        text = (paper.get('text') or paper.get('abstract') or '').strip()
        if text:
            ident = paper.get('id') or 'init-' + hashlib.sha256(text.encode()).hexdigest()[:12]
            add({'id': ident, 'kind': 'background_doc', 'title': paper.get('title') or paper.get('filename') or ident,
                 'text': text})

    for field, kind, title in (
        ('writing_materials', 'research_note', '初始研究材料'),
        ('question', 'research_question', '初始研究问题与设定'),
        ('study_design', 'study_design', '研究设计设定'),
        ('data_context', 'data_context', '数据背景说明'),
    ):
        val = inputs.get(field)
        if val is None:
            continue
        text = val.strip() if isinstance(val, str) else json.dumps(val, ensure_ascii=False, sort_keys=True, indent=2)
        if text:
            add({'id': f'init-{field}', 'kind': kind, 'title': title, 'text': text})

    for field in ('source_data', 'data'):
        val = inputs.get(field)
        if not isinstance(val, dict):
            continue
        entries = (val['tables'] if isinstance(val.get('tables'), list)
                   else [{'id': f'table-{field}', 'description': '初始数据表', 'table': val}]
                   if {'columns', 'rows'} <= val.keys() else [])
        for entry in entries:
            if not isinstance(entry, dict) or not isinstance(entry.get('table'), dict):
                continue
            table = deepcopy(entry['table'])
            sig = hashlib.sha256(json.dumps(table, ensure_ascii=False, sort_keys=True).encode()).hexdigest()
            if sig in seen_tables:
                continue
            seen_tables.add(sig)
            ident = str(entry.get('id') or f'table-{len(seen_tables)}')
            add({'id': f'init-table-{ident}', 'kind': 'source_table',
                 'title': str(entry.get('description') or ident),
                 'text': json.dumps(table, ensure_ascii=False), 'table': table})

    meta = inputs.get('result_meta')
    if isinstance(meta, dict):
        filtered = {k: deepcopy(meta[k]) for k in (
            'data_origin', 'method', 'reason', 'metrics', 'assumptions', 'input_table_ids',
        ) if meta.get(k) not in (None, '', [])}
        if filtered:
            add({'id': 'init-data-provenance', 'kind': 'data_provenance', 'title': '数据来源与指标口径',
                 'text': json.dumps(filtered, ensure_ascii=False, sort_keys=True, indent=2)})
    return items


def select_materials(inputs):
    for key in ('papers', 'charts', 'initial_materials'):
        if inputs.get(key) is not None and (
                not isinstance(inputs[key], list) or any(not isinstance(item, dict) for item in inputs[key])):
            raise ValueError(f'{key} 必须是对象列表')
    body = prose(inputs.get('manuscript') or '')
    result = {key: deepcopy(inputs[key]) for key in ('topic', 'request', 'manuscript') if key in inputs}
    papers, background_papers = [], []
    for paper in inputs.get('papers') or []:
        identifier = paper.get('id')
        if identifier is not None and not isinstance(identifier, str):
            raise ValueError('paper.id 必须是字符串')
        linked = bool(identifier and re.search(
            r'(?:#paper-ref-' + re.escape(identifier) + r'(?![\w.-])|\[(?:文献:)?'
            + re.escape(identifier) + r'\])', body))
        if _is_background_paper(paper, linked):
            background_papers.append(paper)
            continue
        named = any(isinstance(paper.get(key), str) and paper[key].strip() and paper[key].strip() in body
                    for key in ('title', 'citation', 'doi', 'url'))
        if not linked and not named:
            continue
        item = {key: deepcopy(paper[key]) for key in (
            'id', 'title', 'citation', 'authors', 'year', 'doi', 'url', 'text', 'abstract',
            'content_type', 'truncated', 'fallback', 'more',
        ) if key in paper}
        if item.get('text'):
            item.pop('abstract', None)
        reading = paper.get('reading')
        reading = reading[-1] if isinstance(reading, list) and reading else reading
        if isinstance(reading, dict):
            item['reading'] = {key: deepcopy(reading[key]) for key in
                               ('content_type', 'truncated', 'fallback', 'more') if key in reading}
        papers.append(item)
    result['papers'] = papers
    result['charts'] = [
        {key: deepcopy(chart[key]) for key in ('id', 'title', 'caption', 'svg', 'media_uri') if key in chart}
        for chart in inputs.get('charts') or []
        if (isinstance(chart.get('svg'), str) and chart_uri(chart) in body)
        or (isinstance(chart.get('id'), str) and re.search(
            r'(?:#block-|id="block-|media-placeholder://)' + re.escape(chart['id']) + r'(?![\w-])', body))
    ]
    initial = _collect_initial_materials(inputs, background_papers)
    if initial:
        result['initial_materials'] = initial
    return result
