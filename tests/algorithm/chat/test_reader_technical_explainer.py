import asyncio
import json
from unittest.mock import Mock

import lazyllm
import pytest
from lazyllm.tools.agent import ToolExecutionError
from lazymind.chat.service import chat_service
from lazymind.chat.service import technical_explainer as explainer
from lazymind.chat.service.chat_request import ChatRequest


def call(name, **arguments):
    return {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [{
        'index': 0, 'id': 'call-' + name, 'type': 'function',
        'function': {'name': name, 'arguments': json.dumps(arguments)},
    }]}}


@pytest.mark.parametrize('mode', ['harness', 'harness_draft'])
@pytest.mark.parametrize('include', [True, False])
def test_clean_wire_messages_and_persistable_html(provider, monkeypatch, mode, include):
    model = 'model-b'
    provider.script[model] = (
        [call('save_talk_plan', plan='Demo based on figure 1.')] if mode == 'harness_draft' else []
    ) + [
        call('write_section', key='mechanism', html='<h2>Evidence</h2>', spoken_notes='A real mechanism.'),
        call('publish_html', title='Technical talk', language='en'),
        call('write_section', key='mechanism', html='<h2>Evidence</h2>', spoken_notes='Explanation. ' * 150),
        call('publish_html', title='Technical talk', language='en'),
    ]
    request = ChatRequest.model_validate({
        'message': {'query': 'HOST_POISON', 'user_query': 'Build a talk for interns.',
                    'history': [{'role': 'user', 'content': 'HISTORY_POISON'}]},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'owner',
                         'session_id': 'test-clean-' + mode, 'conversation_id': 'reader'},
        'runtime': {'llm_config': provider.config(model), 'environment_context': {'env': 'ENV_POISON'},
                    'mcp_config': [{'name': 'MCP_POISON'}]},
        'agent': {'loaded_skills': [{'name': 'SKILL_POISON'}], 'enable_tool_retrieval': True},
        'model_context': {'description': 'PROFILE_POISON'},
        'document_context': {'dataset_id': 'ds', 'document_id': 'doc', 'file_name': 'FILE_POISON',
                             'selected_text': 'SELECTION_POISON', 'include_current_paper': include,
                             'technical_explainer': mode, 'duration_minutes': 1},
    })
    loader = Mock(return_value=('Study.pdf', 'EXPLICIT_REFERENCE', False))
    monkeypatch.setattr(explainer, 'load_paper', loader)
    monkeypatch.setattr(chat_service, 'resolve_task_profile', Mock(side_effect=AssertionError('profile ran')))
    role = provider.config(model)['llm']
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=role['base_url'], api_key=role['api_key']))

    async def stream():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(stream())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed', frames
    html = ''.join(frame.get('text') or '' for frame in frames)
    assert html.startswith('`' * 3 + 'html\n<!doctype html>')
    assert 'data-lazymind-technical-explainer' in html and 'data-speaker-notes' in html
    expected_tools = {'write_section', 'inspect_talk', 'publish_html'}
    if include:
        expected_tools.add('read_paper')
        loader.assert_called_once_with('ds', 'doc', 'owner')
    else:
        loader.assert_not_called()
    if mode == 'harness_draft':
        expected_tools.add('save_talk_plan')
        assert 'Demo based on figure 1.' in html
    assert len(provider.requests) == len(provider.script[model])
    assert any('Spoken notes estimate' in json.dumps(payload) for payload in provider.requests)
    for payload in provider.requests:
        assert 'POISON' not in json.dumps(payload)
        assert ('EXPLICIT_REFERENCE' in json.dumps(payload)) == include
        assert {tool['function']['name'] for tool in payload['tools']} == expected_tools
        system = payload['messages'][0]['content']
        assert 'task profile' not in system.lower() and 'skill' not in system.lower()
        assert 'Build a talk for interns.' in payload['messages'][1]['content']


def test_authoring_state_isolated_and_publish_gate_retryable():
    left, right = explainer.TalkDocument(True, 1), explainer.TalkDocument(False, 1)
    tools = {tool.__name__: tool for tool in left.tools('A' * 16001)}
    other = {tool.__name__: tool for tool in right.tools('B' * 16001)}
    assert tools['read_paper'](16000)['text'] == 'A'
    assert other['read_paper'](16000)['text'] == 'B'
    with pytest.raises(ToolExecutionError, match='Save the talk plan'):
        tools['write_section']('one', '<h2>One</h2>', 'too short')
    tools['save_talk_plan']('Introduce the mechanism.')
    tools['write_section']('one', '<h2>One</h2>', 'too short')
    with pytest.raises(ToolExecutionError, match='Spoken notes estimate'):
        tools['publish_html']('Talk', 'en')
    assert not left.html
    assert tools['inspect_talk']('one')['spoken_notes'] == 'too short'
    tools['write_section']('one', '<h2 id="one">One</h2>', 'word ' * 150)
    tools['publish_html']('Talk', 'en')
    assert left.html.count('id="one"') == 1
    assert 'data-section-key="one"' in left.html
    assert 'word' in left.html
    assert other['inspect_talk']()['estimated_minutes_by_section'] == {}
    assert not right.html


def test_context_export_does_not_invoke_the_model(provider, monkeypatch):
    request = ChatRequest.model_validate({
        'message': {'query': 'Preview this run.'},
        'runtime': {'context_prompt_export': True, 'llm_config': provider.config('model-b')},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'owner'},
        'document_context': {'technical_explainer': 'harness', 'include_current_paper': True, 'document_id': 'doc', 'dataset_id': 'ds'},
    })
    monkeypatch.setattr(explainer, 'load_paper', lambda *args: ('Study', 'SOURCE_EXCERPT', False))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model='model-b', type='llm', url=provider.url, api_key='test'))
    report = asyncio.run(chat_service.handle_chat(request))
    assert 'SOURCE_EXCERPT' in report['prompt_markdown']
    assert 'publish_html' in report['prompt_markdown']
    assert not provider.requests


@pytest.mark.parametrize('invalid', [0, -1, True, '15', 1.5])
def test_duration_requires_positive_whole_minutes(invalid):
    with pytest.raises(ValueError, match='positive whole number'):
        explainer.TalkDocument(False, invalid)
    assert explainer.TalkDocument(False, 150).target_minutes == 150


def test_length_recovery_preserves_committed_html(provider, monkeypatch):
    model = 'model-b'
    provider.script[model] = [
        call('write_section', key='first', html='<h2>First</h2>', spoken_notes='First notes'),
        {'finish': 'length', 'message': {'role': 'assistant', 'content': 'TRUNCATED_SOURCE'}},
        call('inspect_talk'),
        call('write_section', key='last', html='<h2>Last</h2>', spoken_notes='Last notes'),
        call('publish_html', title='Talk', language='en'),
    ]
    request = ChatRequest.model_validate({
        'message': {'query': 'Explain the study.'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'owner', 'session_id': 'length-test'},
        'runtime': {'llm_config': provider.config(model)},
        'document_context': {'technical_explainer': 'harness'},
    })
    monkeypatch.setattr(explainer, 'load_paper', lambda *args: ('Study', 'Source', False))
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=provider.url, api_key='test'))

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed'
    html = ''.join(frame.get('text') or '' for frame in frames)
    assert '<h2>First</h2>' in html and '<h2>Last</h2>' in html and 'TRUNCATED_SOURCE' not in html
    assert 'previous response reached the model output limit' in json.dumps(provider.requests[2])


@pytest.mark.parametrize('narration', [
    '<spoken_notes>Explain the `</spoken_notes>` tag.</spoken_notes>',
    ' Explain the `</spoken_notes>` tag.</spoken_notes> ',
    'Explain the `</spoken_notes>` tag.',
])
def test_only_remove_outer_spoken_notes_argument_delimiters(narration):
    document = explainer.TalkDocument(False)
    tasks = {tool.__name__: tool for tool in document.tools(None)}
    tasks['write_section']('tag', '<h2>Markup</h2>', narration)
    assert tasks['inspect_talk']('tag')['spoken_notes'] == 'Explain the `</spoken_notes>` tag.'
    with pytest.raises(ToolExecutionError, match='spoken notes'):
        tasks['write_section']('empty', '<h2>Empty</h2>', '<spoken_notes> </spoken_notes>')


def test_approved_script_visuals_only_in_original_order():
    source = '## Alpha <one>\r\nExact <text>!\r\n\r\nSecond line.\r\n## B\r\nDifferent note.'
    document = explainer.TalkDocument(True, 15, source)
    tools = {tool.__name__: tool for tool in document.tools(None)}
    assert set(tools) == {'save_talk_plan', 'write_section_visual', 'inspect_talk', 'publish_html'}
    assert tools['inspect_talk']('1')['spoken_notes'] == 'Exact <text>!\r\n\r\nSecond line.'
    with pytest.raises(ToolExecutionError, match='plan'):
        tools['write_section_visual']('2', '<b>Visual B</b>')
    tools['save_talk_plan']('Compare examples.')
    tools['write_section_visual']('2', '<b>Visual B</b>')
    with pytest.raises(ToolExecutionError, match='missing approved sections: 1'):
        tools['publish_html']('Study', 'en')
    with pytest.raises(ToolExecutionError, match='approved section key'):
        tools['write_section_visual']('3', '<b>Extra</b>')
    tools['write_section_visual']('1', '<b>Visual A</b>')
    tools['write_section_visual']('1', '<b>Revised A</b>')
    tools['publish_html']('Study', 'en')
    assert document.html.index('<h2>Alpha &lt;one&gt;</h2>') < document.html.index('<h2>B</h2>')
    assert document.html.count('Exact &lt;text&gt;!\r\n\r\nSecond line.') == 1
    assert 'Revised A' in document.html and 'Visual A' not in document.html


@pytest.mark.parametrize('invalid', [123, 'unstructured', '## Title\n', 'nonempty preface\n## Title\nNotes'])
def test_approved_script_rejects_silent_section_loss(invalid):
    with pytest.raises(ValueError, match='approved'):
        explainer.TalkDocument(False, approved_script=invalid)


def test_approved_script_uses_the_original_sensitive_filter(monkeypatch):
    checked = Mock(return_value=object())
    monkeypatch.setattr(chat_service, 'check_sensitive_content', checked)
    request = ChatRequest.model_validate({
        'message': {'query': 'Brief'},
        'conversation': {'surface': 'knowledge_document_preview'},
        'document_context': {'technical_explainer': 'harness', 'approved_script': '## Title\nNarration'},
    })
    response = asyncio.run(chat_service.handle_chat(request))
    assert response.status_code == 200
    checked.assert_called_once_with('Brief\n\n## Title\nNarration')


def test_approved_narration_served_only_to_visually_scoped_native_agent(provider, monkeypatch):
    model = 'model-b'
    provider.script[model] = [
        call('inspect_talk', section_key='1'),
        call('write_section_visual', section_key='1', html='<svg aria-label="illustration"></svg>'),
        call('publish_html', title='Approved talk', language='en'),
    ]
    request = ChatRequest.model_validate({
        'message': {'query': 'Render approved talk.'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'owner', 'session_id': 'approved-wire'},
        'runtime': {'llm_config': provider.config(model)},
        'document_context': {'technical_explainer': 'harness', 'approved_script': '## Example\nExact ONLY_APPROVED_NARRATION.'},
    })
    role = provider.config(model)['llm']
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=role['base_url'], api_key=role['api_key']))

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed'
    html = ''.join(frame.get('text') or '' for frame in frames)
    assert '<h2>Example</h2><svg aria-label="illustration"></svg>' in html
    assert '<p>Exact ONLY_APPROVED_NARRATION.</p>' in html
    first, second = provider.requests[:2]
    assert 'ONLY_APPROVED_NARRATION' not in json.dumps(first)
    assert 'ONLY_APPROVED_NARRATION' in json.dumps(second)
    assert {t['function']['name'] for t in first['tools']} == {'inspect_talk', 'write_section_visual', 'publish_html'}


@pytest.mark.parametrize('finish', ['stop', 'length'])
def test_incomplete_approved_script_resumes_at_missing_visual_then_publish(provider, monkeypatch, finish):
    model = 'model-b'
    stop = {'finish': 'stop', 'message': {'role': 'assistant', 'content': 'Done.'}}
    interrupted = {'finish': finish, 'message': {'role': 'assistant', 'content': 'Incomplete.'}}
    provider.script[model] = [
        call('write_section_visual', section_key='1', html='<b>A</b>'), interrupted,
        call('write_section_visual', section_key='2', html='<b>B</b>'), stop,
        call('publish_html', title='Final', language='en'),
    ]
    req = ChatRequest.model_validate({
        'message': {'query': 'Render the approved talk.'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'owner', 'session_id': 'continue-'+finish},
        'runtime': {'llm_config': provider.config(model)},
        'document_context': {'technical_explainer': 'harness', 'approved_script': '## One\nFirst.\n## Two\nSecond.'},
    })
    role = provider.config(model)['llm']
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=role['base_url'], api_key=role['api_key']))

    async def collect():
        response = await chat_service.handle_chat(req)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed'
    assert 'Second.' in provider.requests[2]['messages'][-1]['content']
    assert 'Call publish_html now' in provider.requests[4]['messages'][-1]['content']
