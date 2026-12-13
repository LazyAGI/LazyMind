import pytest
from lazyllm.tools.agent import ToolExecutionError
from test_topic_explainer_workspace import workspace


def test_work_html_preview_uses_published_document_and_refreshes_after_asset_edit(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer import workspace as module
    w = workspace(tmp_path)
    w.write('/work/a.html', '<link rel="stylesheet" href="a.css"><h2>恢复</h2><figure id="flow">x → y</figure>')
    w.write('/work/a.css', 'figure{color:red}')
    calls = []

    def inspect(html, selector, question, priority, vision_model=None):
        calls.append((html, selector))
        return {'observation': '看到了输入和输出', 'clipped': False, 'viewport': [1440, 1000]}

    monkeypatch.setattr(module, 'inspect_work_html', inspect)
    first = w.view('/work/a.html', selector='#flow')
    assert first['source_kind'] == 'rendered_html_vision_observation'
    assert first['observation'] == '看到了输入和输出'
    assert 'figure{color:red}' in calls[0][0] and 'lm-reader' in calls[0][0]
    w.view('/work/a.html', selector='#flow')
    assert len(calls) == 1
    w.write('/work/a.css', 'figure{color:blue}')
    w.view('/work/a.html', selector='#flow')
    assert len(calls) == 2 and 'figure{color:blue}' in calls[1][0]
    with pytest.raises(ToolExecutionError):
        w.view('/work/a.html', page=1, selector='#flow')


def test_real_preview_bounds_region_and_blocks_network(tmp_path):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    output = tmp_path / 'preview.png'
    result = render_html('<figure id="flow" style="height:1800px">diagram</figure>'
                         '<script>fetch("http://127.0.0.1:8090/")</script>', '#flow', output)
    assert output.read_bytes().startswith(b'\x89PNG')
    assert result['clipped'] is True
    assert result['viewport'] == [1440, 1000]
    assert result['blocked_requests'] >= 1
    with pytest.raises(ToolExecutionError, match='selector'):
        render_html('<p>hello</p>', '#missing', tmp_path / 'missing.png')


def test_preview_timeout_terminates_authored_javascript(tmp_path):
    import time
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    start = time.monotonic()
    with pytest.raises(ToolExecutionError, match='HTML preview'):
        render_html('<p>blocked</p><script>while(true){}</script>', '', tmp_path / 'blocked.png')
    assert time.monotonic() - start < 30


def test_preview_preserves_worker_failure_for_diagnostics(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer.html_preview import render_html

    missing_browser = tmp_path / 'missing-chromium'
    monkeypatch.setenv('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE', str(missing_browser))
    with pytest.raises(ToolExecutionError, match='HTML preview failed') as error:
        render_html('<p>preview</p>', '', None)
    cause = error.value.__cause__
    assert isinstance(cause, RuntimeError)
    assert 'worker exited with code' in str(cause)
    assert 'missing-chromium' in str(cause)
    # Keep the internal browser diagnostic out of the user-facing tool message.
    assert 'missing-chromium' not in str(error.value)


def test_html_state_checks_runtime_readouts_without_vision(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer import sources

    monkeypatch.setattr(sources, '_visual_observation', lambda *_args, **_kwargs: pytest.fail('vision called'))
    w = workspace(tmp_path)
    source = (
        '<figure id="demo"><label>Size <input id="n" type="range" min="1" max="10" value="2"></label>'
        '<output id="result">Initial</output><svg><text x="5" y="18" id="label">Initial label</text>'
        '<text style="display:none">Hidden label</text></svg></figure>'
        '<script>document.querySelector("#n").addEventListener("input", e => {'
        'document.querySelector("#result").value = "Total " + (Number(e.target.value) * 4);'
        'document.querySelector("#label").textContent = "Groups " + e.target.value;'
        '});</script>'
    )
    w.write('/work/demo.html', source)
    result = w.view('/work/demo.html', selector='#demo', mode='state',
                    controls=[{'selector': '#n', 'value': 20}])
    assert result['source_kind'] == 'rendered_html_state'
    assert result['applied_controls'] == [{'selector': '#n', 'value': '10'}]
    assert 'Total 40' in result['observation']
    assert result['svg_labels'] == ['Groups 10']
    assert w.state['files']['/work/demo.html'] == source


def test_state_measures_rendered_dependency_positions_across_interaction(tmp_path):
    w = workspace(tmp_path)
    path = '/work/timeline.html'
    w.write(path, '<p id="outside">Outside</p><figure id="flow">'
            '<label><input id="bad" type="checkbox">Change</label>'
            '<svg width="400" height="100"><rect id="producer" x="10" y="10" width="90" height="20"/>'
            '<rect id="consumer" x="120" y="40" width="80" height="20"/></svg></figure>'
            '<script>document.querySelector("#bad").onchange = e => '
            'document.querySelector("#consumer").setAttribute("x", e.target.checked ? "80" : "120");</script>')
    options = dict(mode='state', selector='#flow', measure=['#producer', '#consumer', '#outside'])
    first = w.view(path, **options)['measurements']
    after = w.view(path, controls=[{'selector': '#bad', 'value': True}], **options)['measurements']
    assert first[1]['left'] > first[0]['right']
    assert after[1]['left'] < after[0]['right']
    assert after[2] == {'selector': '#outside', 'matches': 0}
    assert w.view(path, **options)['measurements'] == first


def test_state_reads_rendered_arrow_endpoints_and_marker_end(tmp_path):
    w = workspace(tmp_path)
    path = '/work/flow.html'
    w.write(path, '''<figure id="flow"><svg width="400" height="160" viewBox="0 0 400 160">
        <defs><marker id="head" markerWidth="5" markerHeight="5" refX="4" refY="2"
            orient="auto"><path d="M0,0 L5,2 L0,4z"/></marker></defs>
        <g transform="translate(5 10)">
        <rect id="first" x="10" y="20" width="90" height="20"/>
        <rect id="second" x="140" y="20" width="80" height="20"/>
        <line id="arrow" x1="100" y1="30" x2="140" y2="30" stroke="black" marker-end="url(#head)"/>
        <path id="reverse" d="M140,50 H100" stroke="black" marker-start="url(#head)"/>
        </g>
        </svg><figcaption>依赖关系</figcaption></figure>''')
    first, second, arrow, reverse = w.view(
        path, mode='state', selector='#flow', measure=['#first', '#second', '#arrow', '#reverse'],
    )['measurements']
    assert arrow['left'] == first['right']
    assert arrow['path']['start']['x'] == first['right']
    assert arrow['path']['end']['x'] == second['left']
    assert arrow['path']['start']['y'] == arrow['path']['end']['y']
    assert arrow['path']['marker_end_set'] is True
    assert arrow['path']['marker_start_set'] is False
    assert reverse['path']['start']['x'] == second['left']
    assert reverse['path']['end']['x'] == first['right']
    assert reverse['path']['marker_start_set'] is True
    assert reverse['path']['marker_end_set'] is False


def test_failed_vision_is_not_cached(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer import workspace as module
    w = workspace(tmp_path)
    w.write('/work/a.html', '<h2>机制</h2><figure>输入 → 输出</figure>')
    calls = []

    def inspect(*args, **kwargs):
        calls.append(True)
        if len(calls) == 1:
            raise ToolExecutionError('vision unavailable')
        return {'observation': '已恢复', 'clipped': False}

    monkeypatch.setattr(module, 'inspect_work_html', inspect)
    with pytest.raises(ToolExecutionError, match='vision unavailable'):
        w.view('/work/a.html')
    assert w.view('/work/a.html')['observation'] == '已恢复'
    assert len(calls) == 2


@pytest.mark.parametrize('selector,count', [('#missing', 0), ('figure', 2)])
def test_preview_reports_selector_match_count(tmp_path, selector, count):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    with pytest.raises(ToolExecutionError, match=f'selector matched {count} regions'):
        render_html('<figure id="first">A</figure><figure id="second">B</figure>',
                    selector, tmp_path / 'ambiguous.png')


def test_preview_selector_error_offers_bounded_unique_visible_regions(tmp_path):
    import json
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    html = ('<figure id="flow:one">A</figure><figure id="hidden" hidden>B</figure>'
            '<figure id="duplicate">C</figure><figure id="duplicate">D</figure>'
            + ''.join(f'<section id="part-{i}">Region</section>' for i in range(20)))
    with pytest.raises(ToolExecutionError) as error:
        render_html(html, '#missing', tmp_path / 'missing.png')
    message = str(error.value)
    assert 'selector matched 0 regions' in message
    choices = json.loads(message.split('Available region selectors: ', 1)[1])
    assert r'#flow\:one' in choices
    assert '#part-0' in choices and '#part-10' in choices
    assert len(choices) == 12
    assert '#part-11' not in choices
    assert '#hidden' not in choices and '#duplicate' not in choices
    # Returned escaped selector works directly, without a model guessing the id.
    assert render_html(html, choices[0], tmp_path / 'valid.png')['clipped'] is False


def test_preview_controls_run_callbacks_without_changing_initial_state(tmp_path):
    from PIL import Image
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    html = '''<input id="r" type="range" min="0" max="10" value="0">
    <select id="s"><option value="a">A</option><option value="b">B</option></select>
    <input id="c" type="checkbox">
    <div id="plot" style="width:100px;height:100px;background:red"></div>
    <script>function update(){document.querySelector('#plot').style.background=
      document.querySelector('#r').value==='10' && document.querySelector('#s').value==='b'
      && document.querySelector('#c').checked ? 'blue' : 'red';}
    document.addEventListener('input',update);document.addEventListener('change',update);</script>'''
    chosen = tmp_path / 'chosen.png'
    result = render_html(html, '#plot', chosen, controls=[
        {'selector': '#r', 'value': 10}, {'selector': '#s', 'value': 'b'},
        {'selector': '#c', 'value': True},
    ])
    assert Image.open(chosen).convert('RGB').getpixel((50, 50)) == (0, 0, 255)
    assert result['applied_controls'] == [
        {'selector': '#r', 'value': '10'}, {'selector': '#s', 'value': 'b'},
        {'selector': '#c', 'value': True},
    ]
    initial = tmp_path / 'initial.png'
    render_html(html, '#plot', initial)
    assert Image.open(initial).convert('RGB').getpixel((50, 50)) == (255, 0, 0)


def test_workspace_control_previews_are_isolated_cached_and_html_only(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer import workspace as module
    w = workspace(tmp_path)
    w.write('/work/a.html', '<h1>A</h1><input id="r" type="range" value="4">')
    w.publish('/work/a.html')
    before, pending = w._file('/work/a.html'), w.pending.copy()
    calls = []

    def inspect(*args, **kwargs):
        calls.append(kwargs.get('controls'))
        return {'observation': 'state', 'clipped': False}
    monkeypatch.setattr(module, 'inspect_work_html', inspect)
    for value in (1, 24, 1):
        w.view('/work/a.html', controls=[{'selector': '#r', 'value': value}])
    assert len(calls) == 2
    assert w._file('/work/a.html') == before and w.pending == pending
    with pytest.raises(ToolExecutionError, match='HTML'):
        w.view('/sources/image.png', controls=[{'selector': '#r', 'value': 1}])


@pytest.mark.parametrize('controls', [
    {}, [{'selector': '#r', 'value': float('nan')}],
    [{'selector': '#r', 'value': 'x' * 201}],
    [{'selector': '#r', 'value': 1, 'script': 'bad'}],
    [{'selector': '#r', 'value': 1}] * 9,
])
def test_preview_rejects_invalid_control_specifications(tmp_path, controls):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    with pytest.raises(ToolExecutionError, match='controls'):
        render_html('<input id="r">', '', tmp_path / 'bad.png', controls=controls)


@pytest.mark.parametrize('html,selector,value', [
    ('<input type="file" id="f">', '#f', 'file.txt'),
    ('<input id="x" disabled>', '#x', 'value'),
    ('<input><input>', 'input', 'value'),
    ('<input id="x" type="checkbox">', '#x', 'true'),
])
def test_preview_controls_reject_unsupported_or_ambiguous_targets(tmp_path, html, selector, value):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    with pytest.raises(ToolExecutionError, match='control 1'):
        render_html(html, '', tmp_path / 'bad-control.png', controls=[{'selector': selector, 'value': value}])


def test_preview_reports_browser_clamped_range_value(tmp_path):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    result = render_html('<input id="r" type="range" min="1" max="24" value="4">', '',
                         tmp_path / 'clamped.png', controls=[{'selector': '#r', 'value': 100}])
    assert result['applied_controls'] == [{'selector': '#r', 'value': '24'}]


@pytest.mark.parametrize('html,controls,expected', [
    ('<input type="radio" name="g" id="a"><input type="radio" name="g" id="b">',
     [{'selector': '#a', 'value': True}, {'selector': '#b', 'value': True}], [False, True]),
    ('<input type="range" id="a" min="0" max="10"><input id="b" oninput="document.querySelector(\'#a\').value=3">',
     [{'selector': '#a', 'value': 10}, {'selector': '#b', 'value': 'update'}], ['3', 'update']),
])
def test_preview_reports_final_values_after_interdependent_controls(tmp_path, html, controls, expected):
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    result = render_html(html, '', tmp_path / 'dependent.png', controls=controls)
    assert [item['value'] for item in result['applied_controls']] == expected


def test_preview_state_reports_svg_text_clipping_and_overlap_warnings():
    from lazymind.chat.service.topic_explainer.html_preview import render_html
    bad_html = '''
    <div id="fig">
      <svg width="200" height="80" viewBox="0 0 200 80">
        <text x="180" y="30" font-size="14">ClippedLongLabelText</text>
        <text x="20" y="55" font-size="14">FirstLabel</text>
        <text x="25" y="55" font-size="14">SecondLabel</text>
      </svg>
    </div>'''
    bad_res = render_html(bad_html, '#fig', None)
    warnings = bad_res.get('layout_warnings') or []
    assert any('clipped' in w for w in warnings), warnings
    assert any('overlap' in w for w in warnings), warnings

    clean_html = '''
    <div id="fig">
      <svg width="320" height="100" viewBox="0 0 320 100">
        <text x="20" y="30" font-size="14">TopLabel</text>
        <text x="20" y="75" font-size="14">BottomLabel</text>
      </svg>
    </div>'''
    clean_res = render_html(clean_html, '#fig', None)
    assert 'layout_warnings' not in clean_res


def test_preview_flags_raw_math_introduced_by_control_and_recognizes_typeset_state(tmp_path):
    w = workspace(tmp_path)
    path = '/work/states.html'
    w.write(path, r'''<figure id="fig"><select id="state"><option>original</option><option>raw</option>
      <option>fixed</option></select><output>Initial</output>
      <template id="next">\(\frac{1}{2}\)</template><code>\(source\)</code>
      <span hidden>\(hidden\)</span></figure>
      <script>document.querySelector('select').onchange = ev => {
        const out = document.querySelector('output');
        if (ev.target.value === 'raw') out.textContent = String.raw`\(\frac{1}{2}\)`;
        else out.replaceChildren(document.querySelector('#next').content.cloneNode(true));
      }</script>''')

    def inspect(value):
        return w.view(path, selector='#fig', mode='state', controls=[{'selector': '#state', 'value': value}])
    assert inspect('raw')['unrendered_math'] == [r'\(\frac{1}{2}\)']
    assert 'unrendered_math' not in inspect('fixed')
