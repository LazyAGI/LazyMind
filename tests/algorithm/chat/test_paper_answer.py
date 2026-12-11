"""Exercise document scoping, compact evidence, and the reader's real chat entry point."""
import asyncio
import hashlib
import json
from dataclasses import asdict
from urllib.parse import unquote
from uuid import uuid4

import pytest
from lazyllm.tools.agent import ToolExecutionError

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
    assert unquote(href) == text
    assert 'search_external_web' in {tool.__name__ for tool in tools}
    assert 'search_open_paper' not in {tool.__name__ for tool in tools}
    assert calls[-1].endswith(':read')


@pytest.mark.parametrize('user', ['', 'forbidden'])
def test_missing_access_does_not_read_document(monkeypatch, user):
    def denied(path, *, user_id):
        assert user_id == 'forbidden' and path.endswith('/pdf-ir')
        raise paper_answer.CoreAPIError('GET', path, 403, 'forbidden')

    monkeypatch.setattr(paper_answer, 'get_core_api', denied)
    evidence, tools = prepare_paper_answer(DOC, 'summarize', user, [])
    assert 'No source passages' in evidence
    if user:
        assert 'search_open_paper' not in {tool.__name__ for tool in tools}
        assert 'search_external_web' in {tool.__name__ for tool in tools}
    else:
        assert not tools


def test_reader_stream_carries_history_citations_and_model_fallback(monkeypatch, provider):
    from fallback_test_support import candidate, fail

    primary, backup = (candidate(provider, name) for name in ('paper-a', 'paper-b'))
    fail(provider, primary.model_id)
    answer = '“source words” [p. 3](#paper-page-3)'
    provider.script[backup.model_id] = [{'message': {'role': 'assistant', 'content': answer}}]
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'page': 2, 'text': 'source words'}]},
    })
    tool_config_calls = []
    monkeypatch.setattr(chat_service, 'inject_tool_config', tool_config_calls.append)
    request = ChatRequest.model_validate({
        'message': {'query': 'Give the original wording.', 'history': [
            {'role': 'user', 'content': 'Earlier question'}, {'role': 'assistant', 'content': 'Earlier response'},
        ]},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'reader',
                         'session_id': uuid4().hex, 'run_id': uuid4().hex, 'conversation_id': uuid4().hex},
        'document_context': dict(DOC, paper_assistant=True),
        'runtime': {'llm_config': primary.llm_config, 'tool_config': {'keenable': 'reader-search-key'},
                    'model_fallback_current_id': primary.candidate_id,
                    'model_fallback_candidates': [asdict(primary), asdict(backup)]},
    })

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk) async for chunk in response.body_iterator]

    events = asyncio.run(collect())
    assert [req['model'] for req in provider.requests] == ['paper-a', 'paper-b']
    assert all({tool['function']['name'] for tool in req['tools']} == {
        'inspect_open_paper_visual', 'calculate_paper_numbers', 'search_external_web',
    } for req in provider.requests)
    messages = json.dumps(provider.requests[-1]['messages'])
    assert all(x in messages for x in ('Earlier question', 'source words', 'Give the original wording.'))
    assert 'paper-page-3' in json.dumps(events)
    assert request.conversation.conversation_id not in chat_service._active_sessions
    assert tool_config_calls == [{'keenable': 'reader-search-key'}]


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
             'function': {'name': 'search_open_paper', 'arguments': '{"query":"backward shared memory"}'}},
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
    assert [t['function']['name'] for t in provider.requests[0]['tools']] == [
        'search_open_paper', 'read_open_paper_context', 'inspect_open_paper_visual',
        'calculate_paper_numbers', 'search_external_web',
    ]
    assert target not in str(provider.requests[0]['messages'])
    assert target in str(provider.requests[1]['messages'])
    assert 'For a Chinese question, write all explanatory prose, headings, and conclusions in Chinese' in str(
        provider.requests[0]['messages'])
    assert 'Do not include English source quotations by default' in str(provider.requests[0]['messages'])
    assert '#paper-page-8' in ''.join(e.get('text') or '' for e in events)
    assert calls == [('/datasets/kb%2F1/documents/active/pdf-ir', 'reader')]


def test_reader_tools_have_distinct_names_and_read_neighboring_source(monkeypatch):
    blocks = [
        {'id': 'definition', 'page': 2, 'type': 'text', 'text': 'Checkpointing saves activations.'},
        {'id': 'equation', 'page': 2, 'type': 'formula', 'latex': 'M = A / 2'},
        {'id': 'condition', 'page': 2, 'type': 'text', 'text': 'This assumes two recomputations.'},
        {'id': 'other', 'page': 3, 'type': 'text', 'text': 'A different experiment.'},
    ]
    calls = []

    def get(path, *, user_id):
        calls.append((path, user_id))
        return {'document': {'blocks': blocks}}

    monkeypatch.setattr(paper_answer, 'get_core_api', get)
    _, tools = prepare_paper_answer(DOC, 'What does checkpointing assume?', 'reader', [])
    by_name = {tool.__name__: tool for tool in tools}
    assert {'search_open_paper', 'read_open_paper_context'} <= by_name.keys()
    result = by_name['read_open_paper_context'](block_id='equation')
    assert 'Checkpointing saves activations.' in result
    assert 'M = A / 2' in result
    assert 'This assumes two recomputations.' in result
    assert 'A different experiment.' not in result
    assert '[p. 3](#paper-page-3)' in result
    assert calls == [('/datasets/kb%2F1/documents/active/pdf-ir', 'reader')]


def test_search_exposes_visual_block_id_and_context_reads_anchor_late_on_page(monkeypatch):
    blocks = [{'id': f'lead-{i}', 'page': 1, 'type': 'text', 'text': f'Unrelated note {i}.'}
              for i in range(8)]
    blocks.extend([
        {'id': 'fig-2', 'page': 1, 'type': 'image', 'bbox': [.1, .1, .8, .8],
         'image': {'captions': ['Figure 2: Blue curve falls.']}},
        {'id': 'condition', 'page': 1, 'type': 'text', 'text': 'The curve is averaged over five runs.'},
        {'id': 'appendix', 'page': 2, 'type': 'text', 'text': 'Appendix details.'},
    ])
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': blocks},
    })
    _, tools = prepare_paper_answer(DOC, '图 2 的蓝线为什么下降？', 'reader', [])
    by_name = {tool.__name__: tool for tool in tools}
    search = by_name['search_open_paper']('Figure 2 Blue curve')
    assert 'fig-2' in search
    context = by_name['read_open_paper_context'](page=2, anchor='Blue curve falls')
    assert 'Blue curve falls' in context and 'averaged over five runs' in context
    assert 'Unrelated note 0' not in context


def test_visual_caption_keeps_its_block_id_after_a_long_page_prefix():
    blocks = [{'page': 0, 'type': 'text', 'text': 'Earlier material. ' * 120},
              {'id': 'fig-9', 'page': 0, 'type': 'image',
               'image': {'captions': ['Figure 9: Latency by batch size.']}}]
    passages = paper_answer._ir_passages({'blocks': blocks})
    match = next(p for p in passages if 'Figure 9: Latency' in p.text)
    assert 'visual block ID fig-9' in match.text


def test_context_read_retains_table_footnote_after_long_rows(monkeypatch):
    row = {'cells': [{'text': 'Method: ' + 'x' * 120}]}
    block = {'id': 'long-table', 'page': 4, 'type': 'table', 'table': {
        'captions': ['Table 4. Accuracy'], 'rows': [row for _ in range(12)],
        'footnotes': ['Asterisk means five independent runs.'],
    }}
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [block, {'id': 'after', 'page': 5, 'text': 'Later section.'}]},
    })
    _, tools = prepare_paper_answer(DOC, '表 4 的星号说明什么？', 'reader', [])
    result = {tool.__name__: tool for tool in tools}['read_open_paper_context'](block_id='long-table')
    assert 'Asterisk means five independent runs.' in result


def test_reader_numeric_tool_reuses_safe_calculator(monkeypatch):
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'id': 'table', 'page': 1, 'text': 'baseline 80, new 100'}]},
    })
    _, tools = prepare_paper_answer(DOC, '提升百分之多少？', 'reader', [])
    by_name = {tool.__name__: tool for tool in tools}
    assert by_name['calculate_paper_numbers']('(100 - 80) / 80 * 100') == '25'
    with pytest.raises(ToolExecutionError, match='only simple function calls'):
        by_name['calculate_paper_numbers']('__import__("os").getcwd()')


def test_external_search_uses_existing_provider_only_on_request(monkeypatch):
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'id': 'abstract', 'page': 0, 'text': 'A new method.'}]},
    })
    calls = []
    monkeypatch.setattr(paper_answer, 'search_with_lazymind_provider',
                        lambda query: calls.append(query) or [{'title': 'Follow-up', 'url': 'https://example.org/a'}])
    _, ordinary = prepare_paper_answer(DOC, 'What is the method?', 'reader', [])
    assert {tool.__name__ for tool in ordinary} == {
        'inspect_open_paper_visual', 'calculate_paper_numbers', 'search_external_web',
    }
    assert calls == []
    _, external = prepare_paper_answer(DOC, '后来有哪些论文复现了它？请网页搜索', 'reader', [])
    result = {tool.__name__: tool for tool in external}['search_external_web']('method replication')
    assert 'https://example.org/a' in result and 'External web' in result
    assert calls == ['method replication']


def test_external_search_skips_unconfigured_provider_and_preserves_result(monkeypatch):
    from lazymind.chat.service.component import tool_registry

    class Provider:
        def __init__(self, source_name, ready, result):
            self.source_name, self.ready, self.result = source_name, ready, result

        def __key_source__(self):
            return self.ready

        def search(self, query):
            assert query == 'replication of method'
            return self.result

    providers = [Provider('google', False, []), Provider('keenable', True, [
        {'title': 'Replication', 'url': 'https://example.org/replication', 'snippet': 'Later work.'},
    ])]
    monkeypatch.setattr(tool_registry, '_WEB_SEARCH_ENGINE_INSTANCES', providers)
    result = paper_answer.search_with_lazymind_provider('replication of method')
    assert result == providers[-1].result


def test_external_search_skips_provider_with_broken_credentials(monkeypatch):
    from lazymind.chat.service.component import tool_registry

    class Broken:
        source_name = 'broken'

        def __key_source__(self):
            raise RuntimeError('credential store unavailable')

    class Ready:
        source_name = 'ready'

        def __key_source__(self):
            return 'configured'

        def search(self, query):
            return [{'title': query, 'url': 'https://example.org/result'}]

    monkeypatch.setattr(tool_registry, '_WEB_SEARCH_ENGINE_INSTANCES', [Broken(), Ready()])
    assert paper_answer.search_with_lazymind_provider('later work')[0]['title'] == 'later work'


def test_cross_paper_comparison_exposes_external_search_without_running_it(monkeypatch):
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'page': 0, 'text': 'Our method is a sparse router.'}]},
    })
    monkeypatch.setattr(paper_answer, 'search_with_lazymind_provider',
                        lambda query: (_ for _ in ()).throw(AssertionError('search ran eagerly')))
    _, tools = prepare_paper_answer(DOC, '与 Smith 2025 的论文相比有什么区别？', 'reader', [])
    names = {tool.__name__ for tool in tools}
    assert 'search_external_web' in names
    assert 'calculate_paper_numbers' in names


@pytest.mark.parametrize('query', [
    '搜索一下相似论文',
    '找几篇类似的论文',
    'Find similar papers to this one',
])
def test_similar_paper_request_exposes_web_search(monkeypatch, query):
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'page': 0, 'text': 'MAIC-UI makes interactive courseware.'}]},
    })
    _, tools = prepare_paper_answer(DOC, query, 'reader', [])
    assert 'search_external_web' in {tool.__name__ for tool in tools}


def test_similar_paper_request_reaches_web_provider_through_reader_chat(monkeypatch, provider):
    from fallback_test_support import candidate

    model = candidate(provider, 'paper-web')
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {
        'document': {'blocks': [{'page': 0, 'text': 'MAIC-UI makes interactive courseware.'}]},
    })
    searches = []
    monkeypatch.setattr(paper_answer, 'search_with_lazymind_provider',
                        lambda query: searches.append(query) or [
                            {'title': 'Related paper', 'url': 'https://example.org/related'},
                        ])
    provider.script[model.model_id] = [
        {'message': {'role': 'assistant', 'content': '', 'tool_calls': [
            {'id': 'web', 'index': 0, 'type': 'function',
             'function': {'name': 'search_external_web', 'arguments': '{"query":"MAIC-UI similar papers"}'}},
        ]}, 'finish': 'tool_calls'},
        {'message': {'role': 'assistant', 'content': '找到一篇相关论文：https://example.org/related'}},
    ]
    request = ChatRequest.model_validate({
        'message': {'query': '搜索一下相似论文'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'reader',
                         'session_id': uuid4().hex, 'run_id': uuid4().hex},
        'document_context': dict(DOC, paper_assistant=True),
        'runtime': {'llm_config': model.llm_config},
    })

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk)['data'] async for chunk in response.body_iterator]

    events = asyncio.run(collect())
    assert 'search_external_web' in {tool['function']['name'] for tool in provider.requests[0]['tools']}
    assert searches == ['MAIC-UI similar papers']
    assert 'https://example.org/related' in str(provider.requests[1]['messages'])
    assert 'https://example.org/related' in ''.join(event.get('text') or '' for event in events)


def test_visual_tool_crops_only_authorized_current_pdf(monkeypatch):
    import fitz

    pdf = fitz.open()
    page = pdf.new_page(width=400, height=400)
    page.draw_rect(fitz.Rect(100, 100, 300, 260), color=(1, 0, 0), fill=(1, 0, 0))
    raw = pdf.tobytes()
    pdf.close()
    digest = hashlib.sha256(raw).hexdigest()
    ir = {'source_sha256': digest, 'blocks': [
        {'id': 'fig-1', 'page': 0, 'type': 'image', 'bbox': [.25, .25, .75, .65],
         'image': {'captions': ['Figure 1. Red region.']}},
    ]}
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {'document': ir})
    monkeypatch.setattr(paper_answer, 'download_current_paper_pdf', lambda *args: raw)
    observed = {}

    def inspect(path, *, instruction):
        with fitz.open(path) as image:
            observed['width'] = image[0].rect.width
        observed['instruction'] = instruction
        return 'A red rectangle is visible.'

    monkeypatch.setattr(paper_answer, 'inspect_paper_image', inspect)
    _, tools = prepare_paper_answer(DOC, '图 1 的红色区域是什么？', 'reader', [])
    result = {tool.__name__: tool for tool in tools}['inspect_open_paper_visual']('fig-1', 'What is red?')
    assert 'A red rectangle is visible.' in result
    assert '[p. 1](#paper-page-1)' in result
    assert 300 <= observed['width'] <= 450
    assert 'What is red?' in observed['instruction']

    monkeypatch.setattr(paper_answer, 'download_current_paper_pdf', lambda *args: raw + b'changed')
    unavailable = {tool.__name__: tool for tool in tools}['inspect_open_paper_visual']('fig-1', 'What is red?')
    assert 'changed after parsing' in unavailable and 'not verified' in unavailable


def test_visual_inspection_rejects_ir_without_source_digest(monkeypatch):
    ir = {'blocks': [{'id': 'fig', 'page': 0, 'type': 'image', 'bbox': [.1, .1, .5, .5],
                      'image': {'captions': ['Figure 1.']}}]}
    monkeypatch.setattr(paper_answer, 'get_core_api', lambda *args, **kwargs: {'document': ir})
    monkeypatch.setattr(paper_answer, 'download_current_paper_pdf',
                        lambda *args: (_ for _ in ()).throw(AssertionError('download must not start')))
    _, tools = prepare_paper_answer(DOC, '图 1 是什么颜色？', 'reader', [])
    unavailable = {tool.__name__: tool for tool in tools}['inspect_open_paper_visual']('fig', 'Color?')
    assert 'no verified source version' in unavailable and 'not verified' in unavailable


def test_visual_pdf_download_is_scoped_to_authenticated_open_document(monkeypatch):
    calls = []

    class Response:
        ok = True
        is_redirect = False

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return None

        def iter_content(self, chunk_size):
            assert chunk_size == 65536
            yield b'%PDF-1.7\nexample'

    class Session:
        trust_env = True

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return None

        def get(self, url, **kwargs):
            calls.append((url, kwargs, self.trust_env))
            return Response()

    monkeypatch.setattr(paper_answer.requests, 'Session', Session)
    monkeypatch.setattr(paper_answer, '_cfg', {'core_api_url': 'http://core:8080', 'core_api_timeout': 8})
    monkeypatch.setattr(paper_answer, '_current_user_headers',
                        lambda: {'X-LazyMind-Internal-Token': 'server'})
    assert paper_answer.download_current_paper_pdf(DOC, 'reader') == b'%PDF-1.7\nexample'
    url, kwargs, trust_env = calls[0]
    assert url == 'http://core:8080/datasets/kb%2F1/documents/active:download'
    assert kwargs['headers'] == {'X-LazyMind-Internal-Token': 'server', 'X-User-Id': 'reader'}
    assert kwargs['allow_redirects'] is False and trust_env is False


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
    assert '相关原文 · [p. 3](#paper-page-3)' in text
    assert 'The measured latency was four seconds.' not in text


def test_valid_page_link_needs_no_extra_english_excerpt():
    from lazymind.chat.service.paper_answer import Passage
    from lazymind.chat.service.paper_citations import PaperAnswerTranslator

    translator = PaperAnswerTranslator(query='速度提升了多少？')
    translator.passages.append(Passage('The measured latency fell by 10%.', 3))
    answer = '延迟下降了 10%。[p. 3](#paper-page-3)'
    frames = translator.finish(answer)
    assert ''.join(frame.get('text') or '' for frame in frames) == answer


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
