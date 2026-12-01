import json

import pytest
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.service.chat_request import ChatRequest
from lazymind.chat.service.knowledge_explainer.document import Document, DocumentStore
from lazymind.chat.service.knowledge_explainer.workspace import ExplainerWorkspace


def workspace(tmp_path, owner='alice', conversation='one'):
    request = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': owner, 'conversation_id': conversation})
    return ExplainerWorkspace(DocumentStore(tmp_path), owner, conversation, request)


def test_files_persist_and_edits_are_exact_and_isolated(tmp_path):
    w = workspace(tmp_path)
    w.write('/work/notes.txt', 'same\nsame\nend')
    with pytest.raises(ToolExecutionError, match='more than once'):
        w.edit('/work/notes.txt', 'same', 'changed')
    w.edit('/work/notes.txt', 'same', 'changed', replace_all=True)
    w.write('/work/notes.txt', '\nnext', append=True)
    assert 'changed\n2: changed' in workspace(tmp_path).read('/work/notes.txt')['text']
    assert workspace(tmp_path, owner='bob').listing('/work')['entries'] == []
    with pytest.raises(ToolExecutionError):
        w.write('/sources/attachment-1', 'bad')
    with pytest.raises(ToolExecutionError):
        w.write('/work/../../outside', 'bad')
    with pytest.raises(ToolExecutionError):
        w.edit('/work/notes.txt', 'missing', 'bad')


def test_source_directory_search_explains_how_to_find_fetched_content(tmp_path):
    w = workspace(tmp_path)
    with pytest.raises(ToolExecutionError, match=r"list\('/sources'\).*url_fetch"):
        w.grep('/sources', 'def flash_attn_varlen_func')


def test_html_change_counts_compare_saved_physical_lines(tmp_path):
    w = workspace(tmp_path)
    path = '/work/article.HTML'

    def counts(result):
        return result['lines_added'], result['lines_removed']

    assert counts(w.write(path, '开头\n原文\n末尾')) == (3, 0)
    assert counts(w.write(path, '补充\n另起一行', append=True)) == (2, 1)
    assert counts(w.edit(path, edits=[
        {'old_text': '文', 'new_text': '稿'},
        {'old_text': '原稿', 'new_text': '定稿'},
    ])) == (1, 1)
    assert counts(w.edit(path, '定稿', '定稿')) == (0, 0)
    assert counts(w.write(path, '')) == (0, 4)


def test_batch_edits_run_in_order_and_return_only_counts(tmp_path):
    from lazyllm.tools.agent import ToolManager
    w = workspace(tmp_path)
    w.write('/work/notes.txt', 'same same end')
    manager = ToolManager(w.tools())
    schema = next(t['function']['parameters'] for t in manager.tools_description
                  if t['function']['name'] == 'edit')
    assert schema['required'] == ['path']
    assert 'edits' in schema['properties']
    result = manager.tools_info['edit']({'path': '/work/notes.txt', 'edits': [
        {'old_text': 'same', 'new_text': '新', 'replace_all': True},
        {'old_text': '新 新', 'new_text': '完成'},
        {'old_text': ' end', 'new_text': ''},
    ]})
    assert result == {'path': '/work/notes.txt', 'bytes': 6, 'replacements': 4, 'edits': 3}
    assert workspace(tmp_path)._file('/work/notes.txt') == '完成'
    assert manager.tools_info['edit']({'path': '/work/notes.txt', 'old_text': '完成', 'new_text': 'done'}) == {
        'path': '/work/notes.txt', 'bytes': 4, 'replacements': 1}


@pytest.mark.parametrize('last_edit', [
    {'old_text': 'missing', 'new_text': 'bad'},
    {'old_text': 'same', 'new_text': 'bad'},
    {'old_text': '', 'new_text': 'bad'},
    {'old_text': 'end'},
    {'old_text': 'end', 'new_text': 42},
    {'old_text': 'end', 'new_text': 'bad', 'replace_all': 'false'},
    {'old_text': 'end', 'new_text': 'bad', 'path': '/work/other.txt'},
])
def test_failed_batch_preserves_disk_memory_and_pending_publication(tmp_path, last_edit):
    w = workspace(tmp_path)
    original = '<h1>same same end</h1>'
    w.write('/work/article.html', original)
    w.publish('/work/article.html')
    pending = w.pending.copy()
    w.changed = False
    with pytest.raises(ToolExecutionError, match='No edits were saved'):
        w.edit('/work/article.html', edits=[{'old_text': '<h1>', 'new_text': '<h2>'}, last_edit])
    assert w._file('/work/article.html') == original
    assert workspace(tmp_path)._file('/work/article.html') == original
    assert w.pending == pending
    assert not w.changed


def test_failed_exact_edit_points_to_unique_fragment_in_saved_source(tmp_path):
    w = workspace(tmp_path)
    path = '/work/article.html'
    original = '<h2>通信</h2>\n<p>保留先收到多路梯度这个条件。</p>\n<path d="M535,540 L535,556" stroke="#222"/>'
    w.write(path, original)
    with pytest.raises(ToolExecutionError, match=r"read\(path='/work/article.html', offset=3, view='source'\)"):
        w.edit(path, edits=[
            {'old_text': '通信', 'new_text': '前置条件'},
            {'old_text': '<path d="M535,540 L535,556" stroke="#888"/>', 'new_text': '<path/>'},
        ])
    assert w._file(path) == original


@pytest.mark.parametrize('arguments', [
    {'edits': []}, {'edits': {}}, {'edits': ['wrong']},
    {'old_text': 'end', 'new_text': 'x', 'edits': [{'old_text': 'end', 'new_text': 'y'}]},
])
def test_batch_rejects_invalid_or_mixed_modes_without_writing(tmp_path, arguments):
    w = workspace(tmp_path)
    w.write('/work/notes.txt', 'end')
    with pytest.raises(ToolExecutionError):
        w.edit('/work/notes.txt', **arguments)
    assert workspace(tmp_path)._file('/work/notes.txt') == 'end'


def test_regex_grep_and_read_continuations_preserve_long_text(tmp_path):
    w = workspace(tmp_path)
    content = '\n'.join(f'line {i}：解释为什么会这样。' * 30 for i in range(200))
    w.write('/work/article.txt', content)
    offset, text = 1, []
    while offset is not None:
        result = w.read('/work/article.txt', offset=offset)
        assert len(json.dumps(result, ensure_ascii=False).encode()) < 36 * 1024
        text.extend(line.split(': ', 1)[1] for line in result['text'].splitlines() if line[:1].isdigit())
        offset = result['next_offset']
    assert '\n'.join(text) == content
    matches = w.grep('/work/article.txt', r'line (1|2)：', context_lines=1)
    assert [x['line'] for x in matches['matches']] == [2, 3]
    with pytest.raises(ToolExecutionError, match='pattern'):
        w.grep('/work/article.txt', '[')


def test_publish_free_html_and_local_assets_without_section_schema(tmp_path):
    w = workspace(tmp_path)
    w.write('/work/theme.css', 'p { color: navy; }')
    w.write('/work/interaction.js', 'document.body.dataset.ready="yes";')
    w.write('/work/article.html', '<!doctype html><html><head><link rel="stylesheet" href="theme.css"></head>'
            '<body><article><h1>Example</h1><p>Opening</p><h2 id="why">Why</h2>'
            '<p>\\(x^2\\)</p><h2>How</h2><p>Answer</p></article>'
            '<script src="interaction.js"></script></body></html>')
    w.publish('/work/article.html', title='Example')
    html = w.commit()
    assert '<math ' in html and 'color: navy' in html and 'dataset.ready' in html
    assert 'href="#why"' in html and 'Reading' not in html
    assert 'data-section-key' not in html.split('<body>')[1].split('<script>')[0]
    assert 'Content-Security-Policy' in html
    assert 'notes' not in w.state and 'plan' not in w.manifest()
    assert {tool.__name__ for tool in w.tools()} == {
        'list', 'read', 'grep', 'write', 'edit', 'view_image', 'publish', 'url_fetch',
    }


def test_math_diagnostics_locate_multiple_unrenderable_formulas(tmp_path):
    w = workspace(tmp_path)
    path = '/work/article.html'
    doubled = r'\mathcal{H}^{\mathrm{post}}^{\top}\mathcal{F}'
    unsupported = r'\sqrt{x} + \madeup{x}'
    w.write(path, '<h2>写回</h2>'
            + rf'<p>\({doubled}\)</p><p>\({unsupported}\)</p><p>\({doubled}\)</p>')
    with pytest.raises(ToolExecutionError) as excinfo:
        w.publish(path)
    message = str(excinfo.value)
    assert 'DoubleSuperscriptsError' in message
    assert message.count(doubled) == 1
    assert unsupported in message
    assert w.pending is None


def test_publish_typesets_argmin_with_subscript(tmp_path):
    from bs4 import BeautifulSoup

    w = workspace(tmp_path)
    w.write('/work/guide.html', r'<h2>Block size</h2><p>\[L^{*}=\arg\min_{L_r} M(L_r)\]</p>')
    w.publish('/work/guide.html')
    math = BeautifulSoup(w.commit(), 'html.parser').select_one('math')
    assert math.select_one('msub > mo').get_text() == 'argmin'


def test_contents_preserves_four_levels_and_skipped_heading_levels(tmp_path):
    from bs4 import BeautifulSoup
    w = workspace(tmp_path)
    body = ('<h1>AI Infra 与 Agent</h1><h2 id="infra">推理服务</h2><h3 id="cache">KV cache</h3>'
            '<h4 id="prefix">前缀复用</h4><h5 id="boundary">缓存边界</h5><h6>实现注记</h6>'
            '<h3 id="decode">Decode</h3><h2 id="agent">Agent</h2><h4 id="tools">工具选择</h4>')
    w.write('/work/guide.html', body)
    w.publish('/work/guide.html')
    soup = BeautifulSoup(w.commit(), 'html.parser')
    nav = soup.select_one('#lm-reader nav')
    links = nav.select('a[data-reader-link]')
    assert [a['href'] for a in links] == ['#infra', '#cache', '#prefix', '#boundary', '#decode', '#agent', '#tools']
    assert [len(a.find_parents('ol')) for a in links] == [1, 2, 3, 4, 2, 1, 2]
    assert len(soup.select('main h1, main h2, main h3, main h4, main h5, main h6')) == 9
    assert 'main h5[id]' in str(soup)


def test_line_edits_use_observed_revision_and_original_line_numbers(tmp_path):
    from lazyllm.tools.agent import ToolManager

    w = workspace(tmp_path)
    path = '/work/article.html'
    w.write(path, '<h2>标题</h2>\r\n<p>same</p>\r\n<p>same</p>\r\n')
    seen = w.read(path, offset=2)
    assert seen['end_line'] == 3
    manager = ToolManager(w.tools())
    schema = next(t['function']['parameters'] for t in manager.tools_description if t['function']['name'] == 'edit')
    assert set(schema['$defs']['_LineEdit']['required']) == {'start_line', 'end_line', 'new_text'}
    result = manager.tools_info['edit']({
        'path': path, 'revision': seen['revision'], 'line_edits': [
            {'start_line': 3, 'end_line': 3, 'new_text': '<p>第三行</p>'},
            {'start_line': 2, 'end_line': 2, 'new_text': '<p>第二行</p>\r\n<p>插入</p>'},
        ],
    })
    assert (result['lines_added'], result['lines_removed']) == (3, 2)
    expected = '<h2>标题</h2>\r\n<p>第二行</p>\r\n<p>插入</p>\r\n<p>第三行</p>\r\n'
    assert w._file(path) == expected
    with pytest.raises(ToolExecutionError, match='revision'):
        w.edit(path, revision=seen['revision'], line_edits=[
            {'start_line': 3, 'end_line': 3, 'new_text': 'stale'},
        ])
    assert w._file(path) == expected


def test_line_edits_keep_logical_wrapping_and_reject_overlap(tmp_path):
    w = workspace(tmp_path)
    path = '/work/long.txt'
    original = '甲' * 5000 + '\nend\n'
    w.write(path, original)
    seen = w.read(path)
    assert seen['total_lines'] == 3
    revision = seen['revision']
    with pytest.raises(ToolExecutionError, match='overlap'):
        w.edit(path, revision=revision, line_edits=[
            {'start_line': 1, 'end_line': 2, 'new_text': 'a'},
            {'start_line': 2, 'end_line': 3, 'new_text': 'b'},
        ])
    assert w._file(path) == original
    w.edit(path, revision=revision, line_edits=[{'start_line': 2, 'end_line': 2, 'new_text': '乙'}])
    assert w._file(path) == '甲' * (8192 // 3) + '乙\nend\n'


def test_exact_grep_returns_complete_work_lines_for_an_edit(tmp_path):
    from lazyllm.tools.agent import ToolManager

    w = workspace(tmp_path)
    path = '/work/detail.html'
    line = '<p>入口 ' + '正文' * 900 + ' 结果</p>'
    w.write(path, '<h2>机制</h2>\n' + line)
    manager = ToolManager(w.tools())
    found = manager.tools_info['grep']({'path': path, 'pattern': '入口', 'view': 'source', 'context_lines': 0})
    assert found['matches'][0]['text'] == line
    assert found['matches'][0]['line'] == 2
    w.edit(path, revision=found['revision'], line_edits=[
        {'start_line': 2, 'end_line': 2, 'new_text': '<p>改后的结果</p>'},
    ])
    assert '改后的结果' in w._file(path)


def test_contents_keeps_figure_headings_out_of_navigation(tmp_path):
    from bs4 import BeautifulSoup

    w = workspace(tmp_path)
    w.write('/work/guide.html', '<h2 id="flow">调度依赖</h2>'
            '<figure><h3 id="diagram">通信时间线</h3><figcaption>图注</figcaption></figure>'
            '<div role="figure"><h3 id="demo">交互图示</h3></div>'
            '<h3 id="gradient">梯度传输</h3>')
    w.publish('/work/guide.html')
    soup = BeautifulSoup(w.commit(), 'html.parser')
    assert [a['href'] for a in soup.select('#lm-reader [data-reader-link]')] == ['#flow', '#gradient']
    assert soup.select_one('figure #diagram').get_text() == '通信时间线'
    assert soup.select_one('[role=figure] #demo').get_text() == '交互图示'


def test_failed_publication_preserves_prior_and_legacy_is_editable(tmp_path):
    store = DocumentStore(tmp_path)
    old = Document(store, 'alice', 'one')
    old.write('old', '<h2>Old</h2><p>Keep this</p>', notes='private evidence')
    old.publish('Old', 'en', css='p{color:red}')
    old.commit()
    w = workspace(tmp_path)
    assert 'Keep this' in w.read('/work/article.html')['text']
    assert 'private evidence' not in w.read('/work/article.html')['text']
    assert 'private evidence' in w.read('/work/legacy-notes.txt')['text']
    w.write('/work/bad.html', '<h2>Broken</h2><p>\\(\\unknowncommand{x}\\)</p>')
    with pytest.raises(ToolExecutionError):
        w.publish('/work/bad.html')
    assert workspace(tmp_path).state['published']['title'] == 'Old'


def test_publication_preserves_deferred_scripts_and_media_and_safe_unicode_anchors(tmp_path):
    w = workspace(tmp_path)
    w.write('/work/ui.js', 'document.getElementById("control").textContent="Ready";')
    w.write('/work/print.css', 'body{display:none}')
    w.write('/work/index.html', '<html><head><script defer src="ui.js"></script>'
            '<link rel="stylesheet" media="print" href="print.css"></head><body>'
            '<h2 id="贝叶斯&amp;&quot;">Title</h2><div id="control"></div></body></html>')
    w.publish('/work/index.html')
    html = w.commit()
    from bs4 import BeautifulSoup
    soup = BeautifulSoup(html, 'html.parser')
    assert soup.select_one('style[media=print]')
    assert 'getElementById("control")' not in str(soup.head)
    assert 'getElementById("control")' in str(soup.body)
    assert soup.select_one('[data-reader-link]')['href'] == '#贝叶斯&"'
    assert 'decodeURIComponent' in html


def test_file_compaction_keeps_correct_continuation_parameter(tmp_path):
    from lazymind.chat.engine.agent_runtime.compactors import compact_file_result
    w = workspace(tmp_path)
    w.write('/work/long.txt', 'some text\n' * 200)
    result = w.read('/work/long.txt', limit=10)
    for payload in (result, {'ok': True, 'value': result}):
        compacted, _ = compact_file_result('read', payload)
        assert "read(path='/work/long.txt', offset=11)" in compacted


def test_image_question_is_forwarded_to_vision(tmp_path, monkeypatch):
    from lazymind.chat.service.knowledge_explainer import workspace as module
    request = ChatRequest(message={'query': 'Explain', 'files': {'1': ['figure.png']}},
                          conversation={'user_id': 'alice', 'conversation_id': 'image'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'image', request)
    seen = []
    monkeypatch.setattr(module, 'validate_and_resolve_files', lambda paths: paths)
    monkeypatch.setattr(module, '_visual_observation', lambda *a, **kw: seen.append(kw) or 'observed labels')
    result = w.view('/sources/attachments/attachment-1', question='Explain the arrows')
    assert result['observation'] == 'observed labels'
    assert seen[0]['instruction'] == 'Explain the arrows'


def test_write_and_edit_reject_omitted_history_placeholders(tmp_path):
    w = workspace(tmp_path)
    w.write('/work/a.html', '<h2>Title</h2>')
    placeholder = ("[Already applied payload omitted; read(path='/work/a.html') "
                   'for current file, not this historical version.]')
    with pytest.raises(ToolExecutionError, match='omitted-history placeholder'):
        w.write('/work/b.html', placeholder)
    with pytest.raises(ToolExecutionError, match='omitted-history placeholder'):
        w.edit('/work/a.html', old_text='<h2>Title</h2>', new_text=placeholder)
    assert w.read('/work/a.html')['text'] == '1: <h2>Title</h2>\n\nEnd of file.'
