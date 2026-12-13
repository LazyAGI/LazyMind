import json

import pytest
from bs4 import BeautifulSoup
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.service.topic_explainer.publishing import prepare_html
from test_topic_explainer_workspace import workspace


RESOURCES = 'lazymind.chat.service.topic_explainer'
MOE = '<figure id="route" data-lm-diagram="moe.json" data-layout="zoom" data-views="overview routing">'
MHC = '<figure id="mix" data-lm-diagram="mhc.json" data-layout="compare" data-views="hc mhc">'
FLOW = '<figure id="flow" data-lm-diagram="moe.json" data-views="routing">'
CAPTION = '<figcaption>A labeled tensor path</figcaption></figure>'


def example(name):
    from importlib.resources import files
    return files(RESOURCES).joinpath('architecture_templates', name).read_text(encoding='utf-8')


def article(w, figures):
    w.write('/work/model/lesson.html', '<h1>Model architecture</h1>' + ''.join(f + CAPTION for f in figures))


def test_model_can_discover_read_and_search_templates_without_editing_them(tmp_path):
    w = workspace(tmp_path)
    root = '/templates/architecture'
    assert [e['path'] for e in w.listing('/templates')['entries']] == [root]
    files = {e['path'] for e in w.listing(root)['entries']}
    assert files == {f'{root}/{name}' for name in ['guide.md', 'moe.json', 'mhc.json']}
    guide = root + '/guide.md'
    assert w.read(guide, limit=1)['next_offset'] == 2
    assert w.grep(guide, 'detail_of')['matches']
    for path in [guide, root + '/../workspace.py', root + '/unknown']:
        with pytest.raises(ToolExecutionError):
            w.write(path, 'altered guide')
    with pytest.raises(ToolExecutionError):
        w.read(root + '/other/guide.md')


def test_multiple_views_embed_offline_and_recompute_after_graph_edit(tmp_path):
    w = workspace(tmp_path)
    path = '/work/model/lesson.html'
    article(w, [MOE, FLOW, MHC])
    for name in ('moe.json', 'mhc.json'):
        w.write('/work/model/' + name, example(name))
    assert '专家 E₃' in w.read(path, view='text')['text']
    w.edit('/work/model/moe.json', '专家 E₃', '第三位专家')
    assert '第三位专家' in w.read(path, view='text')['text']
    w.publish(path)
    html = w.commit()
    soup = BeautifulSoup(html, 'html.parser')
    assert len(soup.select('.lm-paper-panel svg')) == 5
    assert not soup.select('[data-lm-diagram], script[src], svg image')
    assert len({t['id'] for t in soup.select('[id]')}) == len(soup.select('[id]'))
    for panel in soup.select('.lm-paper-panel svg'):
        markers = {m['id'] for m in panel.select('marker[id]')}
        for arrow in panel.select('path[data-edge]'):
            assert arrow['marker-end'][5:-1] in markers
    assert soup.select_one('#route [data-edge=select]')['stroke-dasharray'] != 'none'
    assert soup.select_one('#route [data-edge=weights]')['stroke-dasharray'] != 'none'
    assert soup.select_one('#route [data-edge=value]')['stroke-dasharray'] == 'none'
    assert soup.select_one('#flow [data-node=second] text').text == '第三位专家'
    old, new = soup.select('#mix svg')
    assert old.get('viewbox') == new.get('viewbox')
    for key in ('input', 'mix', 'out'):
        assert old.select_one(f'[data-node={key}] rect').attrs == new.select_one(f'[data-node={key}] rect').attrs
    # Resuming from the exported HTML also works without the sidecar.
    assert prepare_html(html, path, lambda _: pytest.fail('unexpected sidecar access'))[1].count('data-node=') == (
        html.count('data-node='))


@pytest.mark.parametrize(('change', 'reason'), [
    (lambda g: g['edges'].pop('weights'), 'lacks incoming port'),
    (lambda g: g['edges']['score'].update(to='ghost'), 'unknown node'),
    (lambda g: g['views']['routing'].update(focus=['ghost']), 'focus'),
    (lambda g: g['views']['routing'].update(detail_of='first'), 'detail_of'),
    (lambda g: g['views']['routing']['rows'].reverse(), 'below'),
    (lambda g: g['nodes']['router'].update(HTML='<b>'), 'Extra inputs'),
])
def test_invalid_graph_has_repairable_diagnostic(tmp_path, change, reason):
    w = workspace(tmp_path)
    article(w, [MOE])
    g = json.loads(example('moe.json'))
    change(g)
    w.write('/work/model/moe.json', json.dumps(g))
    with pytest.raises(ToolExecutionError, match=reason):
        w.publish('/work/model/lesson.html')
    assert w.commit() is None


def test_comparison_rejects_misaligned_shared_node_and_local_path_escape(tmp_path):
    w = workspace(tmp_path)
    g = json.loads(example('mhc.json'))
    g['views']['mhc']['rows'][0].reverse()
    article(w, [MHC])
    w.write('/work/model/mhc.json', json.dumps(g))
    with pytest.raises(ToolExecutionError, match='Align shared node'):
        w.publish('/work/model/lesson.html')
    for ref in ('../../etc/graph.json', '/sources/graph.json', '//elsewhere/graph.json'):
        article(w, [MHC.replace('mhc.json', ref)])
        with pytest.raises(ToolExecutionError, match='workspace-local'):
            w.publish('/work/model/lesson.html')


def test_svg_escapes_authored_labels(tmp_path):
    w = workspace(tmp_path)
    article(w, [FLOW])
    g = json.loads(example('moe.json'))
    g['nodes']['router']['label'] = '<script>unsafe()</script>'
    w.write('/work/model/moe.json', json.dumps(g))
    w.publish('/work/model/lesson.html')
    soup = BeautifulSoup(w.commit(), 'html.parser')
    assert not soup.select('#flow script')
    assert '<script>' in soup.select_one('#flow [data-node=router]').get_text()


@pytest.mark.parametrize(('name', 'figure', 'selector'), [
    ('moe.json', MOE, '#route'), ('moe.json', FLOW, '#flow'), ('mhc.json', MHC, '#mix'),
])
def test_real_browser_layout_and_revised_preview(tmp_path, name, figure, selector):
    w = workspace(tmp_path)
    article(w, [figure])
    path = '/work/model/lesson.html'
    w.write('/work/model/' + name, example(name))
    state = w.view(path, mode='state', selector=selector)
    assert state['svg_labels'] and not state.get('layout_warnings')
    if selector == '#flow':
        w.edit('/work/model/moe.json', '隐藏状态', '输入张量')
        assert '输入张量' in w.view(path, mode='state', selector=selector)['svg_labels']


def test_inferred_comparison_aligns_variants_and_shared_nodes(tmp_path):
    w = workspace(tmp_path)
    article(w, [MHC])
    graph = json.loads(example('mhc.json'))
    for view in graph['views'].values():
        view['nodes'] = [k for row in view.pop('rows') for k in row if k]
    w.write('/work/model/mhc.json', json.dumps(graph))
    w.publish('/work/model/lesson.html')
    left, right = BeautifulSoup(w.commit(), 'html.parser').select('#mix svg')
    for a, b in [('mix', 'mix'), ('free', 'project')]:
        def xy(svg, key):
            rect = svg.select_one(f'[data-node={key}] rect')
            return rect['x'], rect['y']
        assert xy(left, a) == xy(right, b)


def test_automatic_layout_tracks_only_selected_edges_and_diagnoses_cycles(tmp_path):
    w = workspace(tmp_path)
    article(w, [FLOW])
    graph = json.loads(example('moe.json'))
    view = graph['views']['routing'] = {'title': 'Routing input', 'edges': ['score']}
    w.write('/work/model/moe.json', json.dumps(graph))
    w.publish('/work/model/lesson.html')
    soup = BeautifulSoup(w.commit(), 'html.parser')
    assert {g['data-node'] for g in soup.select('[data-node]')} == {'x', 'router'}
    graph['edges']['feedback'] = {'from': 'router', 'to': 'x', 'label': 'feedback'}
    view['edges'].append('feedback')
    w.write('/work/model/moe.json', json.dumps(graph))
    with pytest.raises(ToolExecutionError, match='cycle'):
        w.publish('/work/model/lesson.html')


def test_moe_signals_do_not_share_a_segment():
    import re
    from itertools import combinations

    html = prepare_html('<h1>Routing</h1>' + FLOW + CAPTION, '/work/article.html',
                        lambda _: example('moe.json'))[1]
    segments = []
    for edge in BeautifulSoup(html, 'html.parser').select('[data-edge]'):
        start, *steps = re.findall(r'([MHV])([\d.]+(?: [\d.]+)?)', edge['d'])
        x, y = map(float, start[1].split())
        for direction, value in steps:
            value = float(value)
            if direction == 'H':
                axis, interval, x = y, sorted((x, value)), value
            else:
                axis, interval, y = x, sorted((y, value)), value
            segments.append((edge['data-edge'], direction, axis, interval))
    for (a, d1, pos1, i1), (b, d2, pos2, i2) in combinations(segments, 2):
        if a != b and d1 == d2 and pos1 == pos2:
            assert min(i1[1], i2[1]) <= max(i1[0], i2[0]), (a, b)


def test_wrapped_graph_label_keeps_tex_in_one_svg_text_node():
    graph = {'nodes': {'mix': {'label': r'Residual state \(H_{\mathrm{res}}\)'}}, 'edges': {},
             'views': {'forward': {'title': 'Forward'}}}
    source = '<h1>Forward</h1><figure data-lm-diagram="graph.json" data-views="forward"></figure>'
    _, html = prepare_html(source, '/work/flow.html', lambda _: json.dumps(graph))
    soup = BeautifulSoup(html, 'html.parser')
    assert soup.select_one('[data-node="mix"] text tspan[baseline-shift=sub]').text == 'res'
