"""Render worked numeric examples from local JSON. All geometry follows from the values."""
from decimal import Decimal
from graphlib import CycleError, TopologicalSorter
import json
from html import escape
from pathlib import Path
from typing import Annotated, Literal

from bs4 import BeautifulSoup
from pydantic import BaseModel, ConfigDict, Field, StringConstraints


Label = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=96)]
Number = Annotated[float, Field(strict=True, allow_inf_nan=False, ge=-1e12, le=1e12)]
Row = Annotated[list[Number], Field(min_length=1, max_length=12)]
Grid = Annotated[list[Row], Field(min_length=1, max_length=12)]


class Spec(BaseModel):
    model_config = ConfigDict(extra='forbid')


class Operand(Spec):
    name: Label
    values: Grid


class Matrix(Spec):
    type: Literal['matrix']
    operation: Literal['matmul']
    inputs: tuple[Operand, Operand]
    output: Label
    focus: tuple[int, int] = (0, 0)


class Event(Spec):
    label: Label
    lane: Label
    after: list[Label] = Field(default_factory=list)
    start: Number | None = None
    end: Number | None = None


class Timeline(Spec):
    type: Literal['timeline']
    unit: Label | None = None
    events: dict[Label, Event] = Field(min_length=1, max_length=64)


class Amounts(Spec):
    type: Literal['amounts']
    unit: Label
    rows: dict[Label, dict[Label, Number]] = Field(min_length=1, max_length=32)


def decimal(value):
    return Decimal(str(value))


def number(value):
    s = format(value, 'f')
    return s.rstrip('0').rstrip('.') if '.' in s else s


def matrix(spec, zh):
    left, right = spec.inputs
    a_name, a = left.name, left.values
    b_name, b = right.name, right.values
    for grid in (a, b):
        if len({len(row) for row in grid}) != 1:
            raise ValueError('Each matrix must have equal-length rows.')
    if len(a[0]) != len(b):
        raise ValueError('Columns of the first matrix must equal rows of the second.')
    if len({spec.output, a_name, b_name}) != 3:
        raise ValueError('Give both inputs and the output distinct names.')
    row, col = spec.focus
    if not (0 <= row < len(a) and 0 <= col < len(b[0])):
        raise ValueError('focus must be a zero-based output cell.')
    a = [[decimal(x) for x in r] for r in a]
    b = [[decimal(x) for x in r] for r in b]
    c = [[sum(x * y for x, y in zip(r, s)) for s in zip(*b)] for r in a]

    def calculation(i, j):
        def operand(x):
            return '(' + number(x) + ')' if x < 0 else number(x)
        terms = [f'{operand(x)} × {operand(y)}' for x, y in zip(a[i], (r[j] for r in b))]
        return f'[{i + 1}, {j + 1}] = ' + ' + '.join(terms) + ' = ' + number(c[i][j])

    grids = []
    for role, name, values in [('a', a_name, a), ('b', b_name, b), ('c', spec.output, c)]:
        rows = []
        for i, items in enumerate(values):
            cells = []
            for j, value in enumerate(items):
                active = {'a': i == row, 'b': j == col, 'c': (i, j) == (row, col)}[role]
                attr = ' class="lm-selected"' if active else ''
                content = number(value)
                if role == 'c':
                    content = (f'<button type="button" data-formula="{calculation(i, j)}" '
                               f'aria-label="{escape(name)}[{i + 1}, {j + 1}] = {content}" '
                               f'aria-pressed="{str(active).lower()}">{content}</button>')
                cells.append(f'<td data-i="{i}" data-j="{j}"{attr}>{content}</td>')
            rows.append('<tr>' + ''.join(cells) + '</tr>')
        grids.append(f'<table data-grid="{role}"><caption>{escape(name)} <small>{len(values)} × '
                     f'{len(values[0])}</small></caption><tbody>{"".join(rows)}</tbody></table>')
    hint = ('点选输出矩阵中的数，查看它对应的行、列和乘积。' if zh else
            'Select an output cell to trace its row and column.')
    return (f'<div class="lm-grids">{grids[0]}<b>×</b>{grids[1]}<b>=</b>{grids[2]}</div>'
            f'<output aria-live="polite">{escape(spec.output)}'
            f'<span data-calculation>{calculation(row, col)}</span></output><small>{hint}</small>')


def timeline(spec, zh):
    events = spec.events
    sorter = TopologicalSorter()
    for key, e in events.items():
        if set(e.after) - events.keys():
            raise ValueError(f'{key}: unknown event in after.')
        sorter.add(key, *e.after)
        if spec.unit is None and (e.start is not None or e.end is not None):
            raise ValueError('Timed events require a common unit.')
        if spec.unit and (e.start is None or e.end is None or not 0 <= e.start < e.end):
            raise ValueError(f'{key}: expected 0 <= start < end.')
    try:
        order = list(sorter.static_order())
    except CycleError as exc:
        raise ValueError('Timeline dependencies contain a cycle.') from exc
    scale = max(e.end for e in events.values()) if spec.unit else None
    unit = escape(spec.unit or '')
    if scale:
        order.sort(key=lambda k: events[k].start)
    rows = []
    for key in order:
        e = events[key]
        deps = [events[parent] for parent in e.after]
        if scale and any(parent.end > e.start for parent in deps):
            raise ValueError(f'{key}: starts before a dependency ends.')
        label = escape(e.label)
        separator = '、' if zh else ', '
        info = separator.join(escape(parent.label) for parent in deps)
        if info:
            info = ('等待 ' if zh else 'Waits for ') + info
        else:
            info = '无前置依赖' if zh else 'No prerequisite'
        track = ''
        if scale:
            track = (f'<div class="lm-track"><i style="left:{100 * e.start / scale:.8g}%;'
                     f'width:{100 * (e.end - e.start) / scale:.8g}%"></i></div>'
                     f'<span class="lm-range">{number(decimal(e.start))}–{number(decimal(e.end))} {unit}</span>')
        dependencies = escape(json.dumps(e.after), quote=True)
        rows.append(f'<div class="lm-event" data-event="{escape(key)}" data-after="{dependencies}">'
                    f'<button type="button" aria-pressed="false"><small>{escape(e.lane)}</small>'
                    f'<strong>{label}</strong></button>'
                    f'{track}<span class="lm-deps">{info}</span></div>')
    axis = ''
    if scale:
        ticks = [number(decimal(scale) * i / 4) for i in range(5)]
        ticks[-1] += ' ' + unit
        axis = '<div class="lm-event lm-axis"><span></span><div>' + ''.join(
            f'<span>{tick}</span>' for tick in ticks) + '</div></div>'
    hint = ('点选事件可查看它的直接前置依赖。' if zh else
            'Select an event to highlight its direct prerequisites.')
    return axis + ''.join(rows) + f'<small>{hint}</small>'


COLORS = ['#316d82', '#b46b2b', '#666099', '#43816b', '#946379', '#737944']


def amounts(spec, zh):
    parts = list(next(iter(spec.rows.values())))
    if not 1 <= len(parts) <= len(COLORS):
        raise ValueError('Use one to six additive components.')
    totals = {}
    for label, values in spec.rows.items():
        if values.keys() != set(parts) or any(x < 0 for x in values.values()):
            raise ValueError('Every row must give the same nonnegative components, including explicit zeroes.')
        totals[label] = sum(decimal(x) for x in values.values())
    scale = max(totals.values()) or Decimal(1)
    blocks = []
    for label, values in spec.rows.items():
        segments, legend = [], []
        for i, part in enumerate(parts):
            value = decimal(values[part])
            segments.append(f'<i style="background:{COLORS[i]};width:{100 * value / scale:.8g}%"></i>')
            legend.append(f'<span><i style="background:{COLORS[i]}"></i>{escape(part)} '
                          f'<b>{number(value)}</b></span>')
        blocks.append(f'<div class="lm-amount"><strong>{escape(label)}</strong>'
                      f'<b>{number(totals[label])} {escape(spec.unit)}</b>'
                      f'<div class="lm-bar">{"".join(segments)}</div><div class="lm-key">{"".join(legend)}</div></div>')
    return ''.join(blocks)


_RENDERERS = {'matrix': (Matrix, matrix), 'timeline': (Timeline, timeline), 'amounts': (Amounts, amounts)}


def render_basic(data, figure, zh):
    kind = data.get('type')
    if not isinstance(kind, str) or kind not in _RENDERERS:
        raise ValueError('Expected type matrix, timeline or amounts.')
    model, render = _RENDERERS[kind]
    markup = render(model.model_validate(data), zh)
    figure.insert(0, BeautifulSoup(f'<div class="lm-basic" data-basic="{kind}">{markup}</div>', 'html.parser'))
    del figure['data-lm-diagram']


def add_assets(soup):
    for tag, ext in [('style', 'css'), ('script', 'js')]:
        if soup.find(tag, attrs={'data-lm-figure-asset': ext}) is not None:
            continue
        asset = soup.new_tag(tag, attrs={'data-lm-figure-asset': ext})
        asset.string = Path(__file__).with_name('basic_figures.' + ext).read_text(encoding='utf-8')
        (soup.head or soup).append(asset)
