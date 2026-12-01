"""Exercise published defaults and the CSS cascade in a desktop browser."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
from html import unescape

import pytest

from lazymind.chat.service.knowledge_explainer.document import Document, DocumentStore


FRAGMENT = '''<h1>理解 KV cache</h1><h2>为什么保存键和值</h2>
<p>每次生成时复用已经计算过的前缀，随后计算新 token 的键和值。</p>
<ul><li>缓存前缀</li><li>追加新位置</li></ul>
<figure><svg width="320" height="120" viewBox="0 0 320 120">
<rect x="20" y="30" width="80" height="40"/></svg><figcaption>两次前向计算的关系。</figcaption></figure>
<table><thead><tr><th>阶段</th><th>输入</th></tr></thead><tbody><tr><td>Decode</td><td>一个 token</td></tr></tbody></table>
<pre><code>cache.append(k, v)</code></pre><details><summary>展开推导</summary><p>每层分别维护缓存。</p></details>'''


def test_desktop_contents_starts_fully_expanded_and_preserves_manual_toggles(tmp_path):
    from lazymind.chat.service.knowledge_explainer.publishing import prepare_html
    playwright = pytest.importorskip('playwright.sync_api')
    chrome = (os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE') or shutil.which('chromium')
              or shutil.which('google-chrome') or '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome')
    if not Path(chrome).is_file():
        pytest.skip('Chromium is required for desktop reader layout checks')
    headings = [('h2', 'intro', '概述'), ('h2', 'sources', '资料读取'), ('h3', 'paging', '分页'),
                ('h4', 'cursor', '继续读取'), ('h2', 'writing', '讲稿编辑'), ('h3', 'replacement', '定点修改')]
    source = '<main>' + ''.join(f'<{tag} id="{anchor}">{title}</{tag}><p style="height:850px">说明</p>'
                              for tag, anchor, title in headings) + '</main>'
    _, html = prepare_html(source, '/work/article.html', lambda _: '')
    path = tmp_path / 'article.html'
    path.write_text(html, encoding='utf-8')
    with playwright.sync_playwright() as runtime:
        browser = runtime.chromium.launch(executable_path=chrome)
        page = browser.new_page(viewport={'width': 1440, 'height': 1000})
        page.goto(path.as_uri())
        nav = page.locator('#lm-reader nav')
        source_toggle = nav.get_by_role('button', name='子目录：资料读取')
        writing_toggle = nav.get_by_role('button', name='子目录：讲稿编辑')
        playwright.expect(nav.locator('a:visible')).to_have_count(len(headings))
        playwright.expect(page.locator('#lm-reader-menu > summary')).to_have_text('目录')
        source_toggle.focus()
        source_toggle.press('Enter')
        playwright.expect(source_toggle).to_have_attribute('aria-expanded', 'false')
        playwright.expect(nav.locator('a:visible')).to_have_count(4)
        source_toggle.press('Enter')
        playwright.expect(nav.locator('[aria-current=location]')).to_have_text('概述')
        nav.get_by_role('link', name='分页', exact=True).click()
        playwright.expect(nav.get_by_role('link', name='继续读取')).to_be_visible()
        playwright.expect(nav.locator('[aria-current=location]')).to_have_text('分页')
        writing_toggle.click()
        playwright.expect(writing_toggle).to_have_attribute('aria-expanded', 'false')
        page.locator('#replacement').evaluate('node => node.scrollIntoView()')
        playwright.expect(nav.locator('[aria-current=location]')).to_have_text('定点修改')
        playwright.expect(source_toggle).to_have_attribute('aria-expanded', 'true')
        playwright.expect(nav.get_by_role('link', name='继续读取')).to_be_visible()
        playwright.expect(writing_toggle).to_have_attribute('aria-expanded', 'false')
        source_toggle.click()
        playwright.expect(source_toggle).to_have_attribute('aria-expanded', 'false')
        deep = browser.new_page(viewport={'width': 1440, 'height': 1000})
        deep.goto(path.as_uri() + '#cursor')
        playwright.expect(deep.locator('#lm-reader [aria-current=location]')).to_have_text('继续读取')
        playwright.expect(deep.get_by_role('link', name='继续读取')).to_be_visible()
        plain = browser.new_page(viewport={'width': 1440, 'height': 1000}, java_script_enabled=False)
        plain.goto(path.as_uri())
        assert plain.locator('#lm-reader nav a:visible').count() == len(headings)
        browser.close()


def computed_publication(tmp_path, css=''):
    chrome = (os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE') or shutil.which('chromium')
              or shutil.which('google-chrome') or '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome')
    if not Path(chrome).is_file():
        pytest.skip('Chromium is required for desktop reader layout checks')
    doc = Document(DocumentStore(tmp_path / 'store'), 'alice', 'defaults')
    doc.write('cache', FRAGMENT)
    script = '''const props = ['fontSize','lineHeight','marginBottom','paddingTop','display',
      'backgroundColor','width','height','borderBottomWidth','overflowX'];
    const result = Object.fromEntries(['body','h1','h2','p','li','figcaption','th','pre','summary','svg','rect','main > section']
      .map(selector => {const s = getComputedStyle(document.querySelector(selector === 'body' || selector.startsWith('main') ? selector : 'main ' + selector));
        return [selector, Object.fromEntries(props.map(p => [p,s[p]]))];}));
    const output = document.createElement('output'); output.id = 'computed-result';
    output.textContent = JSON.stringify(result); document.body.append(output);'''
    doc.publish('KV cache', 'zh-CN', css, script)
    path = tmp_path / 'article.html'
    path.write_text(doc.commit(), encoding='utf-8')
    process = subprocess.run([chrome, '--headless', '--no-sandbox', '--disable-gpu',
                              '--no-first-run', '--user-data-dir=' + str(tmp_path / 'chrome'),
                              '--window-size=1440,1000', '--dump-dom', path.as_uri()],
                             capture_output=True, text=True, timeout=30, check=True)
    match = re.search(r'<output id="computed-result">(.*?)</output>', process.stdout, re.S)
    assert match, process.stderr
    return json.loads(unescape(match.group(1)))


def test_semantic_fragment_has_readable_desktop_defaults(tmp_path):
    styles = computed_publication(tmp_path)
    px = lambda selector, prop: float(styles[selector][prop].removesuffix('px'))
    assert px('body', 'fontSize') >= 16
    assert px('body', 'lineHeight') >= 1.6 * px('body', 'fontSize')
    assert px('h1', 'fontSize') > px('h2', 'fontSize') > px('p', 'fontSize')
    assert px('p', 'marginBottom') >= 12
    assert px('th', 'paddingTop') >= 8
    assert px('th', 'borderBottomWidth') > 0
    assert styles['pre']['overflowX'] == 'auto'
    assert px('figcaption', 'fontSize') < px('p', 'fontSize')
    assert styles['summary']['display'] == 'list-item'
    assert styles['main > section']['backgroundColor'] == 'rgba(0, 0, 0, 0)'
    assert (styles['svg']['width'], styles['svg']['height']) == ('320px', '120px')
    assert (styles['rect']['width'], styles['rect']['height']) == ('80px', '40px')


def test_author_styles_override_defaults_even_in_another_layer(tmp_path):
    styles = computed_publication(tmp_path, '''@layer article {
      body { font-size: 20px; line-height: 2; }
      p { margin-bottom: 7px; }
      th { padding-top: 3px; }
      figure { margin: 0; }
      pre { overflow-x: scroll; }
    }''')
    assert styles['body']['fontSize'] == '20px'
    assert styles['body']['lineHeight'] == '40px'
    assert styles['p']['marginBottom'] == '7px'
    assert styles['th']['paddingTop'] == '3px'
    assert styles['pre']['overflowX'] == 'scroll'
