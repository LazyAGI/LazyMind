"""Compile the explainer content model into a self-contained presentation."""

import base64
import hashlib
import math
from html import escape
from pathlib import Path


_ASSETS = Path(__file__).with_name('assets')
_VISUAL_ITEMS = {
    'point': 'items', 'comparison': 'columns', 'process': 'nodes',
    'case': 'items', 'code': 'lines', 'chart': 'items', 'summary': 'items',
}


def _text(value):
    if not isinstance(value, str):
        raise ValueError('Presentation text must be a string')
    return escape(value, quote=True)


def _bar_geometry(values):
    # Normalizing first also handles charts spanning the extremes of finite floats.
    scale = max((abs(value) for value in values), default=0) or 1
    ratios = [value / scale for value in values]
    low, high = min(0, *ratios), max(0, *ratios)
    span = high - low or 1
    origin = -low / span * 100
    return [(min(origin, (ratio - low) / span * 100), abs(ratio) / span * 100, origin)
            for ratio in ratios]


def _process_layers(links):
    """Group a directed acyclic diagram by dependency depth, preserving author order inside a layer."""
    remaining = {key: 0 for key in links}
    for targets in links.values():
        for end in targets:
            remaining[end] += 1
    layers = []
    while remaining:
        layer = [key for key, count in remaining.items() if count == 0]
        if not layer or len(layer) > 3:
            return []
        layers.append(layer)
        for key in layer:
            del remaining[key]
            for end in links[key]:
                remaining[end] -= 1
    rank = {key: i for i, layer in enumerate(layers) for key in layer}
    # A jump across an occupied layer could hide an edge behind an unrelated node.
    if any(rank[end] != rank[key] + 1 for key, targets in links.items() for end in targets):
        return []
    return layers


def _visual(kind, visual, items):
    if kind == 'process':
        labels = {item['id']: item['label'] for item in items}
        links = {key: [] for key in labels}
        for edge in visual['edges']:
            if not isinstance(edge, (tuple, list)) or len(edge) != 2 or any(key not in labels for key in edge):
                raise ValueError('A directed edge must connect two known process nodes')
            links[edge[0]].append(edge[1])
        node_html = {}
        numbers = {item['id']: index for index, item in enumerate(items)}
        for i, item in enumerate(items):
            detail = f'<p>{_text(item["detail"])}</p>' if item.get('detail') else ''
            outbound = ''.join(f'<li class="edge"><span aria-hidden="true">→ </span>{_text(labels[end])}</li>'
                               for end in links[item['id']])
            edges = f'<ul class="edges" aria-label="流向">{outbound}</ul>' if outbound else ''
            targets = ' '.join(str(numbers[end]) for end in links[item['id']])
            node_html[item['id']] = (
                f'<div role="listitem" data-element="{i}" data-outgoing="{targets}">'
                f'<strong>{_text(item["label"])}</strong>{detail}{edges}</div>'
            )
        chain = (len(items) > 1 and all(
            links[item['id']] == ([items[i + 1]['id']] if i + 1 < len(items) else [])
            for i, item in enumerate(items)))
        layout = ''
        if chain:
            if len(items) > 6:
                ordered = list(node_html.values())
                rows = []
                for start in range(0, len(ordered), 3):
                    direction = ' chain-back' if (start // 3) % 2 else ''
                    rows.append(f'<div class="chain-row{direction}" role="presentation">'
                                + ''.join(ordered[start:start + 3]) + '</div>')
                return '<div class="visual process process-chain process-wrap" role="list">' + ''.join(rows) + '</div>'
            layout = ' process-chain process-flow' if len(items) <= 4 else ' process-chain'
        else:
            layout = ' process-adjacency' if len(items) >= 4 else ''
            layers = _process_layers(links)
            if len(layers) > 1 and any(len(layer) > 1 for layer in layers):
                ranks = ''.join('<div class="graph-layer" role="presentation">' + ''.join(
                    node_html[key] for key in layer) + '</div>' for layer in layers)
                return (f'<div class="visual process process-diagram" role="list" data-graph>'
                        f'<svg class="wiring" aria-hidden="true"></svg>{ranks}</div>')
        return f'<div class="visual process{layout}" role="list">' + ''.join(node_html.values()) + '</div>'
    if kind == 'chart':
        unit = _text(visual.get('unit', ''))
        values = [item['value'] for item in items]
        try:
            valid = all(type(v) in (int, float) and math.isfinite(v) for v in values)
        except OverflowError:
            valid = False
        if not valid:
            raise ValueError('Chart values must be finite numbers')
        bars = []
        for i, (item, (x, width, origin)) in enumerate(zip(items, _bar_geometry(values))):
            bars.append(
                f'<li data-element="{i}"><div class="bar-label"><strong>{_text(item["label"])}</strong>'
                f'<span>{item["value"]} {unit}</span></div>'
                f'<svg aria-hidden="true" viewBox="0 0 100 12" preserveAspectRatio="none">'
                f'<rect class="track" width="100" height="12"/><rect x="{x:.6f}" width="{width:.6f}" height="12"/>'
                f'<line x1="{origin:.6f}" x2="{origin:.6f}" y1="0" y2="12"/></svg></li>'
            )
        return '<ul class="visual chart">' + ''.join(bars) + '</ul>'
    if kind == 'code':
        lines = ''.join(f'<li data-element="{i}"><code>{_text(line["text"])}</code></li>'
                        for i, line in enumerate(items))
        lang = _text(visual.get('language', ''))
        return f'<figure class="visual code"><figcaption>{lang}</figcaption><ol>{lines}</ol></figure>'
    cards = []
    for i, item in enumerate(items):
        detail = _text(item.get('detail', ''))
        description = f'<p>{detail}</p>' if detail else ''
        cards.append(f'<li data-element="{i}"><strong>{_text(item["label"])}</strong>{description}</li>')
    return f'<ul class="visual {kind}">' + ''.join(cards) + '</ul>'


def _slide(slide, i, include_notes):
    kind = slide['kind']
    if kind not in _VISUAL_ITEMS:
        raise ValueError(f'Unknown visual component: {kind}')
    visual = slide['visual']
    items = visual[_VISUAL_ITEMS[kind]]
    if not items:
        raise ValueError('A visual needs at least one element')
    indices = {item['id']: index for index, item in enumerate(items)}
    if len(indices) != len(items):
        raise ValueError('Duplicate visual element ID')
    steps = []
    for step_no, step in enumerate(slide.get('steps', []), 1):
        try:
            targets = ' '.join(str(indices[key]) for key in step['highlight_ids'])
        except KeyError as error:
            raise ValueError('Step points to an unknown visual element') from error
        steps.append(f'<li value="{step_no}" data-targets="{targets}">{_text(step["text"])}</li>')
    steps_markup = '<ol class="steps" aria-label="讲解步骤" aria-live="polite">' + ''.join(steps) + '</ol>' if steps else ''
    notes = (f'<details data-speaker-notes><summary>讲者备注</summary><p>{_text(slide["speaker_notes"])}</p></details>'
             if include_notes else '')
    return (
        f'<section class="slide" data-slide="{i}" data-slide-id="{_text(slide["id"])}" '
        f'data-kind="{kind}" aria-labelledby="slide-{i}">'
        f'<h2 id="slide-{i}">{_text(slide["title"])}</h2>'
        f'<div class="composition"><div class="explanation"><p class="message">{_text(slide["message"])}</p>'
        f'{steps_markup}</div><div class="illustration">{_visual(kind, visual, items)}</div></div>'
        f'{notes}</section>'
    )


def _hash(content):
    return base64.b64encode(hashlib.sha256(content.encode()).digest()).decode()


def _appendix(deck):
    parts = []
    if deck.get('appendix'):
        parts.append(f'<p>{_text(deck["appendix"])}</p>')
    if deck.get('run_id'):
        parts.append(f'<h3>讲解版本</h3><p>运行编号 <code>{_text(deck["run_id"])}</code></p>')
    parts.append('<h3>页码与修订编号</h3><ol>' + ''.join(
        f'<li>{_text(s["title"])} · <code>{_text(s["id"])}</code></li>' for s in deck['slides']) + '</ol>')
    sources = {s['source_id']: s['title'] for s in deck.get('sources', [])}
    types = {'source_fact': '来源事实', 'inference': '推断', 'recommendation': '建议', 'teaching_example': '教学算例'}
    if deck.get('evidence'):
        parts.append('<h3>观点依据</h3><ul>')
        for record in deck['evidence']:
            used = [str(i + 1) for i, s in enumerate(deck['slides']) if record['claim_id'] in s.get('claim_ids', [])]
            source = sources.get(record.get('source_id'), record.get('source_id', ''))
            citation = ' · '.join(_text(x) for x in (source, record.get('locator', '')) if x)
            used_text = f' · 第 {"、".join(used)} 页' if used else ''
            citation_text = f' · {citation}' if citation else ''
            parts.append(
                f'<li><strong>{_text(record["statement"])}</strong>'
                f'<p>{_text(types.get(record["evidence_type"], record["evidence_type"]))}'
                f'{used_text}{citation_text}</p>'
            )
            if record.get('quote'):
                parts.append(f'<blockquote>{_text(record["quote"])}</blockquote>')
            parts.append('</li>')
        parts.append('</ul>')
    return '<details id="appendix"><summary>附录</summary><div>' + ''.join(parts) + '</div></details>'


def compile_deck(deck: dict) -> str:
    """Render plain strings as text; only checked-in assets contribute executable code."""
    slides = deck['slides']
    if not slides:
        raise ValueError('A presentation needs at least one slide')
    css = (_ASSETS / 'deck.css').read_text(encoding='utf-8')
    script = (_ASSETS / 'deck.js').read_text(encoding='utf-8')
    title = _text(deck['title'])
    delivery = deck.get('delivery', {})
    include_notes = delivery.get('notes', True)
    include_appendix = delivery.get('appendix', True)
    body = ''.join(_slide(slide, i, include_notes) for i, slide in enumerate(slides))
    extra = _appendix(deck) if include_appendix else ''
    csp = (f"default-src 'none'; style-src 'sha256-{_hash(css)}'; script-src 'sha256-{_hash(script)}'; "
           "connect-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'")
    return (
        '<!doctype html><html lang="zh-CN" data-lazymind-technical-explainer '
        f'data-notes="{int(include_notes)}" data-appendix="{int(include_appendix)}"><head><meta charset="utf-8">'
        f'<meta http-equiv="Content-Security-Policy" content="{csp}">'
        '<meta name="viewport" content="width=device-width,initial-scale=1">'
        f'<title>{title}</title><style>{css}</style></head><body>'
        f'<header class="mast"><h1>{title}</h1><div class="utility">'
        '<button id="mode" type="button" aria-pressed="false">会后阅读</button></div></header>'
        f'<main>{body}{extra}</main><nav aria-label="演示控制">'
        '<button id="prev" type="button" aria-label="上一页" title="上一页（←）">←</button>'
        f'<output id="page-count" aria-live="polite">1 / {len(slides)}</output>'
        '<button id="next" type="button" aria-label="下一页" title="下一页（→）">→</button>'
        '<span class="nav-divider" aria-hidden="true"></span>'
        '<button id="step" type="button" title="下一步（空格）">下一步</button>'
        '<button id="reset" type="button">重置本页</button></nav>'
        f'<script>{script}</script></body></html>'
    )
