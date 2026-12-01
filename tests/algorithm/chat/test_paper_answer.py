"""Exercise document scoping, compact evidence, and the reader's real chat entry point."""
import asyncio
import json
from dataclasses import asdict
from urllib.parse import unquote
from uuid import uuid4

import pytest

from lazymind.chat.service import chat_service, paper_answer
from lazymind.chat.service.chat_request import ChatRequest
from lazymind.chat.service.paper_answer import prepare_paper_answer

DOC = {'dataset_id': 'kb/1', 'document_id': 'active'}


def test_scoped_table_read_returns_values_and_viewer_page(monkeypatch):
    blocks = [{'page': i, 'text': 'Unrelated preamble.'} for i in range(15)]
    blocks.append({'page': 12, 'table': {'captions': ['Table 3: accuracy'],
                                         'rows': [{'cells': [{'text': 'method'}, {'text': '0.93'}]}]}})
    calls = []

    def get(path, *, user_id):
        calls.append((path, user_id))
        return {'document': {'blocks': blocks}}

    monkeypatch.setattr(paper_answer, 'get_core_api', get)
    evidence, tools = prepare_paper_answer(DOC, '表3里的数值？', 'reader', [])
    assert 'method | 0.93' in evidence and '[p. 13](#paper-page-13)' in evidence
    assert '#paper-page-1)' not in evidence
    assert 'p. 2]' in tools[0]('page 2')
    assert calls == [('/datasets/kb%2F1/documents/active/pdf-ir', 'reader')]


def test_selection_does_not_fetch_until_more_evidence_requested(monkeypatch):
    calls = []

    def get(path, *, user_id):
        calls.append(path)
        return {'document': {'blocks': [{'page': 8, 'text': 'The query projection has rank 2.'}]}}

    monkeypatch.setattr(paper_answer, 'get_core_api', get)
    selected = dict(DOC, selected_text='projection', paragraph_text='We compute a projection.', page=2)
    evidence, tools = prepare_paper_answer(selected, '解释划词', 'reader', [])
    assert '[p. 2](#paper-page-2)' in evidence and 'We compute a projection.' in evidence
    assert calls == []
    assert 'rank 2' in tools[0]('query projection')
    assert len(calls) == 1


def test_pending_ir_falls_back_to_verbatim_quote(monkeypatch):
    text = 'Memory traffic falls by 25% (median).'
    calls = []

    def get(path, *, user_id):
        calls.append(path)
        return {'status': 'queued'} if path.endswith('/pdf-ir') else {'content': {'text': text}}

    monkeypatch.setattr(paper_answer, 'get_core_api', get)
    evidence, tools = prepare_paper_answer(DOC, 'why?', 'reader', [])
    href = evidence.split('#paper-quote-')[1].split(')')[0]
    assert unquote(href) == text and not tools
    assert calls[-1].endswith(':read')


@pytest.mark.parametrize('user', ['', 'forbidden'])
def test_missing_access_does_not_read_document(monkeypatch, user):
    def denied(path, *, user_id):
        assert user_id == 'forbidden' and path.endswith('/pdf-ir')
        raise paper_answer.CoreAPIError('GET', path, 403, 'forbidden')

    monkeypatch.setattr(paper_answer, 'get_core_api', denied)
    evidence, tools = prepare_paper_answer(DOC, 'summarize', user, [])
    assert 'No source passages' in evidence and not tools


def test_reader_stream_carries_history_citations_and_model_fallback(monkeypatch, provider):
    from fallback_test_support import candidate, fail

    primary, backup = (candidate(provider, name) for name in ('paper-a', 'paper-b'))
    fail(provider, primary.model_id)
    answer = '“source words” [p. 3](#paper-page-3)'
    provider.script[backup.model_id] = [{'message': {'role': 'assistant', 'content': answer}}]
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'page': 2, 'text': 'source words'}]},
    })
    request = ChatRequest.model_validate({
        'message': {'query': 'Give the original wording.', 'history': [
            {'role': 'user', 'content': 'Earlier question'}, {'role': 'assistant', 'content': 'Earlier response'},
        ]},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'reader',
                         'session_id': uuid4().hex, 'run_id': uuid4().hex, 'conversation_id': uuid4().hex},
        'document_context': dict(DOC, paper_assistant=True),
        'runtime': {'llm_config': primary.llm_config, 'model_fallback_current_id': primary.candidate_id,
                    'model_fallback_candidates': [asdict(primary), asdict(backup)]},
    })

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk) async for chunk in response.body_iterator]

    events = asyncio.run(collect())
    assert [req['model'] for req in provider.requests] == ['paper-a', 'paper-b']
    assert all(not req.get('tools') for req in provider.requests)
    messages = json.dumps(provider.requests[-1]['messages'])
    assert all(x in messages for x in ('Earlier question', 'source words', 'Give the original wording.'))
    assert 'paper-page-3' in json.dumps(events)
    assert request.conversation.conversation_id not in chat_service._active_sessions


def test_reader_can_search_by_source_language_without_refetching(monkeypatch, provider):
    from fallback_test_support import candidate

    model = candidate(provider, 'paper-search')
    calls = []
    target = 'The backward pass needs 1312 cycles of shared memory transfer.'

    def get(path, *, user_id):
        calls.append((path, user_id))
        return {'document': {'blocks': [
            {'page': 0, 'text': 'Abstract: A faster attention implementation.'},
            {'page': 7, 'text': target},
        ]}}

    monkeypatch.setattr(paper_answer, 'get_core_api', get)
    provider.script[model.model_id] = [
        {'message': {'role': 'assistant', 'content': '', 'tool_calls': [
            {'id': 'lookup', 'index': 0, 'type': 'function',
             'function': {'name': 'search_current_paper', 'arguments': '{"query":"backward shared memory"}'}},
        ]}, 'finish': 'tool_calls'},
        {'message': {'role': 'assistant', 'content': '反向传播需要 1312 个周期。“1312 cycles” [p. 8](#paper-page-8)'}},
    ]
    request = ChatRequest.model_validate({
        'message': {'query': '反向传播中搬运数据要花多久？'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'reader',
                         'session_id': uuid4().hex, 'run_id': uuid4().hex},
        'document_context': dict(DOC, paper_assistant=True),
        'runtime': {'llm_config': model.llm_config},
    })

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk)['data'] async for chunk in response.body_iterator]

    events = asyncio.run(collect())
    assert len(provider.requests) == 2
    assert [t['function']['name'] for t in provider.requests[0]['tools']] == ['search_current_paper']
    assert target not in str(provider.requests[0]['messages'])
    assert target in str(provider.requests[1]['messages'])
    assert '#paper-page-8' in ''.join(e.get('text') or '' for e in events)
    assert calls == [('/datasets/kb%2F1/documents/active/pdf-ir', 'reader')]


@pytest.mark.parametrize('model_citation', ['', '[p. 29](#paper-page-29)'])
@pytest.mark.parametrize('streamed', [True, False])
def test_missing_or_invented_link_gets_separate_source_without_repeating_answer(model_citation, streamed):
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='花了多久？')
    translator.passages.append(Passage('The measured latency was four seconds.', 3))
    answer = f'耗时四秒。{model_citation}这是最后一句。'
    frames = []
    if streamed:
        for char in answer:
            frames.extend(translator.feed({'tag': 'text', 'delta': char}))
    frames.extend(translator.finish(answer))
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert text.count('这是最后一句。') == 1 and text.count('耗时四秒。') == 1
    assert '29' not in text
    assert '相关原文 · “The measured latency was four seconds.” [p. 3](#paper-page-3)' in text


def test_valid_fragmented_link_and_quote_survive_without_an_extra_footer():
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='why?')
    translator.passages.append(Passage('The scheme saves memory.', 1))
    answer = 'It “saves memory” [p. 1](#paper-page-1).'
    frames = []
    for char in answer:
        frames.extend(translator.feed({'tag': 'text', 'delta': char}))
    frames.extend(translator.finish(answer))
    assert ''.join(frame.get('text') or '' for frame in frames) == answer


def test_completed_response_with_unstreamed_final_sentence_preserves_only_missing_suffix():
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='why?')
    translator.passages.append(Passage('Latency fell by 10%.', 3))
    frames = translator.feed({'tag': 'text', 'delta': 'Latency fell. '})
    frames.extend(translator.finish('Latency fell. The benchmark used one GPU.'))
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert text.startswith('Latency fell. The benchmark used one GPU.\n\nRelated passage')
    assert text.count('The benchmark used one GPU.') == text.count('Latency fell. ') == 1


@pytest.mark.parametrize('streamed', [True, False])
def test_quote_from_another_shown_page_links_to_its_actual_page(streamed):
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='why?')
    translator.passages.extend([Passage('Baseline latency was five seconds.', 3),
                               Passage('The measured latency was four seconds.', 8)])
    answer = 'The authors report “four seconds” [p. 3](#paper-page-3).'
    frames = []
    if streamed:
        for char in answer:
            frames.extend(translator.feed({'tag': 'text', 'delta': char}))
    frames.extend(translator.finish(answer))
    assert ''.join(frame.get('text') or '' for frame in frames) == answer.replace('3', '8')


def test_unpaged_window_links_to_cited_sentence_instead_of_its_opening_line():
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='why?')
    passage = Passage('The first line is on an earlier page.\nThe next page gives the measured latency.')
    translator.passages.append(passage)
    frames = translator.finish(f'They report “the measured latency” {passage.link}.')
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert text == 'They report “the measured latency” [原文](#paper-quote-the%20measured%20latency).'
