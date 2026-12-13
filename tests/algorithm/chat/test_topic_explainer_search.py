import lazyllm
import pytest
from lazyllm.tools.agent import ToolExecutionError
from lazyllm.tools.agent.toolsManager import ToolGroup

from lazymind.chat.service.chat_request import ChatRequest
from lazymind.chat.service.topic_explainer import service
from lazymind.chat.service.topic_explainer.document import DocumentStore
from lazymind.chat.service.topic_explainer.workspace import ExplainerWorkspace
from lazymind.chat.engine.tools.file_resources.store import FileResourceStore


def request():
    return ChatRequest(message={'query': 'Explain'}, conversation={'user_id': 'alice', 'conversation_id': 'thread'})


def test_search_group_uses_existing_provider_and_date(tmp_path):
    from datetime import datetime, timezone
    req = request()
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', req)
    req.message.history = [{'role': 'user', 'content': 'Proceed with the outline.'}]
    plan = service.build_plan(req, 'using tavily explain', workspace)
    group, = [tool for tool in plan.tools if isinstance(tool, ToolGroup)]
    assert group.name == 'WebSearchToolkit'
    assert set(group.get_flat_tools()) == {
        'get_WebSearchToolkit_methods', 'get_TavilySearch_methods',
        'TavilySearch_search', 'TavilySearch_get_content', 'TavilySearch_get_contents',
    }
    assert 'url_fetch' in [getattr(tool, '__name__', '') for tool in plan.tools]
    assert datetime.now(timezone.utc).date().isoformat() in str(plan.prompt)
    assert 'HTML hyperlinks' in service._INSTRUCTIONS


def test_first_turn_fetch_is_limited_to_supplied_urls(tmp_path, monkeypatch):
    req = request()
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', req)
    url = 'https://example.org/Article_(2024)'
    query = f'Explain [this source]({url}).'
    plan = service.build_plan(req, query, workspace)
    tools = {tool.__name__: tool for tool in plan.tools}
    assert set(tools) == {'list', 'read', 'grep', 'view_image', 'url_fetch', 'ask_user'}
    monkeypatch.setattr(workspace, 'fetch', lambda url, *_: {'url': url})
    assert tools['url_fetch'](url) == {'url': url}
    with pytest.raises(ToolExecutionError, match='supplied by the user'):
        tools['url_fetch']('https://example.org/other')


def test_fetched_pdf_mount_scopes_reads_and_resumes(tmp_path, monkeypatch):
    from lazymind.chat.engine.tools import conversation_workspace
    from lazymind.chat.service.topic_explainer import workspace as module
    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace',
                        lambda user, conv: str(tmp_path / user / conv))
    store = FileResourceStore(str(tmp_path / 'alice' / 'thread'))
    parsed = store.resource_dir('fr_123abc') / 'parsed.md'
    parsed.parent.mkdir(parents=True)
    parsed.write_text('First line\nEvidence from the fetched paper\nLast line')
    store.write_manifest({'file_id': 'fr_123abc', 'display_name': 'Paper', 'source': 'url',
                          'source_url': 'https://example.org/paper.pdf', 'parse_status': 'ready',
                          'parsed_path': str(parsed)})
    monkeypatch.setattr(module, 'fetch_web_url', lambda *a, **kw: {'file_id': 'fr_123abc', 'title': 'Paper'})
    req = request()
    with service._session('web-mount-test'):
        lazyllm.globals['agentic_config'] = {'user_id': 'alice', 'conversation_id': 'thread'}
        workspace = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'thread', req)
        result = workspace.fetch('https://example.org/paper.pdf')
        assert result['path'] == '/sources/web/fr_123abc'
        assert workspace.listing('/sources/web')['entries'][0]['source_url'] == 'https://example.org/paper.pdf'
        assert 'Evidence' in workspace.read(result['path'])['text']
        assert workspace.grep(result['path'], 'Evidence')['matches'][0]['line'] == 2
        for path in ['/sources/web/../../etc/passwd', '/sources/web/fr_other', '/sources/web/absolute/path']:
            with pytest.raises(ToolExecutionError):
                workspace.read(path)
        resumed = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'thread', req)
        assert resumed.listing('/sources/web')['entries']
        lazyllm.globals['agentic_config'] = {'user_id': 'alice', 'conversation_id': 'other'}
        other_conv = req.conversation.model_copy(update={'conversation_id': 'other'})
        other_req = req.model_copy(update={'conversation': other_conv})
        other = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'other', other_req)
        assert other.listing('/sources/web')['entries'] == []
        with pytest.raises(ToolExecutionError):
            other.read('/sources/web/fr_123abc')


def test_prepare_injects_search_credentials_before_agent_creation(tmp_path, monkeypatch):
    req = request()
    req.runtime.tool_config = {'tavily': 'test-request-key'}
    seen = []
    monkeypatch.setattr(service, 'inject_tool_config', lambda value: seen.append(value))
    monkeypatch.setattr(service, 'inject_model_config', lambda *_, **__: None)
    monkeypatch.setattr(service, 'feature_is_enabled', lambda *_: True)
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    monkeypatch.setattr(service.lazyllm, 'AutoModel', lambda **_: object())
    monkeypatch.setattr(service.AgentExecutor, 'create_agent', lambda *a: seen.append('agent'))
    with service._session('credential-test'):
        service._prepare(req, 'Explain', '', 'run')
        assert seen == [req.runtime.tool_config, 'agent']
    with service._session('credential-test'):
        assert not lazyllm.globals.get('agentic_config')


def test_credentials_are_session_scoped_and_empty_request_clears_search_auth():
    with service._session('search-credentials-first'):
        service.inject_tool_config({'tavily': 'test-key-one'})
        assert lazyllm.globals.config['dynamic_tool_auth']['tavily'] == 'test-key-one'
        with service._session('search-credentials-second'):
            service.inject_tool_config({'bing': 'test-key-two'})
            auth = lazyllm.globals.config['dynamic_tool_auth']
            assert auth.get('bing') == 'test-key-two'
            assert 'tavily' not in auth
        assert lazyllm.globals.config['dynamic_tool_auth']['tavily'] == 'test-key-one'
        service.inject_tool_config(None)
        assert 'tavily' not in (lazyllm.globals.config['dynamic_tool_auth'] or {})
    with service._session('search-credentials-first'):
        assert not lazyllm.globals.config['dynamic_tool_auth']


def test_fetch_adapter_preserves_html_pagination_and_errors(tmp_path, monkeypatch):
    from lazymind.chat.service.topic_explainer import workspace as module
    req = request()
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', req)
    calls = []
    result = {'content': 'Page window', 'content_read': {'offset': 100, 'limit': 100, 'more': True,
              'next_offset': 111, 'response_truncated': True},
              'content_truncated': True, 'links': [{'target_url': 'https://example.org/next'}]}

    def fetch(url, **kwargs):
        calls.append((url, kwargs))
        return result

    monkeypatch.setattr(module, 'fetch_web_url', fetch)
    page = workspace.fetch('https://example.org', 100, 100)
    assert all(page[key] == value for key, value in result.items())
    assert page['links_read']['next_offset'] is None
    assert 'links_read' not in result  # Cached/source results are never mutated.
    assert calls == [('https://example.org', {
        'offset': 100, 'limit': 100, 'content_cache': workspace.web_content_cache,
        'max_text_length': 24000, 'prefer_main_content': True, 'native_pdf': True,
    })]

    def denied(*args, **kwargs):
        raise ToolExecutionError('public URL required')

    monkeypatch.setattr(module, 'fetch_web_url', denied)
    with pytest.raises(ToolExecutionError, match='public URL required'):
        workspace.fetch('http://127.0.0.1')


def test_web_pdf_visual_read_is_scoped_cached_and_page_bounded(tmp_path, monkeypatch):
    import fitz
    from lazymind.chat.engine.tools import conversation_workspace
    from lazymind.chat.service.topic_explainer import sources

    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace',
                        lambda user, conv: str(tmp_path / user / conv))
    store = FileResourceStore(str(tmp_path / 'alice' / 'thread'))
    original = store.resource_dir('fr_visual') / 'original.pdf'
    original.parent.mkdir(parents=True)
    with fitz.open() as pdf:
        pdf.new_page()
        pdf.save(original)
    manifest = {'file_id': 'fr_visual', 'display_name': 'Paper', 'source': 'web',
                'source_url': 'https://example.org/paper.pdf', 'original_path': str(original)}
    store.write_manifest(manifest)
    calls = []
    model = object()
    observation = '可见公式。' * 3000

    def observe(path, priority, vision_model, *, instruction=None):
        assert path.endswith('page.png')
        assert vision_model() is model
        calls.append((priority, instruction))
        return observation

    monkeypatch.setattr(sources, '_visual_observation', observe)
    req = request()
    req.runtime.priority = 3
    workspace = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'thread', req, lambda: model)
    path = '/sources/web/fr_visual'
    first = workspace.view(path, page=1, question='核对 FP4 E2M1', offset=0)
    assert first['physical_page'] == 1
    assert first['source_url'] == manifest['source_url']
    assert first['source_kind'] == 'vision_model_observation'
    text = first['observation']
    offset = first['next_offset']
    while offset is not None:
        window = workspace.view(path, page=1, question='核对 FP4 E2M1', offset=offset)
        text += window['observation']
        offset = window['next_offset']
    assert text == observation
    assert len(calls) == 1

    assert calls[0][0] == 3
    assert '核对 FP4 E2M1' in calls[0][1]
    for page in (0, -1, 2):
        with pytest.raises(ToolExecutionError):
            workspace.view(path, page=page)
    with pytest.raises(ToolExecutionError):
        workspace.view(path, page=1, question='a' * 401)
    other = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'other', req)
    with pytest.raises(ToolExecutionError):
        other.view(path, page=1)
    # The manifest cannot redirect rendering to another conversation or host path.
    manifest['original_path'] = str(tmp_path / 'outside.pdf')
    store.write_manifest(manifest)
    with pytest.raises(ToolExecutionError):
        workspace.view(path, page=1, question='different question')
    assert len(calls) == 1


def test_fetched_pdf_preview_without_vision_returns_native_layout(tmp_path, monkeypatch):
    import fitz
    from lazymind.chat.engine.tools import conversation_workspace
    from lazymind.vision_model import VisionModelUnavailable

    root = tmp_path / 'alice' / 'thread'
    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace', lambda user, conversation: str(root))
    store = FileResourceStore(str(root))
    original = store.resource_dir('fr_visual') / 'original.pdf'
    original.parent.mkdir(parents=True)
    with fitz.open() as pdf:
        page = pdf.new_page()
        page.insert_text((45, 55), 'Combine (B)')
        pdf.save(original)
    store.write_manifest({'file_id': 'fr_visual', 'source': 'web', 'display_name': 'Paper',
                          'source_url': 'https://example.org/paper.pdf', 'original_path': str(original)})

    def unavailable():
        raise VisionModelUnavailable('test model is text-only')

    workspace = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'thread', request(), unavailable)
    path = '/sources/web/fr_visual'
    preview, = [tool for tool in workspace.tools() if tool.__name__ == 'view_image']
    layout = preview(path, page=1, question='Read the diagram')
    assert layout['source_kind'] == 'pdf_text_layout'
    assert 'Combine (B)' in layout['observation']
    assert layout['physical_page'] == 1
    with pytest.raises(ToolExecutionError, match='No vision model'):
        preview(path, page=1, mode='image')


def test_pdf_state_region_returns_local_labels_and_vector_rectangles(tmp_path, monkeypatch):
    import fitz
    from lazyllm.tools import ToolManager
    from lazymind.chat.engine.tools import conversation_workspace

    root = tmp_path / 'alice' / 'thread'
    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace', lambda user, conversation: str(root))
    store = FileResourceStore(str(root))
    original = store.resource_dir('fr_timeline') / 'original.pdf'
    original.parent.mkdir(parents=True)
    with fitz.open() as pdf:
        page = pdf.new_page(width=250, height=160)
        page.draw_rect((20, 20, 130, 45), color=None, fill=(0, 1, 0))
        page.draw_rect((20, 20, 130, 45))
        page.insert_text((30, 35), 'Receive')
        page.draw_rect((131, 50, 138, 70))
        page.insert_text((30, 106), 'Unrelated text')
        page.set_rotation(90)
        pdf.save(original)
    store.write_manifest({'file_id': 'fr_timeline', 'source': 'web', 'display_name': 'Timeline',
                          'source_url': 'https://example.org/paper.pdf', 'original_path': str(original)})
    workspace = ExplainerWorkspace(DocumentStore(tmp_path / 'drafts'), 'alice', 'thread', request())
    preview, = [tool for tool in workspace.tools() if tool.__name__ == 'view_image']
    path = '/sources/web/fr_timeline'
    runtime_preview = ToolManager([preview])._tool_call['view_image']
    result = runtime_preview({'path': path, 'page': 1, 'mode': 'state', 'pdf_region': [15, 15, 145, 75]})
    assert 'Receive' in result['observation']
    assert 'Unrelated text' not in result['observation']
    assert result['pdf_region'] == [15, 15, 145, 75]
    assert result['rectangles'] == [[20, 20, 130, 45], [131, 50, 138, 70]]
    full = preview(path, page=1, mode='state')
    assert 'Unrelated text' in full['observation']
    assert 'rectangles' not in full
    with pytest.raises(ToolExecutionError, match='inside the PDF page'):
        preview(path, page=1, mode='state', pdf_region=[15, 15, 300, 75])
    import base64
    from io import BytesIO
    from PIL import Image
    from bs4 import BeautifulSoup

    workspace.author_can_view = lambda: True
    result = preview(path, page=1, mode='image', pdf_region=[15, 15, 145, 75])
    ref = workspace.author_image_refs[result['author_image_id']]
    png = workspace.source_image(**ref)
    with Image.open(BytesIO(png)) as crop:
        assert crop.width < crop.height  # selection rotates with the displayed page
        assert crop.getpixel((120, 120)) == (0, 255, 0)
    workspace.write('/work/article.html', f'<h1>Timeline</h1><figure><img data-source-path="{path}" '
                    'data-page="1" data-pdf-region="15,15,145,75" alt="Receive">'
                    '<figcaption>Figure 1. Receive</figcaption></figure>')
    workspace.publish('/work/article.html')
    html = BeautifulSoup(workspace.commit(), 'html.parser')
    assert base64.b64decode(html.img['src'].split(',')[1]) == png
    assert html.img['alt'] == 'Receive' and html.figcaption.text == 'Figure 1. Receive'
    assert 'data-source-path' not in html.img.attrs


def test_knowledge_figure_uses_only_selected_document_download(tmp_path, monkeypatch):
    import fitz
    from lazymind.chat.service.topic_explainer import workspace as module

    req = request()
    req.retrieval.filters = {'kb_id': ['selected']}
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', req)
    with fitz.open() as pdf:
        pdf.new_page()
        document = pdf.tobytes()
    calls = []

    def download(dataset, doc, destination, *, user_id, max_bytes):
        calls.append((dataset, doc, user_id))
        destination.write(document)

    monkeypatch.setattr(module, 'download_document_file', download)
    workspace.author_can_view = lambda: True
    path = '/sources/knowledge/selected/doc1'
    assert workspace.view(path, page=1)['source_kind'] == 'original_image'
    checks = []
    monkeypatch.setattr(module, 'get_core_api', lambda path, *, user_id: checks.append((path, user_id)))
    assert workspace.source_image(path, page=1).startswith(b'\x89PNG')
    assert workspace.view(path, page=1, mode='state')['page_size_points'] == [595, 842]
    with pytest.raises(ToolExecutionError, match='not selected'):
        workspace.source_image('/sources/knowledge/unselected/doc1', page=1)
    assert calls == [('selected', 'doc1', 'alice')]
    assert checks == [('/datasets/selected/documents/doc1', 'alice')] * 2

    def revoked(*args, **kwargs):
        raise PermissionError('access revoked')

    monkeypatch.setattr(module, 'get_core_api', revoked)
    with pytest.raises(ToolExecutionError, match='unavailable'):
        workspace.source_image(path, page=1)


def test_html_figure_authorization_and_persistent_offline_pixels(tmp_path, monkeypatch):
    from io import BytesIO
    from PIL import Image
    from bs4 import BeautifulSoup
    from lazymind.chat.engine.tools.infra.web_search_support import _paper_figure_links
    from lazymind.chat.service.topic_explainer import workspace as module

    url = 'https://example.org/paper'
    figure = url + '/f1.png'
    soup = BeautifulSoup('<figure><img src="f1.png"><img src="http://127.0.0.1/private.png">'
                         '<figcaption>Figure 1</figcaption></figure>', 'html.parser')
    links = _paper_figure_links(soup, url, '/paper/')
    assert links == [{'kind': 'figure', 'text': 'Figure 1', 'target_url': figure}]
    monkeypatch.setattr(module, 'fetch_web_url', lambda *a, **k: {'content': 'paper', 'links': links,
                                                                  'content_read': {'offset': 0}})
    content = BytesIO()
    Image.new('RGB', (27, 16), 'red').save(content, 'PNG')
    monkeypatch.setattr(module, 'fetch_paper_figure', lambda target: content.getvalue() if target == figure else None)
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request())
    assert workspace.fetch(url)['links'] == links
    result = workspace.fetch(figure)
    path = result['path']
    fresh = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request())
    fresh.author_can_view = lambda: True
    assert fresh.view(path)['source_image']['path'] == path
    assert Image.open(BytesIO(fresh.source_image(path))).size == (27, 16)
    other = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'other', request())
    with pytest.raises(ToolExecutionError, match='unavailable in this conversation'):
        other.source_image(path)
