import pytest
from lazyllm.tools.agent import ToolExecutionError
from test_explainer_workspace import workspace


def test_text_review_keeps_entire_prose_but_not_css_or_scripts(tmp_path):
    w = workspace(tmp_path)
    prose = '这是有意义的讲解。' * 6000
    w.write('/work/article.html', '<style>.private-style{color:red}</style><h2>机制</h2><p>'+prose+'</p><script>secretImplementation()</script>')
    offset, parts = 1, []
    while offset is not None:
        result = w.read('/work/article.html', offset=offset, view='text')
        parts.append(result['text'])
        offset = result['next_offset']
        if offset is not None:
            assert result['continue_with'] == {'path': '/work/article.html', 'offset': offset, 'view': 'text'}
    text = ''.join(parts)
    assert prose in text and '机制' in text
    assert 'private-style' not in text and 'secretImplementation' not in text
    assert '<style>' in w.read('/work/article.html')['text']


def test_text_review_cannot_bypass_source_authorization(tmp_path):
    w = workspace(tmp_path)
    with pytest.raises(ToolExecutionError):
        w.read('/sources/web/fr_private', view='text')
    w.write('/work/a.html','<p>hello</p>')
    with pytest.raises(ToolExecutionError):
        w.read('/work/a.html', view='unknown')
    with pytest.raises(ToolExecutionError):
        w.grep('/sources/web/fr_private', 'a', view='text')


def test_prose_review_keeps_formula_and_chart_labels_in_context(tmp_path):
    from lazymind.chat.engine.agent_runtime.compactors import compact_search_result

    w = workspace(tmp_path)
    path = '/work/bridge.html'
    w.write(path, r'''<main><h2>反向<strong>交接</strong></h2>
        <p>先收到<strong>宽梯度</strong>，再算出 \(g_f=H^{post} G\)。
        值就绪后，<a href="https://example.test">Combine</a> 才能启动。</p>
        <div class="equation">\[g_1+g_2=\frac{1}{2}\]</div><p>层间状态 x<sub>l+1</sub>；增益 0.8<sup>60</sup>。</p>
        <table><tr><th>操作</th><th>输入</th></tr><tr><td>Combine</td><td>局部梯度</td></tr></table>
        <figure><svg><text><tspan>向专家</tspan>分发</text></svg><figcaption>图注<strong>仍在</strong>。</figcaption></figure>
        <pre>for x in xs:
    handle(x)</pre></main>''')
    review = w.read(path, view='text')
    target = r'先收到宽梯度，再算出 \(g_f=H^{post} G\)。 值就绪后，Combine 才能启动。'
    assert target in review['text']
    assert '操作 | 输入\nCombine | 局部梯度' in review['text']
    assert '向专家分发\n图注仍在。' in review['text']
    assert 'for x in xs:\n    handle(x)' in review['text']
    assert 'x_{l+1}；增益 0.8^{60}' in review['text']
    result = w.grep(path, '宽梯度.*Combine', view='text')
    hit, = result['matches']
    assert w.read(path, view='text', offset=hit['text_offset'])['text'].startswith(target)
    compacted, _ = compact_search_result('grep', result)
    assert f"read(path={path!r}, offset={hit['text_offset']}, view='text')" in compacted
    w.write(path, '<h2>修改后</h2><p>新的宽梯度定义。</p>')
    assert not w.grep(path, '宽梯度.*Combine', view='text')['matches']
    assert w.read(path, view='text')['contents'][0]['title'] == '修改后'


def test_prose_review_shows_the_actual_published_contents(tmp_path):
    from bs4 import BeautifulSoup

    w = workspace(tmp_path)
    path = '/work/guide.html'
    lead = '在这一节中解释给读者看的正文。' * 400
    w.write(path, '<h1>流水线交接</h1><h2>残差写回</h2><figure><h3>图示</h3></figure>'
            f'<h3>前向发送</h3><p>{lead}</p><h3>反向<strong>梯度</strong></h3><p>梯度交接的内容。'
            '</p><h2>重计算</h2>')
    review = w.read(path, view='text')
    assert [{k: entry[k] for k in ('level', 'title')} for entry in review['contents']] == [
        {'level': 2, 'title': '残差写回'},
        {'level': 3, 'title': '前向发送'},
        {'level': 3, 'title': '反向 梯度'},
        {'level': 2, 'title': '重计算'},
    ]
    assert '图示' in review['text']
    for entry, title in zip(review['contents'], ['残差写回', '前向发送', '反向梯度', '重计算']):
        jumped = w.read(path, view='text', offset=entry['offset'])
        assert jumped['text'].split('\n')[0] == title
    reverse = review['contents'][2]
    assert reverse['offset'] > review['next_offset']
    assert w.read(path, view='text', offset=reverse['offset'])['text'].startswith('反向梯度\n梯度交接的内容。')
    w.publish(path)
    soup = BeautifulSoup(w.commit(), 'html.parser')
    actual = [link.get_text(' ', strip=True) for link in soup.select('#lm-reader [data-reader-link]')]
    assert actual == [entry['title'] for entry in review['contents']]


def test_prose_review_reaches_model_complete_through_runtime_compaction(tmp_path):
    import json
    from lazyllm.tools.agent import TOOL_OBSERVATION_KEY
    from lazymind.chat.engine.agent_runtime.compactors import compact_file_result
    from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor
    from lazymind.chat.service.knowledge_explainer.context import make_explainer_history_compactor
    w = workspace(tmp_path)
    prose = '输入状态决定下一步的计算。' * 2500
    w.write('/work/article.html', '<h2>推理</h2><p>' + prose + '</p>')
    compact = make_explainer_history_compactor(base_compactor=make_history_compactor(max_input_tokens=100_000))
    offset, visible = 1, []
    while offset is not None:
        value = w.read('/work/article.html', offset=offset, view='text')
        content = json.dumps(value, ensure_ascii=False)
        if value['next_offset'] is not None:
            compacted, _ = compact_file_result('read', content)
            assert f"read(path='/work/article.html', offset={value['next_offset']}, view='text')" in compacted
        history = [
            {'role': 'assistant', 'tool_calls': [{'id': 'review', 'type': 'function', 'function': {
                'name': 'read', 'arguments': json.dumps({'path': '/work/article.html', 'view': 'text', 'offset': offset})}}]},
            {'role': 'tool', 'name': 'read', 'tool_call_id': 'review', 'content': content,
             TOOL_OBSERVATION_KEY: {'version': 1, 'ok': True, 'value': value, 'error': ''}},
        ]
        state = {}
        compact([], 1, runtime_state=state)
        projected, _ = compact(history, 1, runtime_state=state)
        assert projected[-1]['content'] == content
        visible.append(value['text'])
        offset = value['next_offset']
    assert prose in ''.join(visible)


def test_authoring_source_reaches_real_profile_in_one_complete_window(tmp_path, monkeypatch):
    import json
    from unittest.mock import MagicMock
    from lazyllm.tools.agent import TOOL_OBSERVATION_KEY
    from lazymind.chat.engine.agent_runtime import executor as engine
    from lazymind.chat.engine.tools.file_resources.text_window import read_lines_window, split_logical_lines
    from lazymind.chat.service.knowledge_explainer import service
    w = workspace(tmp_path)
    source = '\n'.join(f'<p>第{i}层：' + '保存输入然后重新计算。' * 40 + '</p>' for i in range(20))
    w.write('/work/article.html', source)
    result = w.read('/work/article.html', limit=150)
    assert result['eof'] is True
    assert result['end_line'] == 20
    assert read_lines_window(split_logical_lines(source), limit=150)['eof'] is False
    constructor = MagicMock(return_value=MagicMock())
    monkeypatch.setattr(engine._agent_mod, 'ReactAgent', constructor)
    plan = service.build_plan(w.request, 'Explain', w)
    engine.AgentExecutor().create_agent('llm', plan)
    compact = constructor.call_args.kwargs['history_compactor']
    content = json.dumps(result, ensure_ascii=False)
    state = {}
    compact([], 1, runtime_state=state)
    prior, current = compact([{'role': 'tool', 'name': 'read', 'tool_call_id': 'review', 'content': content,
                              TOOL_OBSERVATION_KEY: {'version': 1, 'ok': True, 'value': result, 'error': ''}}],
                             1, runtime_state=state)
    assert (prior + current)[0]['content'] == content

