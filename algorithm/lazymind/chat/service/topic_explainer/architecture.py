"""Compile named views of an authored computation graph into self-contained paper figures."""
from collections import defaultdict
from dataclasses import dataclass
from graphlib import CycleError, TopologicalSorter
from html import escape
from itertools import zip_longest
from pathlib import PurePosixPath
from typing import Annotated, Literal
import json
import unicodedata

from bs4 import BeautifulSoup
from lazyllm.tools.agent import ToolExecutionError
from pydantic import BaseModel, ConfigDict, Field, StringConstraints, ValidationError

from .basic_figures import add_assets, render_basic
from .math_rendering import label_tokens


Key = Annotated[str, StringConstraints(pattern=r'^[a-zA-Z][a-zA-Z0-9_-]{0,63}$')]
Label = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=96)]
Kind = Literal['data', 'route', 'weight', 'residual', 'gradient']


class Spec(BaseModel):
    model_config = ConfigDict(extra='forbid', populate_by_name=True)


class Node(Spec):
    label: Label
    detail: Label | None = None
    kind: Literal['module', 'tensor', 'operator'] = 'module'
    inputs: list[Key] = Field(default_factory=list, max_length=16)


class Edge(Spec):
    source: Key = Field(alias='from')
    target: Key = Field(alias='to')
    label: Label
    kind: Kind = 'data'
    port: Key | None = None


class View(Spec):
    title: Label
    rows: list[list[Key | None]] | None = Field(default=None, min_length=1, max_length=32)
    nodes: list[Key] | None = Field(default=None, min_length=1, max_length=128)
    edges: list[Key] | None = None
    focus: list[Key] = Field(default_factory=list)
    detail_of: Key | None = None


class Graph(Spec):
    nodes: dict[Key, Node] = Field(min_length=1, max_length=128)
    edges: dict[Key, Edge] = Field(max_length=256)
    views: dict[Key, View] = Field(min_length=1, max_length=32)


# Color is supplemented by stroke patterns; roles remain distinguishable in print.
INK = {'data': ('#425368', ''), 'route': ('#175d83', '5 3'), 'weight': ('#79518b', '2 3'),
       'residual': ('#336b5b', '8 3'), 'gradient': ('#97551e', '8 3 2 3')}
FILL = {'tensor': '#f0f5fa', 'module': '#ffffff', 'operator': '#edf6f2'}


def units(text):
    return sum(1 if unicodedata.east_asian_width(c) in ('W', 'F') else 0.6 for c in text)


def wrap(text, width):
    lines, line = [], []
    for token in label_tokens(text):
        if line and (token == '\n' or units(''.join(line) + token) > width):
            # Split on a real space between words, never inside a TeX group.
            split = max((i for i, part in enumerate(line) if part == ' '), default=0)
            if token != '\n' and token != ' ' and units(''.join(line[:split])) > width / 2:
                lines.append(''.join(line[:split]).strip())
                line = line[split + 1:]
            else:
                lines.append(''.join(line).strip())
                line = []
        if token != '\n':
            line.append(token)
    if ''.join(line).strip():
        lines.append(''.join(line).strip())
    return lines


@dataclass
class Panel:
    view: View
    position: dict
    edges: dict
    events: dict
    bypass: dict


def infer_rows(graph, views):
    """Layer by data dependency. Paired variants share slots for corresponding stages."""
    selections, dependencies = [], defaultdict(set)
    for view in views:
        if view.edges is not None and set(view.edges) - graph.edges.keys():
            raise ValueError(f'{view.title}: unknown selected edge.')
        edges = graph.edges if view.edges is None else {k: graph.edges[k] for k in view.edges}
        if view.nodes is not None:
            visible = set(view.nodes)
        elif view.edges is not None:
            visible = {k for e in edges.values() for k in (e.source, e.target)}
        else:
            visible = set(graph.nodes)
        if not visible or visible - graph.nodes.keys():
            raise ValueError(f'{view.title}: select existing nodes or edges.')
        selections.append(visible)
        for key in visible:
            dependencies.setdefault(key, set())
        for edge in edges.values():
            if edge.source in visible and edge.target in visible:
                dependencies[edge.target].add(edge.source)
    try:
        ranks = {}
        for key in TopologicalSorter(dependencies).static_order():
            ranks[key] = max((ranks[p] + 1 for p in dependencies[key]), default=0)
    except CycleError as exc:
        raise ValueError('The selected edges form a cycle. Show successive states or use custom SVG.') from exc
    rows = [[] for _ in views]
    for rank in range(max(ranks.values()) + 1):
        stage = [k for k in graph.nodes if ranks.get(k) == rank]
        shared = [k for k in stage if all(k in selection for selection in selections)]
        alternatives = [[k for k in stage if k in selection and k not in shared] for selection in selections]
        slots = list(zip_longest(*alternatives))
        for i, result in enumerate(rows):
            result.append(shared + [slot[i] for slot in slots])
    return [v.model_copy(update={'rows': r}) for v, r in zip(views, rows)]


def panel(graph, view):
    positions = {}
    for row, cells in enumerate(view.rows):
        if len(cells) > 12:
            raise ValueError('Use at most 12 node slots per row; split a wide graph into local views.')
        for col, key in enumerate(cells):
            if key is None:
                continue
            if key not in graph.nodes or key in positions:
                raise ValueError(f'{view.title}: unknown or repeated node {key}.')
            positions[key] = (row, col - (len(cells) - 1) / 2)
    if not positions or set(view.focus) - positions.keys():
        raise ValueError(f'{view.title}: include visible nodes and use visible focus IDs.')
    if view.detail_of and view.detail_of not in graph.nodes:
        raise ValueError(f'{view.title}: unknown detail_of node {view.detail_of}.')
    edges = {k: e for k, e in graph.edges.items() if e.source in positions and e.target in positions}
    if view.edges is not None:
        if len(set(view.edges)) != len(view.edges) or set(view.edges) - edges.keys():
            raise ValueError(f'{view.title}: each selected edge needs two visible endpoints and a unique ID.')
        edges = {k: edges[k] for k in view.edges}
    ports = defaultdict(set)
    events, bypass = defaultdict(list), {}
    for key, edge in edges.items():
        start, end = positions[edge.source][0], positions[edge.target][0]
        if end <= start:
            raise ValueError(f'{view.title}: place {edge.target} below {edge.source} for edge {key}. '
                             'For a recurrence, show successive states or use custom SVG.')
        ports[edge.target].add(edge.port)
        events[start].append((key, 'leave'))
        if end > start + 1:
            bypass[key] = len(bypass)
            events[end - 1].append((key, 'arrive'))
    for key in positions:
        missing = set(graph.nodes[key].inputs) - ports[key]
        if missing:
            raise ValueError(f'{view.title}: {key} lacks incoming port(s) {", ".join(sorted(missing))}.')
    return Panel(view, positions, edges, events, bypass)


def text_at(x, y, text, *, size=15, anchor='middle', color='#20344a', weight=450, halo=False):
    outline = ' stroke="white" stroke-width="4" stroke-linejoin="round" paint-order="stroke"' if halo else ''
    return (f'<text x="{x:g}" y="{y:g}" text-anchor="{anchor}" font-size="{size}" '
            f'font-weight="{weight}" fill="{color}"{outline}>{escape(text)}</text>')


def metrics(graph, panels):
    rows = max(len(p.view.rows) for p in panels)
    heights, gaps = [48] * rows, [0] * rows
    extent = 0
    for p in panels:
        for key, (row, col) in p.position.items():
            node = graph.nodes[key]
            height = 18 + 20 * len(wrap(node.label, 9)) + 16 * len(wrap(node.detail, 11))
            heights[row] = max(heights[row], height)
            extent = max(extent, abs(col))
        for row, events in p.events.items():
            gaps[row] = max(gaps[row], sum(track_height(p.edges[k], phase) for k, phase in events))
    top, y = [], 12
    for height, gap in zip(heights, gaps):
        top.append(y)
        y += height + gap + 24
    center = 92 + 184 * extent
    # Right margin accommodates labels on vertical wires and long residual paths.
    right = center + 184 * extent + 88
    width = right + max(104, 24 + max(len(p.bypass) for p in panels) * 14)
    return center, right, width, top[-1] + heights[-1] + 12, heights, top


def track_height(edge, phase):
    return 12 if phase == 'arrive' else 12 + 15 * len(wrap(edge.label, 8))


def render_panel(graph, p, geometry, prefix, focus, zoom_anchor=None):
    center, right, width, height, heights, top = geometry
    coords = {k: (center + col * 184, top[row], heights[row]) for k, (row, col) in p.position.items()}
    out = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width:g} {height:g}" '
           f'width="{width:g}" role="img" aria-label="{escape(p.view.title, quote=True)}" '
           'font-family="system-ui,sans-serif"><title>' + escape(p.view.title) + '</title><desc>']
    out.append(escape(' · '.join(f'{graph.nodes[e.source].label} → {graph.nodes[e.target].label} ({e.label})'
                                 for e in p.edges.values())) + '</desc><defs>')
    for kind in sorted({e.kind for e in p.edges.values()}):
        color = INK[kind][0]
        out.append(f'<marker id="{prefix}-{kind}" viewBox="0 0 8 8" refX="8" refY="4" '
                   f'markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0 L8 4 L0 8 z" fill="{color}"/>'
                   '</marker>')
    out.append('</defs>')
    tracks = {}
    for row, events in p.events.items():
        y = top[row] + heights[row] + 7
        # Outgoing bypasses leave the node corridor before returning wires enter
        # it. Ordering by graph declaration can otherwise superimpose two signals.
        for k, phase in sorted(events, key=lambda event: event[1] == 'arrive'):
            y += track_height(p.edges[k], phase)
            tracks[k, phase] = y
    incoming, outgoing = defaultdict(list), defaultdict(list)
    for k, e in p.edges.items():
        outgoing[e.source].append(k)
        incoming[e.target].append(k)

    # Allocate ports in spatial order. In particular, a bypass wire enters from
    # the right; sharing its vertical segment with a router signal is misleading.
    for keys in incoming.values():
        keys.sort(key=lambda k: right + p.bypass[k] * 14 if k in p.bypass else coords[p.edges[k].source][0])
    for keys in outgoing.values():
        keys.sort(key=lambda k: right + p.bypass[k] * 14 if k in p.bypass else coords[p.edges[k].target][0])

    def port_x(node, group, key):
        keys = group[node]
        return coords[node][0] + (keys.index(key) - (len(keys) - 1) / 2) * min(20, 116 / len(keys))

    labels = []
    for k, e in p.edges.items():
        x1, x2 = port_x(e.source, outgoing, k), port_x(e.target, incoming, k)
        y1, y2 = coords[e.source][1] + coords[e.source][2], coords[e.target][1]
        mid = tracks[k, 'leave']
        end_x = right + p.bypass[k] * 14 if k in p.bypass else x2
        path = f'M{x1:g} {y1:g} V{mid:g} H{end_x:g}'
        if k in p.bypass:
            path += f' V{tracks[k, "arrive"]:g} H{x2:g}'
        color, dash = INK[e.kind]
        out.append(f'<path data-edge="{k}" d="{path} V{y2:g}" fill="none" stroke="{color}" '
                   f'stroke-width="1.6" stroke-dasharray="{dash or "none"}" marker-end="url(#{prefix}-{e.kind})"/>')
        lines = wrap(e.label, 8)
        for i, line in enumerate(lines):
            label = text_at(min(x1, end_x) + 7, mid - 5 - 15 * (len(lines) - i - 1), line,
                            size=13, anchor='start', color=color, halo=True)
            labels.append(f'<g data-edge-label="{k}">{label}</g>')
    out.extend(labels)
    for key, (x, y, h) in coords.items():
        node = graph.nodes[key]
        if key == zoom_anchor and not any(yy == y and xx > x for xx, yy, _ in coords.values()):
            cy = y + h / 2
            out.append(f'<path d="M{x + 78:g} {cy:g} H{width - 14:g}" stroke="#43859a" '
                       f'stroke-dasharray="2 3"/><circle cx="{width - 12:g}" cy="{cy:g}" r="3" fill="#43859a"/>')
        stroke = '#225f77' if key in focus else '#8093a0'
        fill = '#dfedf2' if key in focus else FILL[node.kind]
        out.append(f'<g data-node="{key}"><rect x="{x - 78:g}" y="{y:g}" width="156" height="{h:g}" '
                   f'rx="{h / 2 if node.kind == "tensor" else 5:g}" fill="{fill}" stroke="{stroke}" '
                   f'stroke-width="{2 if key in focus else 1.2}"/>')
        main, detail = wrap(node.label, 9), wrap(node.detail, 11)
        base = y + (h - len(main) * 20 - len(detail) * 16) / 2 + 15
        for i, line in enumerate(main):
            out.append(text_at(x, base + i * 20, line, weight=620))
        for i, line in enumerate(detail):
            out.append(text_at(x, base + len(main) * 20 + i * 16, line, size=12, color='#435e71'))
        out.append('</g>')
    return ''.join(out) + '</svg>'


CSS = """
figure[data-lm-paper-figure] {margin:2rem 0; color:#20344a}
.lm-paper-panels {display:flex;align-items:flex-start;gap:1rem;overflow-x:auto;
                  border-block:1px solid #c8d4dc;padding:1rem 0;background:white}
.lm-paper-panel {flex:1 1 0;min-width:0;text-align:center}
.lm-paper-panel strong {display:block;font:600 15px/1.5 system-ui,sans-serif;margin-bottom:8px}
.lm-paper-panel svg {display:block;height:auto;margin:auto;max-width:100%}
figure[data-lm-paper-figure="zoom"] .lm-paper-panel + .lm-paper-panel {border-inline-start:1px dotted #8aaab7}
figure[data-lm-paper-figure="zoom"] .lm-paper-panel + .lm-paper-panel strong {color:#225f77}
figure[data-lm-paper-figure] figcaption {margin-top:.55rem}
@media print {.lm-paper-panels {overflow:visible} figure[data-lm-paper-figure] {break-inside:avoid}}
"""


def compile_figures(soup, path, read_file):
    figures = soup.select('figure[data-lm-diagram]')
    if not figures:
        return
    graphs = {}
    needs_assets = False
    used_ids = {t['id'] for t in soup.find_all(id=True)}
    for i, figure in enumerate(figures, 1):
        ref = figure['data-lm-diagram']
        try:
            file = PurePosixPath(path).parent / ref
            if '..' in file.parts or not file.is_relative_to('/work') or file.suffix != '.json':
                raise ValueError('Use a workspace-local .json graph under /work.')
            if file not in graphs:
                data = json.loads(read_file(str(file)))
                if isinstance(data, dict) and 'type' in data:
                    graphs[file] = data
                else:
                    graphs[file] = Graph.model_validate(data)
            graph = graphs[file]
            if isinstance(graph, dict):
                zh = not soup.html or soup.html.get('lang', 'zh').lower().startswith('zh')
                render_basic(graph, figure, zh)
                needs_assets = True
                continue
            for key, e in graph.edges.items():
                if {e.source, e.target} - graph.nodes.keys():
                    raise ValueError(f'Edge {key} refers to an unknown node.')
            names = figure.get('data-views', '').split()
            if len(names) not in (1, 2) or len(names) != len(set(names)) or set(names) - graph.views.keys():
                raise ValueError('data-views must name one or two distinct views in the graph.')
            mode = figure.get('data-layout', 'flow' if len(names) == 1 else 'compare')
            if (mode, len(names)) not in {('flow', 1), ('compare', 2), ('zoom', 2)}:
                raise ValueError('Use flow with one view, or compare/zoom with two views.')
            views = [graph.views[n] for n in names]
            if any(v.rows is not None and v.nodes is not None for v in views):
                raise ValueError('Choose either nodes for automatic layout or rows for explicit stages.')
            if mode == 'compare' and all(v.rows is None for v in views):
                views = infer_rows(graph, views)
            else:
                views = [infer_rows(graph, [v])[0] if v.rows is None else v for v in views]
            panels = [panel(graph, v) for v in views]
            zoom = panels[-1].view.detail_of if mode == 'zoom' else None
            if mode == 'zoom' and zoom not in panels[0].position:
                raise ValueError('The detail view needs detail_of naming a node in the overview.')
            if mode == 'compare':
                a, b = panels
                for key in a.position.keys() & b.position.keys():
                    if a.position[key] != b.position[key]:
                        raise ValueError(f'Align shared node {key} in both views; use [] rows or null slots.')
            shared = metrics(graph, panels) if mode == 'compare' else None
            container = soup.new_tag('div', attrs={'class': 'lm-paper-panels'})
            for j, p in enumerate(panels):
                prefix = f'lm-paper-{i}-{j}'
                kinds = {e.kind for e in p.edges.values()}
                while any(f'{prefix}-{kind}' in used_ids for kind in kinds):
                    prefix += '-x'
                used_ids.update(f'{prefix}-{kind}' for kind in kinds)
                focus = set(p.view.focus)
                if zoom and j == 0:
                    focus.add(zoom)
                geometry = shared or metrics(graph, [p])
                markup = render_panel(graph, p, geometry, prefix, focus, zoom if j == 0 else None)
                block = soup.new_tag('div', attrs={'class': 'lm-paper-panel'})
                title = soup.new_tag('strong')
                title.string = p.view.title
                block.append(title)
                block.append(BeautifulSoup(markup, 'html.parser').svg)
                # Preserve a legible type size for wide graphs in a narrow article column.
                block['style'] = f'min-width:{int(geometry[2] * .82)}px'
                container.append(block)
            figure.insert(0, container)
            if mode == 'flow' and len(panels[0].edges) > 1:
                zh = not soup.html or soup.html.get('lang', 'zh').lower().startswith('zh')
                label = soup.new_tag('label', attrs={'class': 'lm-trace'})
                label.append('追踪连线 ' if zh else 'Trace a connection ')
                select = soup.new_tag('select')
                option = soup.new_tag('option', value='')
                option.string = '显示全部' if zh else 'Show all'
                select.append(option)
                for key, edge in panels[0].edges.items():
                    option = soup.new_tag('option', value=key, attrs={
                        'data-source': edge.source, 'data-target': edge.target})
                    option.string = f'{graph.nodes[edge.source].label} → {graph.nodes[edge.target].label} · {edge.label}'
                    select.append(option)
                label.append(select)
                container.insert_before(label)
                needs_assets = True
            figure['data-lm-paper-figure'] = mode
            del figure['data-lm-diagram']
        except ValidationError as exc:
            issue = exc.errors(include_input=False, include_url=False)[0]
            field = '.'.join(map(str, issue['loc']))
            raise ToolExecutionError(f'Figure {i} ({ref}), {field}: {issue["msg"]}') from exc
        except ValueError as exc:
            raise ToolExecutionError(f'Figure {i} ({ref}): {exc}') from exc
    if needs_assets:
        add_assets(soup)
    style = soup.new_tag('style')
    style.string = CSS
    (soup.head or soup).append(style)
