from bs4 import BeautifulSoup
from html.parser import HTMLParser
import json
import shutil
import subprocess

import pytest

from lazymind.chat.service.knowledge_explainer.document import Document, DocumentStore
from lazymind.chat.service.knowledge_explainer.reading import READER_JS


def test_current_chapter_respects_scroll_margin_in_compact_desktop_reader():
    node = shutil.which('node')
    if not node:
        pytest.skip('Node is required to execute the offline reader script')
    script = r'''
const position = {}, progress = {}, menu = {};
const chapters = [-500, 86].map(top => ({getBoundingClientRect: () => ({top})}));
const links = chapters.map((_, i) => ({hash: '#chapter'+i, textContent: 'Chapter '+i,
  setAttribute(k,v) {this[k]=v;}, removeAttribute(k) {delete this[k];}}));
const root = {querySelectorAll: selector => selector.includes("button") ? [] : links, addEventListener() {},
  getBoundingClientRect: () => ({height: 54})};
global.document = {getElementById: id => ({'lm-reader':root, 'lm-reader-menu':menu,
  'lm-reader-position':position, 'lm-reader-progress':progress,
  chapter0:chapters[0], chapter1:chapters[1]})[id],
  scrollingElement: {scrollHeight:2000, clientHeight:800, scrollTop:500}};
global.window = {matchMedia: () => ({matches:false, addEventListener() {}}), addEventListener() {}};
global.getComputedStyle = () => ({scrollMarginTop:'86px'});
'''
    result = subprocess.run([node, '-e', script + READER_JS + '\nconsole.log(JSON.stringify(links[1]));'],
                            check=True, capture_output=True, text=True)
    assert json.loads(result.stdout)['aria-current'] == 'location'


def test_clicked_nested_heading_stays_current_when_page_end_limits_scroll():
    node = shutil.which('node')
    if not node:
        pytest.skip('Node is required to execute the offline reader script')
    script = r"""
let click;
const position={},progress={},menu={},disclosure={tagName:'DETAILS',open:false,parentElement:null};
const chapters=[80,167].map(top=>({getBoundingClientRect:()=>({top}),getClientRects:()=>[1],
 parentElement:disclosure,scrollIntoView(){},setAttribute(){},focus(){}}));
const links=chapters.map((_,i)=>({hash:'#chapter'+i,textContent:'Heading '+i,
 setAttribute(k,v){this[k]=v;},removeAttribute(k){delete this[k];}}));
const root={querySelectorAll:selector=>selector.includes("button")?[]:links,addEventListener(_,fn){click=fn;},getBoundingClientRect:()=>({height:54})};
global.document={getElementById:id=>({'lm-reader':root,'lm-reader-menu':menu,
 'lm-reader-position':position,'lm-reader-progress':progress,chapter0:chapters[0],chapter1:chapters[1]})[id],
 scrollingElement:{scrollHeight:1800,clientHeight:800,scrollTop:1000}};
global.window={matchMedia:()=>({matches:false,addEventListener(){}}),addEventListener(){}};
global.getComputedStyle=()=>({scrollMarginTop:'86px'});
"""
    action = ('\nclick({target:{closest:()=>links[1]},preventDefault(){}});'
              'console.log(JSON.stringify({link:links[1],open:disclosure.open}));')
    result = subprocess.run([node, '-e', script + READER_JS + action],
                            check=True, capture_output=True, text=True)
    value = json.loads(result.stdout)
    assert value['link']['aria-current'] == 'location'
    assert value['open'] is True


class Tags(HTMLParser):
    def __init__(self, html):
        super().__init__()
        self.elements = []
        self.feed(html)

    def handle_starttag(self, tag, attrs):
        self.elements.append((tag, dict(attrs)))


def test_publication_has_offline_outline_with_real_destinations(tmp_path):
    doc = Document(DocumentStore(tmp_path), 'alice', 'read')
    doc.write('intro', '<h1>为什么需要缓存？</h1><p>先看一次读取。</p>')
    doc.write('cost', '<h2>一次读取花在哪里</h2><h3>等磁盘</h3><p>耗时来自等待。</p>')
    doc.write('reuse', '<h2>把读过的结果留下来</h2><p>下次直接使用。</p>')
    doc.publish('缓存', 'zh-CN')
    html = doc.commit()
    tags = Tags(html).elements
    nav = [attrs for tag, attrs in tags if tag == 'nav' and attrs.get('aria-label') == '目录']
    assert nav
    targets = {attrs.get('id') for _, attrs in tags}
    links = [a['href'][1:] for t, a in tags if t == 'a' and 'data-reader-link' in a]
    assert len(links) == 3 and all(x in targets for x in links)
    assert 'aria-current' in html and '阅读进度' in html
    assert '一次读取花在哪里' in html
    soup = BeautifulSoup(html, 'html.parser')
    assert soup.select_one('#lm-reader summary').get_text() == '目录'
    assert soup.select_one('#lm-reader-estimate').get_text() == '本文约45字，讲解约1分钟'


def test_draft_readthrough_keeps_internal_notes_out_of_publication(tmp_path):
    doc = Document(DocumentStore(tmp_path), 'alice', 'read')
    tools = {t.__name__: t for t in doc.tools()}
    tools['write_section']('first', '<h2>第一次读</h2><p>先从磁盘取回数据。</p>',
                           notes='PRIVATE_AUDIT: PDF physical page 12, unverified cache timing')
    tools['write_section']('next', '<h2>再次读</h2><p>因为结果还在内存，可以直接返回。</p>')
    result = tools['inspect_document'](view='reading')
    assert '先从磁盘取回数据。' in result['text']
    assert result['text'].index('第一次读') < result['text'].index('再次读')
    assert '<p>' not in result['text'] and 'PRIVATE_AUDIT' not in result['text']
    assert 'PRIVATE_AUDIT' in tools['inspect_document']('first')['notes']
    doc.publish('缓存', 'zh-CN')
    assert 'PRIVATE_AUDIT' not in doc.commit()
    assert 'PRIVATE_AUDIT' in Document(DocumentStore(tmp_path), 'alice', 'read').inspect('first')['notes']


def test_publication_typesets_tex_without_touching_code_or_svg(tmp_path):
    doc = Document(DocumentStore(tmp_path), 'alice', 'math')
    doc.write('formula', r'''<h2>分组的代价</h2><p>组长为 \(r\)。</p>
<div>\[M(r)=nC\left\lceil\frac{L}{r}\right\rceil+(n+2)Cr\]</div>
<p>不等式 \(x &lt; y\)，价格 $20 和 $30。</p>
<pre><code>\(raw_code\)</code></pre>
<svg viewBox="0 0 20 20"><text x="0" y="10">r</text></svg>''')
    doc.publish('分组', 'zh-CN')
    html = doc.commit()
    assert '<mfrac>' in html and '<math ' in html
    assert 'display="block"' in html
    assert r'\frac' not in html
    assert r'<code>\(raw_code\)</code>' in html
    assert 'viewBox="0 0 20 20"' in html
    assert '价格 $20 和 $30' in html
    from html import unescape
    assert '<mo><</mo>' in unescape(html)


def test_invalid_formula_is_actionable_and_keeps_last_publication(tmp_path):
    import pytest
    from lazyllm.tools.agent import ToolExecutionError

    doc = Document(DocumentStore(tmp_path), 'alice', 'math')
    doc.write('ok', '<h2>标题</h2><p>有效正文。</p>')
    doc.publish('正常版本', 'zh-CN')
    doc.commit()
    doc.write('bad', r'<h2>推导</h2><p>\(\notarealcommand{x}\)</p>')
    with pytest.raises(ToolExecutionError, match='bad'):
        doc.publish('待修正', 'zh-CN')
    assert doc.state['published']['title'] == '正常版本'


def test_multiline_derivation_and_matrix_are_structured_math(tmp_path):
    doc = Document(DocumentStore(tmp_path), 'alice', 'matrix')
    doc.write('derive', r'<h2>推导</h2><p>\[\begin{aligned}a &amp;= b+c \\ d &amp;= \sqrt{e}\end{aligned}\]</p>'
              r'<p>\[H=\begin{pmatrix}1 &amp; 0 \\ 0 &amp; 1\end{pmatrix}\]</p>')
    doc.publish('推导', 'zh-CN')
    html = doc.commit()
    assert html.count('<mtable') == 2 and html.count('<mtr>') == 4
    assert '<msqrt>' in html and '<mi>&</mi>' not in html


def test_full_readthrough_and_section_html_page_without_losing_chinese_text(tmp_path):
    import json
    from lazymind.chat.engine.agent_runtime.compactors import is_oversized_tool_result

    doc = Document(DocumentStore(tmp_path), 'alice', 'long')
    source = '<h2>因果链</h2><p>' + '这一步改变了下一步的输入。' * 3000 + '</p>'
    doc.write('long', source, notes='证据位置' * 2000)
    for view, field, expected in [('reading', 'text', None), ('outline', 'html', source),
                                  ('notes', 'notes', '证据位置' * 2000)]:
        offset, parts = 0, []
        while True:
            result = doc.inspect('long', view=view, offset=offset)
            assert not is_oversized_tool_result(json.dumps(result, ensure_ascii=False))
            parts.append(result[field])
            offset = result['next_offset']
            if offset is None:
                break
        if expected:
            assert ''.join(parts) == expected
        else:
            assert ''.join(parts).count('这一步改变了下一步的输入。') == 3000


def test_long_saved_styles_have_explicit_continuations(tmp_path):
    from lazymind.chat.service.knowledge_explainer.document import _text_window

    doc = Document(DocumentStore(tmp_path), 'alice', 'style')
    doc.write('chapter', '<h2>正文</h2>')
    css = '.diagram{color:teal}' * 2000
    script = '/* example */' * 2000
    doc.publish('正文', 'zh-CN', css, script)
    doc.commit()
    preview = doc.inspect(include_style=True)
    for field, expected in [('css', css), ('javascript', script)]:
        value = preview[field]
        offset = preview['style_next_offsets'][field]
        assert offset is not None
        while offset is not None:
            part = doc.inspect(section_key=field, view='style', offset=offset)
            value += part[field]
            offset = part['next_offset']
        assert value == expected
    assert _text_window('文字', offset=99) == ('', None)


def test_contents_uses_chapter_heading_when_opening_also_has_document_title(tmp_path):
    doc = Document(DocumentStore(tmp_path), 'alice', 'headings')
    doc.write('intro', '<header><h1>整篇文档标题</h1></header><h2>从一次读取开始</h2><p>正文</p>')
    assert doc.inspect()['outline'][0]['title'] == '从一次读取开始'


@pytest.mark.parametrize('size', ['big', 'Bigl', 'biggm', 'Biggr'])
def test_sized_named_delimiters_remain_real_math_symbols(tmp_path, size):
    from lazymind.chat.service.knowledge_explainer.math_rendering import render_math
    from xml.etree import ElementTree
    source = (r'\[\underbrace{nC\cdot\SIZE\lceil\frac{L}{L_r}\SIZE\rceil}_{\text{检查点}}'
              r'+\SIZE\langle x\SIZE\rangle+\SIZE\lfloor y\SIZE\rfloor\]').replace('SIZE', size)
    rendered = render_math(source, 'sized-delimiters')
    root = ElementTree.fromstring(rendered)
    text = ''.join(root.itertext())
    assert all(symbol in text for symbol in '⌈⌉⟨⟩⌊⌋')
    assert '\\' not in text
    assert any(node.get('minsize') for node in root.iter())
