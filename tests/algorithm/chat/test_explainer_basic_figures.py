import json

import pytest
from bs4 import BeautifulSoup
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.service.knowledge_explainer.publishing import prepare_html


def render(spec):
    article = '<h1>Example</h1><figure data-lm-diagram="fig.json"><figcaption>Trace</figcaption></figure>'
    return BeautifulSoup(prepare_html(article, '/work/example.html', lambda _: json.dumps(spec))[1], 'html.parser')


def test_rectangular_matrix_derives_default_and_all_selectable_cells():
    spec = {'type': 'matrix', 'operation': 'matmul', 'output': 'Z', 'focus': [0, 1],
            'inputs': [{'name': 'X', 'values': [[2, -1, 0.5]]}, {'name': 'Y', 'values': [[2, 3], [4, 5], [0, 2]]}]}
    soup = render(spec)
    assert [b.text for b in soup.select('[data-formula]')] == ['0', '2']
    assert soup.output.text == 'Z[1, 2] = 2 × 3 + (-1) × 5 + 0.5 × 2 = 2'
    assert soup.select_one('[aria-pressed=true]').text == '2'
    spec['inputs'][0]['values'] = [[2, 3]]
    with pytest.raises(ToolExecutionError, match='Columns'):
        render(spec)


def test_order_only_timeline_preserves_dependencies_without_time_axis():
    spec = {'type': 'timeline', 'events': {'use': {'label': 'Use', 'lane': 'GPU', 'after': ['load']},
                                           'load': {'label': 'Read', 'lane': 'DMA'}}}
    soup = render(spec)
    assert [e['data-event'] for e in soup.select('[data-event]')] == ['load', 'use']
    assert not soup.select('.lm-axis,.lm-track')
    spec['events']['load']['after'] = ['use']
    with pytest.raises(ToolExecutionError, match='cycle'):
        render(spec)


def test_timed_dependency_rejects_early_consumer():
    with pytest.raises(ToolExecutionError, match='starts before'):
        render({'type': 'timeline', 'unit': 'ms', 'events': {
            'a': {'label': 'A', 'lane': 'producer', 'start': 0, 'end': 3},
            'b': {'label': 'B', 'lane': 'consumer', 'start': 2, 'end': 4, 'after': ['a']}}})


def test_amounts_preserve_shared_scale_and_component_order():
    spec = {'type': 'amounts', 'unit': 'MiB', 'rows': {'A': {'base': 60, 'temp': 40}, 'B': {'temp': 0, 'base': 60}}}
    soup = render(spec)
    assert [b.text for b in soup.select('.lm-amount > b')] == ['100 MiB', '60 MiB']
    assert [s['style'].split('width:')[1] for s in soup.select('.lm-bar i')] == ['60%', '40%', '60%', '0%']
    del spec['rows']['B']['temp']
    with pytest.raises(ToolExecutionError, match='same nonnegative components'):
        render(spec)
