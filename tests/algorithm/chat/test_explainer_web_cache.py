import pytest
import requests
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.tools.infra import web_search_support as web
from lazymind.chat.service.chat_request import ChatRequest
from lazymind.chat.service.knowledge_explainer.document import DocumentStore
from lazymind.chat.service.knowledge_explainer.workspace import ExplainerWorkspace


def fake_page(monkeypatch, text, *, truncated=False):
    response = requests.Response()
    response.status_code = 200
    response.url = 'https://example.test/page'
    response.headers['Content-Type'] = 'text/plain; charset=utf-8'
    response.encoding = 'utf-8'
    response._content = text.encode()
    response._lazymind_response_truncated = truncated
    calls = []
    monkeypatch.setattr(web, 'validate_public_http_url', lambda url: url)
    def fetch(*args, **kwargs):
        calls.append(args[1])
        return response
    monkeypatch.setattr(web, 'fetch_public_url', fetch)
    return response, calls


def test_explainer_pagination_uses_one_snapshot_and_larger_bounded_windows(tmp_path, monkeypatch):
    text = '正文abc' * 10000
    response, calls = fake_page(monkeypatch, text)
    request = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', request)
    first = w.fetch(response.url)
    assert first['content'] == text[:12000]
    response._content = b'changed'
    second = w.fetch(response.url, offset=first['content_read']['next_offset'], limit=100000)
    assert second['content'] == text[12000:36000]
    assert second['content_read']['limit'] == 24000
    last = w.fetch(response.url, offset=second['content_read']['next_offset'], limit=24000)
    assert first['content'] + second['content'] + last['content'] == text
    assert last['content_read']['more'] is False
    assert len(calls) == 1
    other = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', request)
    assert other.fetch(response.url)['content'] == 'changed'
    assert len(calls) == 2


def test_cached_snapshot_preserves_download_truncation_and_rejects_bad_windows(monkeypatch):
    response, calls = fake_page(monkeypatch, 'x' * 25000, truncated=True)
    cache = {}
    first = web.fetch_url_content(response.url, content_cache=cache, max_text_length=24000)
    assert len(first['content']) == 24000
    last = web.fetch_url_content(response.url, offset=24000, content_cache=cache, max_text_length=24000)
    assert last['content'] == 'x' * 1000
    assert last['content_read']['response_truncated'] is True
    assert 'more' not in last['content_read']
    with pytest.raises(ValueError):
        web.fetch_url_content(response.url, offset=-1, content_cache=cache)
    assert len(calls) == 1


def test_failed_fetch_is_not_cached(monkeypatch):
    response, calls = fake_page(monkeypatch, 'recovered')
    cache = {}
    response.status_code = 503
    with pytest.raises(requests.HTTPError):
        web.fetch_url_content(response.url, content_cache=cache)
    assert cache == {}
    response.status_code = 200
    assert web.fetch_url_content(response.url, content_cache=cache)['content'] == 'recovered'
    assert len(calls) == 2


@pytest.mark.parametrize('path', ['/abs/2512.24880v2', '/pdf/2512.24880v2.pdf'])
def test_arxiv_paper_prefers_same_revision_html_and_reuses_snapshot(tmp_path, monkeypatch, path):
    url = 'https://arxiv.org' + path
    html = 'https://arxiv.org/html/2512.24880v2'
    response, calls = fake_page(monkeypatch, '')
    response.url = html
    response.headers['Content-Type'] = 'text/html'
    response._content = b'<main><p>Original paper body.</p></main>'
    req = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', req)
    first = w.fetch(url, limit=8)
    second = w.fetch(url, offset=first['content_read']['next_offset'])
    assert first['content'] + second['content'] == 'Original paper body.'
    assert first['requested_url'] == url and first['final_url'] == html
    assert first['pdf_url'] == 'https://arxiv.org/pdf/2512.24880v2'
    assert calls == [html]


def test_arxiv_missing_html_falls_back_but_requested_mode_skips_lookup(tmp_path, monkeypatch):
    from lazymind.chat.service.knowledge_explainer import workspace as module

    url = 'https://arxiv.org/abs/2512.24880v2'
    html = 'https://arxiv.org/html/2512.24880v2'
    calls = []

    def fetch(target, **kwargs):
        calls.append(target)
        if target == html:
            response = requests.Response()
            response.status_code = 404
            raise requests.HTTPError(response=response)
        return {'url': target, 'final_url': target, 'source_status': 'ok', 'title': 'Abstract'}

    monkeypatch.setattr(module, 'fetch_web_url', fetch)
    req = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', req)
    w.fetch(url, representation='requested')
    assert calls == [url]
    assert w.fetch(url)['final_url'] == url
    assert w.fetch(url)['final_url'] == url
    assert calls == [url, html, url, url]


def test_arxiv_rate_limit_does_not_trigger_extra_fetch(tmp_path, monkeypatch):
    from lazymind.chat.service.knowledge_explainer import workspace as module

    calls = []

    def fetch(target, **kwargs):
        calls.append(target)
        response = requests.Response()
        response.status_code = 429
        raise requests.HTTPError(response=response)

    monkeypatch.setattr(module, 'fetch_web_url', fetch)
    req = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', req)
    with pytest.raises(requests.HTTPError):
        w.fetch('https://arxiv.org/pdf/2512.24880')
    assert calls == ['https://arxiv.org/html/2512.24880']


def test_arxiv_html_redirect_cannot_replace_an_explicit_revision(tmp_path, monkeypatch):
    from lazymind.chat.service.knowledge_explainer import workspace as module

    original = 'https://arxiv.org/abs/2512.24880v1'
    attempted = 'https://arxiv.org/html/2512.24880v1'
    calls = []

    def fetch(target, **kwargs):
        calls.append(target)
        resolved = 'https://arxiv.org/html/2512.24880v2' if target == attempted else target
        return {'final_url': resolved, 'source_status': 'ok'}

    monkeypatch.setattr(module, 'fetch_web_url', fetch)
    req = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', req)
    assert w.fetch(original)['final_url'] == original
    w.fetch('https://arxiv.org.example.test/pdf/2512.24880')
    assert calls == [attempted, original, 'https://arxiv.org.example.test/pdf/2512.24880']


def test_pdf_still_uses_ingestion_and_is_not_cached(monkeypatch):
    response, calls = fake_page(monkeypatch, '%PDF-1.4 fake')
    response.headers['Content-Type'] = 'application/pdf'
    cache = {}
    monkeypatch.setattr(web, '_ingest_fetched_pdf', lambda *a, **kw: {'file_id': 'fr_example'})
    assert web.fetch_url_content(response.url, content_cache=cache) == {'file_id': 'fr_example'}
    assert cache == {}


@pytest.mark.parametrize('has_text', [True, False])
def test_explainer_requested_pdf_keeps_original_without_waiting_for_ocr(tmp_path, monkeypatch, has_text):
    import fitz
    from lazymind.chat.engine.attachment_reader import _get_document_reader
    from lazymind.chat.engine.tools import conversation_workspace
    from lazymind.chat.engine.tools.file_resources import ingest
    from lazymind.chat.service.knowledge_explainer import workspace as module

    response, _ = fake_page(monkeypatch, '')
    response.url = 'https://arxiv.org/pdf/2512.24880.pdf'
    response.headers['Content-Type'] = 'application/pdf'
    with fitz.open() as pdf:
        page = pdf.new_page()
        if has_text:
            page.insert_text((72, 72), 'Residual Stream')
            page.insert_text((72, 100), 'PP Recv')
            page.insert_text((220, 100), 'Combine')
            pdf.new_page().insert_text((72, 72), 'Expert Dispatch')
        response._content = pdf.tobytes()

    def use_ocr(*args, **kwargs):
        pytest.fail('Web PDF extraction must not wait for OCR.')

    monkeypatch.setattr(type(_get_document_reader()), '__call__', use_ocr)
    files = str(tmp_path / 'resources')
    monkeypatch.setattr(ingest, 'workspace_for_request', lambda: files)
    monkeypatch.setattr(module, 'workspace_for_request', lambda *args: files)
    monkeypatch.setattr(conversation_workspace, '_current_artifact_scope', lambda: ('alice', 'one'))
    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace', lambda *args: files)
    request = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', request)
    result = w.fetch(response.url, representation='requested')
    manifest = w._web_resource(result['path'])
    original = tmp_path / 'resources' / manifest['original_path']
    assert original.read_bytes() == response._content
    if has_text:
        assert result['parse_status'] == 'ready'
        assert 'Residual Stream' in (original.parent / ingest.PARSED_NAME).read_text()
        layout = w.view(result['path'], page=1, mode='state')
        assert layout['source_kind'] == 'pdf_text_layout'
        assert layout['physical_page'] == 1
        spans = layout['observation'].splitlines()
        assert any(s.startswith('[72.0,') and s.endswith('PP Recv') for s in spans)
        assert any(s.startswith('[220.0,') and s.endswith('Combine') for s in spans)
        assert w.view(result['path'], page=1, mode='state', offset=5)['observation'] == layout['observation'][4:]
        hit, = w.grep(result['path'], 'Expert Dispatch', context_lines=0)['matches']
        assert hit['physical_page'] == 2
        assert 'Expert Dispatch' in w.view(result['path'], page=hit['physical_page'], mode='state')['observation']
        with pytest.raises(ToolExecutionError, match='outside this PDF'):
            w.view(result['path'], page=3, mode='state')
    else:
        assert result['parse_status'] == 'failed'
        assert 'view_image' in result['read_hint']
        layout = w.view(result['path'], page=1, mode='state')
        assert not layout['observation']
        assert 'mode="image"' in layout['source_note']


def test_same_url_concurrent_reads_share_snapshot_without_serializing_other_urls(tmp_path, monkeypatch):
    from concurrent.futures import ThreadPoolExecutor
    import threading
    from lazymind.chat.service.knowledge_explainer import workspace as module
    from lazyllm.tools.agent import ToolManager
    request = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', request)
    started, release, other_finished = threading.Event(), threading.Event(), threading.Event()
    calls = []
    def fetch(url, **kwargs):
        cache = kwargs['content_cache']
        if url in cache:
            return cache[url]
        calls.append(url)
        if url.endswith('/slow'):
            started.set()
            assert release.wait(3)
        else:
            other_finished.set()
        cache[url] = {'content': url, 'links': [], 'content_truncated': False,
                      'content_read': {'offset': 0, 'limit': 12000, 'next_offset': len(url),
                                       'more': False, 'response_truncated': False}}
        return cache[url]
    monkeypatch.setattr(module, 'fetch_web_url', fetch)
    with ThreadPoolExecutor(max_workers=3) as pool:
        first = pool.submit(w.fetch, 'https://example.test/slow')
        assert started.wait(3)
        second = pool.submit(w.fetch, 'https://example.test/slow')
        third = pool.submit(w.fetch, 'https://example.test/other')
        try:
            assert other_finished.wait(3)
        finally:
            release.set()
        assert first.result() == second.result()
        assert third.result()['content'].endswith('/other')
    assert calls.count('https://example.test/slow') == 1
    manager = ToolManager(w.tools())
    assert not manager.tools_info['url_fetch']._runtime_metadata.exclusive


@pytest.mark.parametrize('container', ['main', 'article', 'div role="main"'])
def test_semantic_extraction_keeps_complete_body_tables_math_and_source_links(monkeypatch, container):
    response, _ = fake_page(monkeypatch, '')
    tag = container.split()[0]
    response.headers['Content-Type'] = 'text/html'
    response._content = (f'<body><nav>GLOBAL NAV<a href="/home">Home</a></nav><{container}>'
                         '<h1>Mechanism</h1><p>First explanation</p><nav>LOCAL TOC</nav>'
                         '<table><tr><td>Transfer size</td><td>24 GB</td></tr></table>'
                         '<script type="math/tex">x^2+y^2</script><math><mi>z</mi></math>'
                         '<a href="/source">Evidence</a><p>Final limitation</p>'
                         f'</{tag}><footer>FOOTER NAV</footer></body>').encode()
    default = web.fetch_url_content(response.url)
    assert 'GLOBAL NAV' in default['content']
    page = web.fetch_url_content(response.url, prefer_main_content=True)
    assert all(text in page['content'] for text in
               ['Mechanism', 'First explanation', 'Transfer size', '24 GB', 'x^2+y^2', 'z', 'Final limitation'])
    assert 'GLOBAL NAV' not in page['content'] and 'LOCAL TOC' not in page['content']
    assert 'FOOTER NAV' not in page['content']
    assert page['links'] == [{'text': 'Evidence', 'target_url': 'https://example.test/source'}]


def test_semantic_extraction_falls_back_without_dropping_unmarked_body(monkeypatch):
    response, _ = fake_page(monkeypatch, '')
    response.headers['Content-Type'] = 'text/html'
    response._content = b'<body><div>Beginning</div><p>Middle</p><div>End</div></body>'
    assert web.fetch_url_content(response.url, prefer_main_content=True)['content'] == 'Beginning\nMiddle\nEnd'


def test_paper_math_is_read_once_as_complete_tex_with_equation_context(monkeypatch):
    response, _ = fake_page(monkeypatch, '')
    response.headers['Content-Type'] = 'text/html'
    response._content = br'''<article><p>Residual update</p><table><tr><td>
      <math display="block" alttext="x_{l+1}=x_l+F(x_l)"><semantics>
        <mrow><mi>x</mi><mo>+</mo><mi>F</mi></mrow>
        <annotation encoding="application/x-tex">x_{l+1}=x_l+F(x_l)</annotation>
      </semantics></math></td><td>(1)</td></tr></table>
      <p>Read <math alttext="H^{pre}X"><mi>H</mi><mi>X</mi></math> first.</p>
      <a href="/paper#eq1">Equation reference</a><p>Boundary condition</p></article>'''
    page = web.fetch_url_content(response.url, prefer_main_content=True)
    assert page['content'].splitlines() == [
        'Residual update', r'\[x_{l+1}=x_l+F(x_l)\]', '(1)', 'Read',
        r'\(H^{pre}X\)', 'first.', 'Equation reference', 'Boundary condition',
    ]
    # Existing link inventory canonicalizes page URLs; the equation label remains in the text.
    assert page['links'][0]['target_url'] == 'https://example.test/paper'
    # Other callers retain the existing full-page extraction contract.
    assert r'\[x_{l+1}' not in web.fetch_url_content(response.url)['content']


def test_rendered_math_uses_tex_without_duplicate_visual_copy_or_losing_fallback(monkeypatch):
    response, _ = fake_page(monkeypatch, '')
    response.headers['Content-Type'] = 'text/html'
    response._content = br'''<main><p>Before</p>
      <span class="katex"><span class="katex-mathml"><math><semantics>
      <mi>x</mi><annotation encoding="application/x-tex">x^2</annotation>
      </semantics></math></span><span class="katex-html">visual duplicate</span></span>
      <script type="math/tex; mode=display">y=2x</script>
      <math><mi>z</mi></math><math alttext=""><mi>w</mi></math>
      <script>do_not_execute()</script><p>After</p></main>'''
    page = web.fetch_url_content(response.url, prefer_main_content=True)
    assert page['content'].splitlines() == ['Before', r'\(x^2\)', r'\[y=2x\]', 'z', 'w', 'After']


def test_unicode_page_and_long_link_inventory_page_without_hidden_source_loss(tmp_path, monkeypatch):
    import json
    from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor
    response, calls = fake_page(monkeypatch, '')
    response.headers['Content-Type'] = 'text/html'
    prose = '输入状态与输出结果之间的推理。' * 4000
    links = [(str(i) + '出处说明' * 40, 'https://example.test/' + str(i) + '/' + 'x' * 800) for i in range(50)]
    response._content = ('<article><p>' + prose + '</p>' + ''.join(
        f'<a href="{url}">{label}</a>' for label, url in links) + '</article>').encode()
    request = ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'one'})
    w = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'one', request)
    expected = prose + '\n' + '\n'.join(label for label, _ in links)
    offset, parts = 0, []
    while offset is not None:
        page = w.fetch(response.url, offset=offset, limit=24000)
        serialized = json.dumps(page, ensure_ascii=False)
        assert len(serialized.encode()) <= 48 * 1024
        comp = make_history_compactor(max_input_tokens=100_000, first_exposure_tool_bytes=65536)
        state = {}
        comp([], runtime_state=state)
        projected, _ = comp([{'role': 'tool', 'name': 'url_fetch', 'content': serialized}], runtime_state=state)
        assert projected[0]['content'] == serialized
        parts.append(page['content'])
        offset = page['content_read']['next_offset'] if page['content_read']['more'] else None
    assert ''.join(parts) == expected
    offset, recovered = 0, []
    while offset is not None:
        page = w.fetch(response.url, limit=1, links_offset=offset)
        recovered.extend((link['text'], link['target_url']) for link in page['links'])
        offset = page['links_read']['next_offset']
    assert recovered == links
    assert len(calls) == 1
    with pytest.raises(ValueError, match='links_offset'):
        w.fetch(response.url, links_offset=-1)


def test_redirect_final_url_reuses_snapshot_but_still_validates_requested_url(monkeypatch):
    response, calls = fake_page(monkeypatch, 'snapshot')
    response.url = 'https://example.test/page/'
    cache = {}
    web.fetch_url_content('https://example.test/page', content_cache=cache)
    response._content = b'changed'
    assert web.fetch_url_content(response.url, content_cache=cache)['content'] == 'snapshot'
    assert len(calls) == 1
    def denied(url):
        raise ValueError('URL no longer public')
    monkeypatch.setattr(web, 'validate_public_http_url', denied)
    with pytest.raises(ValueError, match='no longer public'):
        web.fetch_url_content(response.url, content_cache=cache)
