import asyncio
import json
from unittest.mock import AsyncMock

import lazyllm
import pytest

from lazymind.chat.service import chat_service
from lazymind.chat.service.chat_request import ChatRequest


def request_for(**kwargs):
    return ChatRequest(message={'query': 'Explain the example'},
                       conversation={'user_id': 'alice', 'conversation_id': 'thread', **kwargs})


@pytest.mark.parametrize('profile', ['topic_explainer', 'knowledge_explainer'])
def test_profile_dispatches_before_general_tools_for_preview_and_turn(monkeypatch, profile):
    from lazymind.chat.service.topic_explainer import service

    preview = AsyncMock(return_value={'profile': 'topic_explainer'})
    general = AsyncMock(return_value={'profile': 'general'})
    monkeypatch.setattr(service, 'preview', preview)
    monkeypatch.setattr(service, 'stream', lambda *_: 'dedicated stream')
    monkeypatch.setattr(chat_service, '_run_chat_with_parse_status', general)
    monkeypatch.setattr(chat_service, '_task_profile_inputs', lambda *_: pytest.fail('general routing leaked'))
    monkeypatch.setattr(chat_service, '_cfg', {'dynamic_prompt_modules': False})
    request = request_for(agent_profile=profile)
    request.runtime.skip_sensitive_filter = True
    request.runtime.context_usage_preview = True
    assert asyncio.run(chat_service.handle_chat(request)) == {'profile': 'topic_explainer'}
    request.runtime.context_usage_preview = False
    assert asyncio.run(chat_service.handle_chat(request)) == 'dedicated stream'
    assert asyncio.run(chat_service.handle_chat(request_for())) == {'profile': 'general'}
    general.assert_awaited_once()


def test_drafts_survive_failure_without_replacing_published_revision(tmp_path):
    from lazymind.chat.service.topic_explainer.document import Document, DocumentStore

    store = DocumentStore(tmp_path)
    first = Document(store, 'alice', 'thread')
    first.write('work', '<h1>Original</h1><svg><circle r="2"/></svg>')
    first.publish('A < B', 'en" attack="x', '', 'console.log("ok")')
    assert 'Original' in first.commit()
    failed = Document(store, 'alice', 'thread')
    failed.write('work', '<h1>Revised</h1>')
    failed.publish('Revised', 'en', '', '')
    resumed = Document(store, 'alice', 'thread')
    assert 'Original' in resumed.state['published']['html']
    assert 'data-lazymind-topic-explainer' in resumed.state['published']['html']
    assert 'A &lt; B' in resumed.state['published']['html']
    assert 'en&quot; attack=&quot;x' in resumed.state['published']['html']
    assert 'Revised' in resumed.inspect('work')['html']
    assert Document(store, 'bob', 'thread').inspect()['sections'] == []
    assert Document(store, 'alice', 'another').inspect()['sections'] == []
    with pytest.raises(ValueError):
        Document(store, '../alice', 'thread')
    resumed.publish('Revised', 'en', '', '')
    assert 'Revised' in resumed.commit()
    assert Document(store, 'alice', 'thread').state['published']['version'] == 2


def test_legacy_draft_can_be_revised_in_place(tmp_path):
    from lazymind.chat.service.topic_explainer.document import Document, DocumentStore

    store = DocumentStore(tmp_path)
    legacy = tmp_path / 'alice' / 'knowledge-explainer' / 'existing' / 'document.json'
    legacy.parent.mkdir(parents=True)
    legacy.write_text(json.dumps({'version': 3, 'sections': {'intro': '<p>Previous draft</p>'},
                                  'plan': '', 'published': None}))
    document = Document(store, 'alice', 'existing')
    assert 'Previous draft' in document.inspect('intro')['html']
    document.write('intro', '<p>Revised</p>')
    assert json.loads(legacy.read_text())['sections']['intro'] == '<p>Revised</p>'
    assert store.path('alice', 'new') == tmp_path / 'alice' / 'topic-explainer' / 'new' / 'document.json'


@pytest.mark.parametrize('marker', ['technical', 'topic'])
def test_publication_markers_are_recognized_in_history_and_normalized_on_publish(marker):
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.publishing import prepare_html

    html = f'<html data-lazymind-{marker}-explainer><body><h1>Example</h1></body></html>'
    fence = chr(96) * 3
    assert service._ARTIFACT.fullmatch(f'{fence}html\n{html}\n{fence}')
    _, published = prepare_html(html, '/work/article.html', lambda _: '')
    assert 'data-lazymind-topic-explainer' in published
    assert 'data-lazymind-technical-explainer' not in published


def test_tool_plan_and_source_authorization(tmp_path, monkeypatch):
    from lazyllm.tools.agent import ToolExecutionError
    from lazymind.chat.service.topic_explainer import service, sources
    from lazymind.chat.service.topic_explainer.document import DocumentStore
    from lazymind.chat.service.topic_explainer.workspace import ExplainerWorkspace

    request = request_for(agent_profile='topic_explainer')
    request.runtime.mcp_config = [{'name': 'forbidden'}]
    request.runtime.model_fallback_candidates = [{'candidate_id': 'backup'}]
    request.explicit_resource_bindings.skill_names = ['forbidden']
    request.explicit_resource_bindings.knowledge_base_ids = ['selected']
    request.message.history = [{'role': 'user', 'content': 'Earlier question'}]
    request.message.files = {'1': ['example.txt', 'outside.txt']}
    valid = tmp_path / 'example.txt'
    valid.write_text('Primary evidence.', encoding='utf-8')

    def resolve(paths):
        if paths == ['example.txt']:
            return [str(valid)]
        raise OSError('outside mount')

    monkeypatch.setattr(sources, 'validate_and_resolve_files', resolve)
    monkeypatch.setattr(sources, 'parse_attachment_content', lambda path, **_: valid.read_text())
    monkeypatch.setattr(sources, 'get_core_api', lambda *_, **__: (_ for _ in ()).throw(OSError()))
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request)
    plan = service.build_plan(request, request.message.query, workspace)
    from lazyllm.tools.agent.toolsManager import ToolGroup
    assert len([tool for tool in plan.tools if isinstance(tool, ToolGroup)]) == 1
    tools = {tool.__name__: tool for tool in plan.tools if not isinstance(tool, ToolGroup)}
    assert set(tools) == {
        'list', 'read', 'grep', 'write', 'edit', 'view_image', 'publish', 'calculator', 'url_fetch', 'ask_user',
    }
    assert plan.execution_options.skills is False
    assert plan.execution_options.enable_builtin_tools is False
    assert plan.execution_options.model_context_provider is None
    assert plan.execution_options.persist_model_context is False
    assert plan.execution_options.tool_state_scope == 'topic_explainer'
    assert plan.execution_options.model_candidates == ({'candidate_id': 'backup'},)
    assert plan.history[0]['content'] == 'Earlier question'
    assert tools['calculator']('(12 * 13) / 6') == '26'
    with pytest.raises(ToolExecutionError):
        tools['calculator']('open(1)')
    assert tools['list']('/sources/attachments')['entries'][0]['name'] == 'example.txt'
    assert 'Primary evidence' in tools['read']('/sources/attachments/attachment-1')['text']
    with pytest.raises(ToolExecutionError, match='unavailable'):
        tools['read']('/sources/attachments/attachment-2')
    with pytest.raises(ToolExecutionError, match='Unknown source'):
        tools['read']('/sources/skills/secret')
    with pytest.raises(ToolExecutionError, match='selected'):
        tools['read']('/sources/knowledge/other/doc')
    with pytest.raises(ToolExecutionError, match='unavailable'):
        tools['read']('/sources/knowledge/selected/doc')
    with pytest.raises(ToolExecutionError, match='read-only'):
        tools['write']('/sources/attachments/attachment-1', 'tampered')
    with pytest.raises(ToolExecutionError, match='traversal'):
        tools['read']('/work/../../secret')


def test_native_agent_publishes_and_resumes_with_only_scoped_tools(provider, monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore
    from lazymind.chat.service.topic_explainer.workspace import ExplainerWorkspace

    def call(name, **arguments):
        return {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [{
            'index': 0, 'id': 'call-' + name, 'type': 'function',
            'function': {'name': name, 'arguments': json.dumps(arguments)},
        }]}}

    model = 'model-b'
    provider.script[model] = [
        call('write', path='/work/article.html', content='<style>main{color:teal}</style>'
             '<h1>Mechanism</h1><svg aria-label="Flow"></svg><script>console.log(`diagram`)</script>'),
        call('calculator', expression='(12 * 13) / 6'),
        call('publish', path='/work/article.html', title='Explanation', language='en'),
        call('read', path='/work/article.html'),
        call('edit', path='/work/article.html', old_text='Mechanism', new_text='Refined mechanism'),
        call('publish', path='/work/article.html', title='Explanation', language='en'),
        call('write', path='/work/article.html', content='<h1>Unfinished revision</h1>'),
        {'finish': 'length', 'message': {'role': 'assistant', 'content': 'Incomplete draft.'}},
        {'finish': 'stop', 'message': {'role': 'assistant', 'content': 'One intermediate step.'}},
    ]
    provider.script[model][0]['message']['content'] = 'I will trace one value through the example.'
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=provider.url, api_key='test'))
    request = request_for(agent_profile='topic_explainer', session_id='topic-explainer-native')
    request.runtime.llm_config = provider.config(model)
    request.runtime.skip_sensitive_filter = True
    request.runtime.mcp_config = [{'name': 'MCP_POISON'}]
    request.agent.loaded_skills = [{'name': 'SKILL_POISON'}]
    request.document_context = {'prompt': 'CONTEXT_POISON'}
    workspace = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request)
    workspace.write('/work/notes.md', 'PRIVATE_NOTES_POISON: optional outline and research notes')

    async def stream():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    request.runtime.context_prompt_export = True
    prompt = asyncio.run(chat_service.handle_chat(request))['prompt_markdown']
    assert 'dedicated Topic Explainer' in prompt
    assert 'publish' in prompt
    assert 'save_plan' not in prompt and 'write_section' not in prompt
    assert 'PRIVATE_NOTES_POISON' not in prompt
    assert provider.requests == []
    request.runtime.context_prompt_export = False
    first = asyncio.run(stream())
    assert first[-1]['runtime_event']['data']['status'] == 'completed', first
    artifact = ''.join(frame.get('text') or '' for frame in first)
    assert artifact.count('I will trace one value through the example.') == 1
    assert artifact.index('I will trace one value') < artifact.index('<tool_call>')
    assert artifact.count('`html\n<!doctype html>') == 1
    assert 'Publication prepared.' not in artifact.split('</tool_result>')[-1]
    assert '<tp ' in artifact and '<trp ' in artifact
    assert '<tool_call>' in artifact and '<tool_result>' in artifact
    assert 'calculator' in artifact
    assert '```html\n<!doctype html>' in artifact
    assert 'data-lazymind-topic-explainer' in artifact
    assert 'console.log(`diagram`)' in artifact
    assert 'PRIVATE_NOTES_POISON' not in artifact
    request.message.history = [{'role': 'user', 'content': 'Explain the mechanism.'},
                               {'role': 'assistant', 'content': artifact}]
    request.message.query = 'Refine the mechanism.'
    revised = asyncio.run(stream())
    assert revised[-1]['runtime_event']['data']['status'] == 'completed', revised
    revised_artifact = ''.join(frame.get('text') or '' for frame in revised)
    assert 'Refined mechanism' in revised_artifact
    assert 'main{color:teal}' in revised_artifact
    assert 'console.log(`diagram`)' in revised_artifact
    assert chat_service._active_sessions.get('thread') is None
    request.message.query = 'Revise it a second time.'
    incomplete = asyncio.run(stream())
    assert incomplete[-1]['runtime_event']['data']['status'] == 'interrupted', incomplete
    saved = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request)
    assert 'Unfinished revision' in saved.state['files']['/work/article.html']
    assert 'Refined mechanism' in saved.state['published']['html']
    assert 'html\n<!doctype html>' not in ''.join(frame.get('text') or '' for frame in incomplete)
    request.message.query = 'What comes next?'
    answer = asyncio.run(stream())
    assert answer[-1]['runtime_event']['data']['status'] == 'completed', answer
    assert ''.join(frame.get('text') or '' for frame in answer) == 'One intermediate step.'
    names = {'list', 'read', 'grep', 'write', 'edit', 'view_image', 'publish', 'calculator', 'url_fetch', 'ask_user'}
    assert len(provider.requests) == 9
    for payload in provider.requests:
        exposed = {tool['function']['name'] for tool in payload['tools']}
        assert names <= exposed
        assert len(exposed - names) == 1
        assert next(iter(exposed - names)).startswith('get_')
        assert 'POISON' not in json.dumps(payload)
        publish_parameters = next(tool['function']['parameters'] for tool in payload['tools']
                                  if tool['function']['name'] == 'publish')
        assert set(publish_parameters['required']) == {'path'}
    assert any(message.get('role') == 'tool' and '26' in message.get('content', '')
               for message in provider.requests[2]['messages'])
    assert 'Explain the mechanism.' in json.dumps(provider.requests[3]['messages'])
    assert 'console.log' not in json.dumps(provider.requests[3]['messages'])
    assert 'aria-label' in json.dumps(provider.requests[4]['messages'])

    from lazymind.chat.engine.agent_runtime import request_cancel

    original_write = ExplainerWorkspace.write

    def write_and_stop(self, path, content, append=False):
        result = original_write(self, path, content, append)
        request_cancel(request.conversation.session_id)
        return result

    monkeypatch.setattr(ExplainerWorkspace, 'write', write_and_stop)
    provider.script[model].append(call('write', path='/work/article.html', content='<h1>Cancelled revision</h1>'))
    request.message.query = 'Revise it again.'
    stopped = asyncio.run(stream())
    assert stopped[-1]['runtime_event']['data']['status'] == 'cancelled'
    saved = ExplainerWorkspace(DocumentStore(tmp_path), 'alice', 'thread', request)
    assert 'Cancelled revision' in saved.state['files']['/work/article.html']
    assert 'Refined mechanism' in saved.state['published']['html']
    assert chat_service._active_sessions.get('thread') is None


def test_new_explanation_reads_upload_then_waits_for_outline_and_resumes(provider, monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import service, sources
    from lazymind.chat.service.topic_explainer.document import DocumentStore

    model = 'model-b'
    store = DocumentStore(tmp_path / 'drafts')
    upload = tmp_path / 'notes.txt'
    upload.write_text('The study compares partitioned tensors.')
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda paths: [str(upload)])
    monkeypatch.setattr(sources, 'parse_attachment_content', lambda *_args, **_kwargs: upload.read_text())
    monkeypatch.setattr(service, 'DocumentStore', lambda: store)
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=provider.url, api_key='test'))
    request = request_for(agent_profile='topic_explainer', session_id='explainer-questions')
    request.runtime.skip_sensitive_filter = True
    request.runtime.llm_config = provider.config(model)
    request.message.files = {'1': [str(upload)]}
    request.message.query = 'Explain the attached experiment.'
    outline = 'From a single tensor to partitioning, then memory use'

    def call(name, **arguments):
        return {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [{
            'index': 0, 'id': 'call-' + name, 'type': 'function',
            'function': {'name': name, 'arguments': json.dumps(arguments)},
        }]}}
    provider.script[model] = [
        call('read', path='/sources/attachments/attachment-1'),
        call('ask_user', questions=[
            {'id': 'background', 'type': 'text', 'text': 'Which tensor operations are familiar?',
             'reason': 'Choose the starting example.', 'required': True},
            {'id': 'outline', 'type': 'single', 'text': outline, 'choices': ['Use this outline'],
             'reason': 'Set the reading order.', 'required': True},
        ]),
        call('read', path='/sources/attachments/attachment-1'),
        call('write', path='/work/article.html', content='<h1>Partitioned tensors</h1>'),
        call('publish', path='/work/article.html'),
    ]

    async def stream():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    waiting = asyncio.run(stream())
    card, = [frame['ask_pending'] for frame in waiting if frame.get('ask_pending')]
    assert [item['id'] for item in card['questions']] == ['background', 'outline']
    assert waiting[-1]['runtime_event']['data']['reason'] == 'awaiting_user_input', waiting
    assert not store.path('alice', 'thread').exists()
    preview = ''.join(frame.get('text') or '' for frame in waiting)
    assert '讲解尚未发布' not in preview and 'Waiting for answer on next turn' not in preview.split('</tool_result>')[-1]
    first_tools = {tool['function']['name'] for tool in provider.requests[0]['tools']}
    assert first_tools == {'list', 'read', 'grep', 'view_image', 'ask_user'}
    # Core includes the submitted form in the previous ask_user tool result.
    import re
    answer = 'I know vectors. Start with a two-element tensor.'

    def submit(match):
        payload = json.loads(match.group(1))
        if payload['name'] == 'ask_user':
            payload['result'] = answer
        return '<tool_result>' + json.dumps(payload) + '</tool_result>'
    submitted = re.sub(r'<tool_result>(.*?)</tool_result>', submit, preview, flags=re.DOTALL)
    request.message.history = [{'role': 'user', 'content': request.message.query},
                               {'role': 'assistant', 'content': submitted}]
    request.message.query = 'Use the proposed outline.'
    finished = asyncio.run(stream())
    assert finished[-1]['runtime_event']['data']['reason'] == 'normal', finished
    assert 'Partitioned tensors' in store.read(store.path('alice', 'thread'))['published']['html']
    messages = json.dumps(provider.requests[2]['messages'])
    assert outline in messages and answer in messages and 'Explain the attached experiment.' in messages
    assert 'The study compares partitioned tensors.' in json.dumps(provider.requests[3]['messages'])


def test_explainer_preserves_model_output_boundaries_on_fallback(provider, monkeypatch, tmp_path):
    from fallback_test_support import broken_output, candidate, sse_frame
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore

    primary, backup = (candidate(provider, model) for model in ('model-a', 'model-b'))
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model='model-a', type='llm', url=provider.url, api_key='test'))
    request = request_for(agent_profile='topic_explainer', session_id='explainer-stream-fallback')
    request.runtime.skip_sensitive_filter = True
    request.runtime.llm_config = primary.llm_config
    request.runtime.model_fallback_current_id = primary.candidate_id
    request.runtime.model_fallback_candidates = [vars(primary), vars(backup)]
    request.message.history = [{'role': 'user', 'content': 'Check the calculation.'}]
    provider.script['model-a'] = [{'message': {'role': 'assistant', 'content': ''}, 'frames': [
        sse_frame({'content': 'Checking the sum.\n'}),
        sse_frame({'tool_calls': [{'id': 'sum', 'index': 0, 'type': 'function', 'function': {
            'name': 'calculator', 'arguments': '{"expression":"2+2"}',
        }}]}, finish='tool_calls'),
    ]}, broken_output()]
    provider.script['model-b'] = [{'message': {'role': 'assistant', 'content': 'The sum is four.'}}]

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['reason'] == 'normal'
    boundaries = [(output['call_index'], output['phase']) for frame in frames
                  if (output := frame.get('model_output') or {}).get('phase')]
    assert boundaries == [(1, 'begin'), (1, 'commit'), (2, 'begin'), (2, 'rollback'), (3, 'begin'), (3, 'commit')]
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert text.count('Checking the sum.') == text.count('The sum is four.') == 1
    assert text.index('Checking the sum.') < text.index('<tool_call>')
    assert any(frame.get('model_output', {}).get('call_index') == 1 and 'Checking the sum.' in (frame.get('text') or '')
               for frame in frames)
    previews = [frame for frame in frames if 'BAD-' in (frame.get('text') or frame.get('think') or '')]
    assert previews and all(frame['model_output']['call_index'] == 2 for frame in previews)
    assert any(frame.get('think') for frame in previews) and any(frame.get('text') for frame in previews)


@pytest.mark.parametrize('profile', ['topic_explainer', 'knowledge_explainer'])
def test_profile_endpoints_require_core_authentication(monkeypatch, profile):
    from fastapi import HTTPException
    from lazymind.chat.api import chat_routes, knowledge_search_routes

    monkeypatch.setattr(knowledge_search_routes, 'expected_internal_token', lambda: 'trusted-core')
    service = AsyncMock()
    service.handle_chat.return_value = {'accepted': True}
    monkeypatch.setattr(chat_routes, '_chat_service', AsyncMock(return_value=service))
    request = request_for(agent_profile=profile)
    for endpoint in (chat_routes.chat, chat_routes.context_prompt, chat_routes.context_usage):
        with pytest.raises(HTTPException) as denied:
            asyncio.run(endpoint(request))
        assert denied.value.status_code == 401
        assert asyncio.run(endpoint(request, 'trusted-core')) == {'accepted': True}
    assert asyncio.run(chat_routes.chat(request_for())) == {'accepted': True}


def test_publication_text_stays_below_core_sse_frame_limit():
    from lazymind.chat.service.topic_explainer import service

    html = '<main>' + '中🌱\"\n' * 150_000 + '</main>'
    chunks = list(service._text_frames(html))
    assert len(chunks) > 1
    assert all(len(json.dumps(frame)) < 512 * 1024 for frame in chunks)
    assert ''.join(frame['text'] for frame in chunks) == html


@pytest.mark.parametrize('field', ['text', 'think'])
def test_large_provisional_delta_keeps_rollback_identity_on_every_chunk(field):
    from lazymind.chat.service.topic_explainer import service

    identity = {'run_id': 'review', 'call_index': 2}
    message = '中🌱' * 18000
    chunks = list(service._chunk_frame({field: message, 'sources': [], 'model_output': identity}))
    assert len(chunks) > 1 and all(frame['model_output'] == identity for frame in chunks)
    assert ''.join(frame[field] for frame in chunks) == message


def test_stale_editor_cannot_overwrite_another_turn(tmp_path):
    from lazyllm.tools.agent import ToolExecutionError
    from lazymind.chat.service.topic_explainer.document import Document, DocumentStore

    store = DocumentStore(tmp_path)
    active = Document(store, 'alice', 'thread')
    stale = Document(store, 'alice', 'thread')
    active.write('first', '<h1>First version</h1>')
    with pytest.raises(ToolExecutionError, match='another turn'):
        stale.write('first', '<h1>Other version</h1>')
    assert Document(store, 'alice', 'thread').inspect('first')['html'] == '<h1>First version</h1>'


def test_knowledge_result_has_readable_locator_and_rechecks_document_scope(monkeypatch):
    from unittest.mock import Mock
    from lazymind.chat.engine.tools.lazy_kb import KBToolkit
    from lazymind.chat.service.topic_explainer import sources

    request = request_for(agent_profile='topic_explainer')
    request.retrieval.filters = {'kb_id': 'selected'}
    mock_search = Mock(return_value=[
        {'kb_id': 'selected', 'doc_id': 'study', 'file_name': 'Study.pdf', 'text': 'First result.',
         'metadata': {'storage_path': '/private/store'}},
        {'kb_id': 'other', 'doc_id': 'secret', 'text': 'Hidden result.'},
    ])
    monkeypatch.setattr(KBToolkit, 'kb_search', mock_search)
    mock_read = Mock(return_value={'dataset_id': 'selected', 'document_id': 'study',
                                   'file_name': 'Study.pdf', 'content': {'text': 'Page 4\nFinding'}})
    monkeypatch.setattr(sources, 'get_core_api', mock_read)
    mock_catalog = Mock(return_value={'response': {
        'documents': [{'dataset_id': 'selected', 'document_id': 'study', 'display_name': 'Study.pdf',
                       'file_system_path': '/private/catalog'}],
        'next_page_token': 'page-2',
    }})
    monkeypatch.setattr(sources, 'post_core_api', mock_catalog)
    _, read, search, list_documents = sources.build_source_tools(request)
    catalog = list_documents('selected', keyword='study')
    assert catalog['documents'] == [{'document_id': 'study', 'name': 'Study.pdf'}]
    assert catalog['next_page_token'] == 'page-2'
    mock_catalog.assert_called_once_with('/documents:listByDatasets', {
        'dataset_ids': ['selected'], 'keyword': 'study', 'page_size': 20, 'page_token': '',
    }, user_id='alice')
    result = search('method')
    assert [hit['title'] for hit in result['hits']] == ['Study.pdf']
    assert 'storage_path' not in str(result)
    hit = result['hits'][0]
    first = read(hit['kb_id'], hit['doc_id'], limit=1)
    assert 'Page 4' in first['text']
    assert first['next_offset'] == 2
    assert 'Finding' in read(hit['kb_id'], hit['doc_id'], offset=2)['text']
    mock_read.assert_called_once_with('/datasets/selected/documents/study:read', user_id='alice')
    mock_search.assert_called_once_with('method', kb_ids=['selected'], image_topk=0, k_max=8)


def test_pdf_source_distinguishes_unknown_and_verified_page_locations(monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import sources

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['example.pdf']}
    local = tmp_path / 'example.pdf'
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: [str(local)])
    monkeypatch.setattr(sources, 'parse_pdf_pages', lambda _, **__: [(0, 'Unlocated text'), (3, 'Located text')])
    _, read, *_ = sources.build_source_tools(request)

    text = read('attachment-1')['text']
    assert '[PDF text; page unavailable]' in text
    assert 'Unlocated text' in text
    assert '[PDF page 0]' not in text
    assert '[PDF page 3]' in text
    assert 'Located text' in text


@pytest.mark.parametrize('ocr_type', ['none', 'mineru', 'paddleocr', 'paddle'])
def test_pdf_source_numbers_physical_pages_for_native_and_ocr_readers(ocr_type, monkeypatch, tmp_path):
    from lazymind.chat.engine.document_extractor import ExtractedDocumentNode, LocalDocumentReader
    from lazymind.chat.service.topic_explainer import service, sources
    from lazyllm.tools.rag.readers.reader_config_inject import inject_reader_config

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['example.pdf']}
    request.runtime.ocr_config = {'ocr_type': ocr_type}
    local = tmp_path / 'example.pdf'
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: [str(local)])
    monkeypatch.setattr(LocalDocumentReader, '_read_pdf', staticmethod(lambda _: [
        ExtractedDocumentNode('First native page', {'page': 1, 'page_label': '1'}),
        ExtractedDocumentNode('Native section', {'page': 12, 'page_label': '12'}),
    ]))
    monkeypatch.setattr(LocalDocumentReader, '_read_ocr', staticmethod(lambda _: [
        ExtractedDocumentNode('First OCR page', {'page': 0}),
        ExtractedDocumentNode('OCR section', {'page': 11}),
    ]))

    with service._session(f'physical-page-test-{ocr_type}'):
        inject_reader_config(ocr_config=request.runtime.ocr_config)
        _, read, *_ = sources.build_source_tools(request)
        text = read('attachment-1')['text']

        assert '[PDF page 1]\n2: First native page' in text
        assert '[PDF page 12]' in text
        assert 'Native section' in text
        assert read('attachment-1', offset=5, limit=1)['pdf_location_at_offset'] == '[PDF page 12]'
        if ocr_type != 'none':
            ocr = read('attachment-1', use_ocr=True, offset=5, limit=1)
            assert 'OCR section' in ocr['text']
            assert ocr['pdf_location_at_offset'] == '[OCR text starting at PDF page 12; span unverified]'
            assert 'cite exact pages only from native extraction' in ocr['source_note']
            monkeypatch.setattr(LocalDocumentReader, '_read_pdf', staticmethod(lambda _: []))
            _, fallback_read, *_ = sources.build_source_tools(request)
            fallback = fallback_read('attachment-1', offset=5, limit=1)
            assert fallback['pdf_location_at_offset'] == ocr['pdf_location_at_offset']


@pytest.mark.parametrize('ocr_type', ['mineru', 'none'])
def test_pdf_source_falls_back_when_native_extraction_raises(ocr_type, monkeypatch, tmp_path):
    from unittest.mock import Mock
    from lazyllm.tools.agent import ToolExecutionError
    from lazymind.chat.service.topic_explainer import sources

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['scan.pdf']}
    request.runtime.ocr_config = {'ocr_type': ocr_type}
    path = str(tmp_path / 'scan.pdf')
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: [path])
    parse = Mock(side_effect=[RuntimeError('native extraction failed'), [(4, 'OCR recovery')]])
    monkeypatch.setattr(sources, 'parse_pdf_pages', parse)
    _, read, *_ = sources.build_source_tools(request)

    if ocr_type == 'mineru':
        assert 'OCR recovery' in read('attachment-1')['text']
        assert parse.call_count == 2
        parse.assert_called_with(path, ocr_page_index=True)
    else:
        with pytest.raises(ToolExecutionError, match='unavailable'):
            read('attachment-1')
        assert parse.call_count == 1


@pytest.mark.parametrize('selector', ['body>section', 'body > main > section[data-section-key]'])
def test_publication_documents_section_wrappers_and_keeps_styles_overridable(selector, tmp_path):
    from bs4 import BeautifulSoup
    from lazymind.chat.service.topic_explainer.document import Document, DocumentStore

    document = Document(DocumentStore(tmp_path), 'alice', 'thread')
    tools = {tool.__name__: tool for tool in document.tools()}
    tools['write_section']('introduction', '<header class="hero"><h1>Mechanism</h1></header>')
    authored_css = selector + '{max-width:1060px;margin:0 auto;padding:0 24px}'
    tools['publish_html']('Mechanism', 'en', authored_css)
    published = BeautifulSoup(document.commit(), 'html.parser')

    wrapper_selector = 'body > main > section[data-section-key]'
    sections = published.select(wrapper_selector)
    assert [section['data-section-key'] for section in sections] == ['introduction']
    assert sections[0].select_one('header.hero > h1').get_text() == 'Mechanism'
    for name in ('write_section', 'publish_html'):
        assert wrapper_selector in tools[name].__doc__
    assert bool(published.select(selector)) == (selector == wrapper_selector)
    baseline, authored, reader = [style.get_text() for style in published.select('head > style')]
    assert '#lm-reader' in reader
    assert '@layer lazymind-defaults' in baseline
    assert 'max-inline-size:' in baseline
    assert 'padding-inline:' in baseline
    assert authored == authored_css
    assert tools['inspect_document'](include_style=True)['css'] == authored_css


def test_publication_style_defaults_preserve_and_allow_clearing(tmp_path):
    from lazymind.chat.service.topic_explainer.document import Document, DocumentStore

    store = DocumentStore(tmp_path)
    first = Document(store, 'alice', 'thread')
    tools = {tool.__name__: tool for tool in first.tools()}
    tools['write_section']('work', '<h1>Original</h1>')
    tools['publish_html']('Explanation', 'en')
    first.commit()
    assert first.inspect(include_style=True)['css'] == ''
    assert first.inspect(include_style=True)['javascript'] == ''

    tools['publish_html']('Explanation', 'en', 'main{color:teal}', 'console.log("demo")')
    first.commit()
    revised = Document(store, 'alice', 'thread')
    tools = {tool.__name__: tool for tool in revised.tools()}
    tools['write_section']('work', '<h1>Revised</h1>')
    tools['publish_html']('Explanation', 'en', css='')
    html = revised.commit()
    assert 'Revised' in html
    assert 'color:teal' not in html
    assert 'console.log("demo")' in html
    assert '@layer lazymind-defaults' in html

    tools['publish_html']('Explanation', 'en', javascript='')
    html = revised.commit()
    assert 'console.log("demo")' not in html
    assert revised.inspect(include_style=True)['javascript'] == ''


def test_pdf_source_compacts_native_layout_spacing_and_retains_page_context(monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import sources

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['layout.pdf']}
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: [str(tmp_path / 'layout.pdf')])
    padded = ' ' * 3200
    native = (
        f'{padded}Title{padded}Right label  \n'
        '  \u200b\n\n  \u2060  \n'
        'if x:\n    run(x)  \n        log(x)\n'
        '  label    value\n'
    )
    monkeypatch.setattr(sources, 'parse_pdf_pages', lambda _, **__: [(2, native), (5, '\ufeff  '), (7, 'Next page')])
    _, read, *_ = sources.build_source_tools(request)

    result = read('attachment-1')
    assert result['eof']
    assert result['text'].splitlines()[:10] == [
        '1: [PDF page 2]', '2:                 Title    Right label', '3: ',
        '4: if x:', '5:     run(x)', '6:         log(x)', '7:   label    value',
        '8: ', '9: [PDF page 7]', '10: Next page',
    ]
    assert read('attachment-1', offset=5, limit=2)['pdf_location_at_offset'] == '[PDF page 2]'
    assert read('attachment-1', offset=10, limit=1)['pdf_location_at_offset'] == '[PDF page 7]'


def test_source_search_returns_literal_bounded_hits_with_readable_page_locators(monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import sources

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['layout.pdf']}
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: [str(tmp_path / 'layout.pdf')])
    monkeypatch.setattr(sources, 'parse_pdf_pages', lambda _, **__: [
        (2, '13x35 is not the answer'),
        (7, 'Introduction\nMeasured 13.35 in this configuration.\nConditions apply.'),
        (8, '\n'.join(f'13.35 example {i}' for i in range(20))),
    ])
    _, read, *_ = sources.build_source_tools(request)

    found = read('attachment-1', query='13.35')
    assert found['total'] == 21
    assert found['truncated']
    assert len(found['matches']) == 10
    match = found['matches'][0]
    assert match['pdf_location'] == '[PDF page 7]'
    assert 'Measured 13.35' in match['text']
    window = read('attachment-1', offset=match['line'], limit=2)
    assert window['pdf_location_at_offset'] == match['pdf_location']
    assert 'Conditions apply.' in window['text']
    more = read('attachment-1', query='13.35', offset=found['next_offset'])
    assert more['matches'][0]['line'] > found['matches'][-1]['line']
    assert read('attachment-1', query='.*')['matches'] == []


def test_visual_pdf_page_is_scoped_bounded_cached_and_cleaned(monkeypatch, tmp_path):
    import fitz
    from pathlib import Path
    from lazyllm.tools import ToolManager
    from lazyllm.tools.agent import ToolExecutionError
    from lazymind.chat.engine.agent_runtime import UserCancelledError
    from lazymind.chat.service.topic_explainer import sources
    from lazymind.chat.service.utils import file_validation
    from lazymind.vision_model import VisionModelUnavailable

    path = tmp_path / 'diagram.pdf'
    with fitz.open() as pdf:
        first = pdf.new_page()
        first.insert_text((40, 40), 'A native text page.')
        sample_image = first.get_pixmap(matrix=fitz.Matrix(.1, .1)).tobytes('png')
        second = pdf.new_page(width=3000, height=1500)
        second.insert_text((40, 40), 'A page with a raster diagram.')
        second.insert_image(fitz.Rect(30, 60, 100, 160), stream=sample_image)
        pdf.save(path)
    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': [str(path), '/ungranted/path.pdf']}
    monkeypatch.setattr(file_validation, 'MOUNT_BASE_DIR', str(tmp_path))
    observed = []

    def inspect_image(image_path, *, priority, instruction):
        with fitz.open(image_path) as image:
            assert max(image[0].rect.width, image[0].rect.height) <= 2048
        observed.append(Path(image_path))
        assert 'Read the axis values' in instruction
        return 'The raster shows a label.'

    monkeypatch.setattr(sources, 'extract_image_description', inspect_image, raising=False)
    _, read, *_ = sources.build_source_tools(request)
    text = read('attachment-1')
    assert text['image_pages'] == [2]
    assert text['image_pages_in_window'] == [2]
    assert 'omit raster charts' in text['source_note']
    assert read('attachment-1', limit=2)['image_pages_in_window'] == []
    native_tool = ToolManager([read])._tool_call['read_source']
    for _ in range(2):
        result = native_tool({
            'source_id': 'attachment-1', 'visual_page': 2, 'visual_question': 'Read the axis values',
            'offset': 0, 'limit': 0,
        })
        assert result['physical_page'] == 2
        assert result['source_kind'] == 'vision_model_observation'
        assert 'raster shows a label' in result['observation']
    assert len(observed) == 1 and not observed[0].exists()
    for kwargs in ({'visual_page': -1}, {'visual_page': 3}, {'visual_page': 1, 'query': 'plot'},
                   {'visual_question': 'no page'}):
        with pytest.raises(ToolExecutionError):
            read('attachment-1', **kwargs)
    with pytest.raises(ToolExecutionError, match='query'):
        read('attachment-1', visual_page=1, query='plot')
    with pytest.raises(ToolExecutionError, match='use_ocr'):
        read('attachment-1', visual_page=1, use_ocr=True)
    with pytest.raises(ToolExecutionError, match='document_id'):
        read('attachment-1', visual_page=1, document_id='kb-document')
    for identifier in ('/ungranted/path.pdf', 'attachment-2'):
        with pytest.raises(ToolExecutionError):
            read(identifier, visual_page=1)

    def unavailable(image_path, **_):
        observed.append(Path(image_path))
        raise VisionModelUnavailable('unconfigured')

    monkeypatch.setattr(sources, 'extract_image_description', unavailable)
    with pytest.raises(ToolExecutionError, match='vision model'):
        read('attachment-1', visual_page=1)
    assert len(observed) == 2 and not observed[-1].exists()

    def interrupted(image_path, **_):
        observed.append(Path(image_path))
        raise UserCancelledError()

    monkeypatch.setattr(sources, 'extract_image_description', interrupted)
    with pytest.raises(UserCancelledError):
        read('attachment-1', visual_page=1)
    assert len(observed) == 3 and not observed[-1].exists()


@pytest.mark.parametrize('file_type', ['pdf', 'png'])
@pytest.mark.parametrize(('dedicated_vision', 'backup_vision'),
                         [(False, True), (True, True), (True, False), (False, False)])
def test_visual_reads_follow_committed_fallback_or_explicit_vision_role(
    file_type, dedicated_vision, backup_vision, provider, monkeypatch, tmp_path,
):
    import fitz
    from fallback_test_support import candidate
    from lazymind.chat.engine import attachment_reader
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore
    from lazymind.chat.service.utils import file_validation

    path = tmp_path / f'chart.{file_type}'
    with fitz.open() as pdf:
        page = pdf.new_page(width=100, height=100)
        if file_type == 'pdf':
            pdf.save(path)
        else:
            page.get_pixmap().save(path)
    monkeypatch.setattr(file_validation, 'MOUNT_BASE_DIR', str(tmp_path))
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    primary, backup = (candidate(provider, name) for name in ('model-a', 'model-b'))
    primary.llm_config['llm']['vision'] = True
    backup.llm_config['llm']['vision'] = backup_vision
    model_a = lazyllm.OnlineChatModule(
        source='openai', model='model-a', type='vlm', url=provider.url, api_key='test',
    )
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: model_a)

    def make_role_model(model, **_options):
        return lazyllm.OnlineChatModule(
            source='openai', model='model-v' if model == 'vlm' else 'model-a',
            type='vlm', url=provider.url, api_key='test',
        )

    monkeypatch.setattr(attachment_reader, 'AutoModel', make_role_model)
    provider.script['model-a'] = [{'error': 'service_unavailable', 'status': 503}]
    visual_call = {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [{
        'index': 0, 'id': 'call-read-page', 'type': 'function',
        'function': {'name': 'view_image', 'arguments': json.dumps({
            'path': '/sources/attachments/attachment-1',
            **({'page': 1, 'question': 'Read the raster label'} if file_type == 'pdf' else {}),
        })},
    }]}}
    observation = {'message': {'role': 'assistant', 'content': 'Observed measurement.'}}
    answer = {'message': {'role': 'assistant', 'content': 'Finished visual verification.'}}
    provider.script['model-b'] = [visual_call, answer]
    provider.script['model-v'] = [observation]
    request = request_for(agent_profile='topic_explainer', session_id='topic-explainer-vision-fallback')
    request.message.files = {'1': [str(path)]}
    request.runtime.skip_sensitive_filter = True
    request.runtime.llm_config = dict(primary.llm_config)
    if dedicated_vision:
        request.runtime.llm_config['vlm'] = {**provider.config('model-v')['llm'], 'type': 'vlm', 'vision': True}
    request.runtime.model_fallback_candidates = [vars(primary), vars(backup)]
    request.runtime.model_fallback_current_id = primary.candidate_id

    async def stream():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(stream())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed'
    assert any((frame.get('runtime_event') or {}).get('type') == 'model_switched' for frame in frames)
    if backup_vision:
        assert [payload['model'] for payload in provider.requests] == ['model-a', 'model-b', 'model-b']
        last = provider.requests[-1]['messages'][-1]
        assert last['role'] == 'user'
        pixels = next(block['image_url']['url'] for block in last['content'] if block['type'] == 'image_url')
        assert pixels.startswith('data:image/png;base64,iVBOR')
        assert 'data:image/png;base64' not in json.dumps(frames)
    elif dedicated_vision:
        visual_model = 'model-v'
        assert [payload['model'] for payload in provider.requests] == ['model-a', 'model-b', visual_model, 'model-b']
        assert 'image_url' in json.dumps(provider.requests[2]['messages'])
        assert 'Observed measurement.' in json.dumps(provider.requests[3]['messages'])
        assert 'model observation' in json.dumps(provider.requests[3]['messages'])
    else:
        assert [payload['model'] for payload in provider.requests] == ['model-a', 'model-b', 'model-b']
        messages = json.dumps(provider.requests[2]['messages'])
        if file_type == 'pdf':
            assert 'pdf_text_layout' in messages
        else:
            assert 'The active fallback model does not support vision.' in messages
        assert 'data:image/' not in messages


def test_long_visual_observation_is_recoverable_without_repeating_vision(monkeypatch):
    from lazymind.chat.service.topic_explainer import sources
    from lazymind.chat.engine.agent_runtime.compactors import is_oversized_tool_result

    request = request_for(agent_profile='topic_explainer')
    request.message.files = {'1': ['long.pdf']}
    monkeypatch.setattr(sources, 'validate_and_resolve_files', lambda _: ['long.pdf'])
    observation = '图中的每一条箭头都有明确起点和终点。' * 1600
    reads = []

    def visual(*args, **kwargs):
        reads.append(args)
        return observation

    monkeypatch.setattr(sources, '_read_pdf_visual', visual)
    _, read, *_ = sources.build_source_tools(request)
    offset, parts = 1, []
    while offset is not None:
        result = read('attachment-1', visual_page=1, offset=offset)
        assert not is_oversized_tool_result(json.dumps(result, ensure_ascii=False))
        parts.append(result['observation'])
        offset = result['next_offset']
    assert ''.join(parts) == observation
    assert len(reads) == 1


def test_generation_budget_stops_at_twenty_minutes_without_confusing_user_cancel():
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.engine.agent_runtime import UserCancelledError

    now = [100.0]
    budget = service._AuthoringBudget(started_at=100.0, clock=lambda: now[0], cancel_check=lambda _: False)
    now[0] = 700.0
    assert budget.check(None) is False
    now[0] = 1299.9
    assert budget.check(None) is False
    now[0] = 1300.0
    with pytest.raises(service._GenerationDeadlineExceeded):
        budget.check(None)
    assert not issubclass(service._GenerationDeadlineExceeded, UserCancelledError)


def test_deadline_after_publish_keeps_draft_without_committing(provider, monkeypatch, tmp_path):
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore
    from lazymind.chat.service.topic_explainer.workspace import ExplainerWorkspace
    import time

    model = 'model-b'

    def call(name, **arguments):
        return {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [{
            'index': 0, 'id': 'call-' + name, 'type': 'function',
            'function': {'name': name, 'arguments': json.dumps(arguments)},
        }]}}
    provider.script[model] = [call('publish', path='/work/article.html', title='Late draft', language='en')]
    request = request_for(agent_profile='topic_explainer', session_id='topic-explainer-deadline')
    request.runtime.llm_config = provider.config(model)
    request.runtime.skip_sensitive_filter = True
    store = DocumentStore(tmp_path)
    workspace = ExplainerWorkspace(store, 'alice', 'thread', request)
    workspace.write('/work/article.html', '<h1>Original publication</h1>')
    workspace.publish('/work/article.html')
    workspace.commit()
    workspace.write('/work/article.html', '<h1>Saved draft</h1>')
    now = [time.monotonic()]
    monkeypatch.setattr(service, 'DocumentStore', lambda: store)
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=provider.url, api_key='test'))
    budget_type = service._AuthoringBudget
    monkeypatch.setattr(service, '_authoring_clock', lambda started_at=None: budget_type(
        started_at=now[0], clock=lambda: now[0], cancel_check=lambda _: False))
    publish = ExplainerWorkspace.publish

    def late_publish(self, *args, **kwargs):
        result = publish(self, *args, **kwargs)
        now[0] += 1201
        return result
    monkeypatch.setattr(ExplainerWorkspace, 'publish', late_publish)

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]
    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['status'] == 'failed'
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert '20 分钟' in text and '```html' not in text
    saved = ExplainerWorkspace(store, 'alice', 'thread', request)
    assert 'Saved draft' in saved.state['files']['/work/article.html']
    assert 'Original publication' in saved.state['published']['html']
    assert len(provider.requests) == 1
    assert chat_service._active_sessions.get('thread') is None


@pytest.mark.parametrize('selection', ['pinned', 'other', 'initial_switch'])
def test_pinned_model_cannot_fall_back(provider, monkeypatch, tmp_path, selection):
    from fallback_test_support import candidate
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore

    primary, backup = (candidate(provider, name) for name in ('model-a', 'model-b'))
    current = backup if selection == 'other' else primary
    monkeypatch.setenv('LAZYMIND_TOPIC_EXPLAINER_PINNED_CANDIDATE', primary.candidate_id)
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=current.model_id, type='llm', url=provider.url, api_key='test'))
    provider.script['model-a'] = [{'error': 'service_unavailable', 'status': 503}]
    request = request_for(agent_profile='topic_explainer', session_id='topic-pinned-model')
    request.runtime.llm_config = current.llm_config
    request.runtime.model_fallback_current_id = current.candidate_id
    request.runtime.model_fallback_candidates = [vars(primary), vars(backup)]
    request.runtime.skip_sensitive_filter = True
    if selection == 'initial_switch':
        request.runtime.model_fallback_initial_switch = {
            'from': {'candidate_id': backup.candidate_id}, 'reason_code': 'model_config_unavailable',
        }

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert [payload['model'] for payload in provider.requests] == (['model-a'] if selection == 'pinned' else [])
    assert frames[-1]['runtime_event']['data']['status'] == 'failed'
    assert not any((frame.get('runtime_event') or {}).get('type') == 'model_switched' for frame in frames)


def test_generation_deadline_interrupts_waiting_model_without_retry(provider, monkeypatch, tmp_path):
    import threading
    import time
    from lazymind.chat.service.topic_explainer import service
    from lazymind.chat.service.topic_explainer.document import DocumentStore

    entered, release = threading.Event(), threading.Event()

    def delayed_response(_request):
        entered.set()
        release.wait(5)
        return {'finish': 'stop', 'message': {'role': 'assistant', 'content': 'Too late'}}
    provider.on_request = delayed_response
    now = [time.monotonic()]
    budget_type = service._AuthoringBudget
    monkeypatch.setattr(service, '_authoring_clock', lambda started_at=None: budget_type(
        started_at=now[0], clock=lambda: now[0], cancel_check=lambda _: False))
    monkeypatch.setattr(service, 'DocumentStore', lambda: DocumentStore(tmp_path))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model='model-b', type='llm', url=provider.url, api_key='test'))
    request = request_for(agent_profile='topic_explainer', session_id='topic-deadline-transport')
    request.runtime.llm_config = provider.config('model-b')
    request.runtime.skip_sensitive_filter = True

    async def run():
        async def collect():
            response = await chat_service.handle_chat(request)
            return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]
        task = asyncio.create_task(collect())
        try:
            async with asyncio.timeout(2):
                while not entered.is_set():
                    await asyncio.sleep(.01)
            now[0] += 1201
            return await asyncio.wait_for(task, 2)
        finally:
            release.set()
            if not task.done():
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)
    frames = asyncio.run(run())
    assert frames[-1]['runtime_event']['data']['status'] == 'failed'
    assert '20 分钟' in ''.join(frame.get('text') or '' for frame in frames)
    assert len(provider.requests) == 1


def test_native_sonnet_request_encodes_figure_as_anthropic_image_block(provider, tmp_path):
    import base64
    from PIL import Image
    from lazyllm.common import new_session
    from lazyllm import OnlineChatModule
    from lazyllm.module.llms.onlinemodule.chat import dynamic_chat_config
    from lazymind.chat.engine.agent_runtime.model_cancellation import CancellableLLM
    from lazymind.chat.service.topic_explainer.visual_input import with_source_images
    from types import SimpleNamespace

    figure = tmp_path / 'figure.png'
    Image.new('RGB', (13, 11), 'green').save(figure)
    image_id = 'a' * 24
    ref = {'path': '/sources/attachments/attachment-1', 'page': 0, 'pdf_region': None}
    workspace = SimpleNamespace(author_image_refs={image_id: ref}, source_image=lambda **_: figure.read_bytes())
    messages = [
        {'role': 'user', 'content': 'Inspect the figure.'},
        {'role': 'assistant', 'content': '', 'tool_calls': [
            {'id': 'call-1', 'type': 'function', 'function': {'name': 'view_image', 'arguments': '{}'}}]},
        {'role': 'tool', 'name': 'view_image', 'tool_call_id': 'call-1',
         'content': json.dumps({'author_image_id': image_id})},
    ]
    provider.script['sonnet'] = [{'message': {'content': 'Received.'}}]
    route = dynamic_chat_config(source='claude', model='sonnet', url=provider.url, skip_auth=True)
    with new_session('native-sonnet-figure'), route:
        model = OnlineChatModule(source='dynamic', stream=False, type='vlm').prompt('')
        runner = CancellableLLM(model, cancel_check=lambda _: False,
                                visual_tool_input=lambda current, view: with_source_images(current, workspace, view))
        runner({'input': messages})
    sent, = provider.requests
    figure_message = sent['messages'][-1]
    assert figure_message['role'] == 'user'
    caption, image = figure_message['content']
    assert caption['type'] == 'text' and image_id in caption['text']
    assert image == {'type': 'image', 'source': {'type': 'base64', 'media_type': 'image/png',
                                                 'data': base64.b64encode(figure.read_bytes()).decode('ascii')}}
    assert 'image_url' not in json.dumps(sent)
    assert len(messages) == 3  # The image is transient.
