import json

import pytest
from bs4 import BeautifulSoup
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.service.topic_explainer.publishing import prepare_html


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


def test_formula_labels_in_html_svg_and_interactive_states():
    article = r'''<h1>Residual flow</h1><figure><svg>
    <text x="40" y="20" text-anchor="middle">发送 x_{l+1}，$\alpha^k$</text>
    <foreignObject x="0" y="25" width="100" height="60"><div>\(\frac{1}{2}\)</div></foreignObject>
    </svg><template id="next"><span>$H_{res}$</span></template>
    <figcaption>Cost $20 to $30.</figcaption></figure>'''
    soup = BeautifulSoup(prepare_html(article, '/work/a.html', lambda _: '')[1], 'html.parser')
    assert '发送 xl+1，αk' in soup.svg.get_text()
    assert [s['baseline-shift'] for s in soup.select('svg text tspan')] == ['sub', 'super']
    assert not soup.select('svg text math')
    assert soup.select_one('foreignobject div math mfrac')
    # A template's inert subtree has its own selector scope.
    assert soup.select_one('template#next').select_one('math msub')
    assert '$20 to $30' in soup.figcaption.text


def test_two_dimensional_svg_text_has_actionable_diagnostic():
    article = r'<h1>Test</h1><svg><text>\(\frac{1}{2}\)</text></svg>'
    with pytest.raises(ToolExecutionError, match='foreignObject'):
        prepare_html(article, '/work/a.html', lambda _: '')


def test_matrix_interaction_only_replaces_numeric_terms():
    spec = {'type': 'matrix', 'operation': 'matmul', 'output': r'\(H_{res}\)',
            'inputs': [{'name': 'X', 'values': [[1]]}, {'name': 'Y', 'values': [[2, 3]]}]}
    soup = render(spec)
    assert soup.select_one('output > math msub')
    assert soup.select_one('output > [data-calculation]').text == '[1, 1] = 1 × 2 = 2'
    assert soup.select('[data-formula]')[1]['data-formula'] == '[1, 2] = 1 × 3 = 3'
