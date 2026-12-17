import asyncio
import hashlib
import json
from uuid import uuid4

import pytest

from lazymind.chat.service import chat_service, document_set_answer as reader
from lazymind.chat.service.chat_request import ChatRequest

RAW = 'Only this selected log says 73 successful trials.'.encode()
LOG = dict(dataset_id='lab', document_id='note', file_name='lab.md', source_sha256=hashlib.sha256(RAW).hexdigest())
PDF = dict(dataset_id='papers', document_id='a', file_name='report.pdf', source_sha256='a'*64)


def documents(monkeypatch):
    calls = []

    def get(path, *, user_id):
        assert user_id == 'reader'
        assert path.startswith('/datasets/papers/documents/a/pdf-ir?')
        calls.append(path)
        blocks = [dict(page=i, id=str(i), type='text', text=f'controlled trials {i+1}') for i in range(8)]
        return dict(status='ready', source_sha256='a'*64, document={
            'source_sha256': 'a'*64, 'blocks': blocks, 'pages': [{'index': i} for i in range(8)],
        }, evidence_pages=[dict(parent_block_id='0', page=0, text='controlled trials 1')])

    def download(dataset, doc, stream, *, user_id, max_bytes):
        assert (dataset, doc, user_id) == ('lab', 'note', 'reader')
        calls.append(doc)
        stream.write(RAW)

    monkeypatch.setattr(reader, 'get_core_api', get)
    monkeypatch.setattr(reader, 'download_document_file', download)
    return calls


def test_only_listed_originals_and_one_local_tool(monkeypatch):
    calls = documents(monkeypatch)
    seen = []
    text, tools = reader.prepare_set_answer({'document_set': [PDF, LOG]}, 'trials', 'reader', [], seen)
    assert 'controlled trials' in text and RAW.decode() in text
    assert [tool.__name__ for tool in tools] == ['search_selected_material']
    assert 'Invalid' in tools[0](0, 'terms') and 'Invalid' in tools[0](3, 'terms')
    assert 'controlled trials 8' in tools[0](1, 'trials', 8)
    assert 'trials 8' not in tools[0](2, 'trials', 8)
    assert len(calls) == 2 and calls[-1] == 'note'


@pytest.mark.parametrize('scope', [[], [LOG, LOG], [dict(LOG, document_id='..')], [dict(LOG, source_sha256='')],
                                   [dict(LOG, document_id=str(i)) for i in range(13)]])
def test_rejects_invalid_scope_before_read(monkeypatch, scope):
    calls = documents(monkeypatch)
    with pytest.raises(ValueError):
        reader.prepare_set_answer({'document_set': scope}, 'trials', 'reader', [], [])
    assert not calls


def test_changed_or_revoked_source_never_falls_back_to_the_library(monkeypatch):
    documents(monkeypatch)
    shown = []
    with pytest.raises(ValueError):
        reader.prepare_set_answer({'document_set': [PDF, dict(LOG, source_sha256='a'*64)]}, '', 'reader', [], shown)
    assert not shown

    def denied(*args, **kwargs):
        raise reader.CoreAPIError('GET', 'paper', 403, 'denied')

    monkeypatch.setattr(reader, 'get_core_api', denied)
    with pytest.raises(reader.CoreAPIError):
        reader.prepare_set_answer({'document_set': [LOG, PDF]}, 'trials', 'reader', [], shown)
    assert not shown


def test_same_page_in_two_papers_streams_distinct_bound_links():
    translator = reader.SetAnswerTranslator(query='Compare')
    for i in (1, 2):
        translator.passages.append(reader.Evidence(i, f'{i} · p. 3', f'/lib/knowledge/knowledge/k/d{i}?evidencePage=3', 3, ''))
    answer = 'Result [wrong](#e-2) vs [first](#e-1) [other](#e-7) [forged](/lib/knowledge/knowledge/k/other)'
    frames = []
    for char in answer:
        frames.extend(translator.feed({'tag': 'text', 'delta': char}))
    frames.extend(translator.finish(answer))
    text = ''.join(frame.get('text') or '' for frame in frames)
    assert text.count('evidencePage=3') == 2 and text.index('/d2?') < text.index('/d1?')
    assert 'other' not in text and 'wrong' not in text and '#e-' not in text


def test_real_reader_entry_point_has_no_web_or_library_search(monkeypatch, provider):
    from fallback_test_support import candidate
    calls = documents(monkeypatch)
    model = candidate(provider, 'selected')
    provider.script[model.model_id] = [{'message': {'role': 'assistant', 'content': 'Result [1](#e-1)'}}]
    request = ChatRequest.model_validate({
        'message': {'query': 'Compare trials'},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'reader',
                         'session_id': uuid4().hex, 'run_id': uuid4().hex, 'conversation_id': uuid4().hex},
        'document_context': dict(paper_assistant=True, document_set=[PDF, LOG]),
        'runtime': {'llm_config': model.llm_config},
    })

    async def collect():
        response = await chat_service.handle_chat(request)
        return [json.loads(chunk)['data'] async for chunk in response.body_iterator]

    events = asyncio.run(collect())
    assert len(calls) == 2
    assert [tool['function']['name'] for tool in provider.requests[0]['tools']] == ['search_selected_material']
    assert RAW.decode() in str(provider.requests[0]['messages'])
    assert '/lib/knowledge/knowledge/papers/a?evidencePage=' in ''.join(e.get('text') or '' for e in events)


def test_short_material_includes_even_unmatched_qualifications(monkeypatch):
    sections = list(reader._windows("controlled trials", 1)) + list(reader._windows("Excluded on safety grounds", 2))
    monkeypatch.setattr(reader, "_read", lambda *_: sections)
    text, tools = reader.prepare_set_answer({"document_set": [PDF]}, "controlled trials", "reader", [], [])
    assert "Excluded on safety grounds" in text and not tools


def test_comparison_keeps_measured_result_among_setup_sections():
    passages = [reader.Passage("baseline throughput setup baseline throughput", i) for i in range(1, 8)]
    passages += [reader.Passage("Throughput up to 2.5x vs baseline", 8),
                 reader.Passage("Compared to baseline, 1.6× on average.", 9)]
    assert passages[-1] in reader._matches(passages, "baseline 平均吞吐提升", 3)
    assert reader._matches(passages, "baseline 平均吞吐提升 第 2 页", 1) == [passages[1]]


@pytest.mark.parametrize('projection', ['verified', 'missing', 'invalid-page', 'wrong-digest'])
def test_cross_page_result_links_to_physical_page(monkeypatch, projection):
    import fitz

    with fitz.open() as pdf:
        for _ in range(15):
            pdf.new_page()
        pdf[13].insert_text((40, 40), 'System efficiency.')
        pdf[14].insert_text((40, 40), 'DeepSpeed by 1.70x on average.')
        raw = pdf.tobytes()
    digest = hashlib.sha256(raw).hexdigest()
    state = dict(status='ready', source_sha256=digest, document={
        'source_sha256': digest, 'pages': [{'index': i} for i in range(15)],
        'blocks': [dict(id='joined', type='text', page=13, text='System efficiency. DeepSpeed by 1.70x on average.')],
    })
    if projection != 'missing':
        state['evidence_pages'] = [
            dict(parent_block_id='joined', page=13, text='System efficiency.'),
            dict(parent_block_id='joined', page=99 if projection == 'invalid-page' else 14,
                 text='DeepSpeed by 1.70x on average.'),
        ]
    if projection == 'wrong-digest':
        state['source_sha256'] = '0'*64

    def download(dataset, doc, stream, **kwargs):
        assert projection != 'verified'
        stream.write(raw)

    monkeypatch.setattr(reader, 'get_core_api', lambda *a, **kw: state)
    monkeypatch.setattr(reader, 'download_document_file', download)
    passages = reader._read(dict(PDF, source_sha256=digest), 'reader')
    assert [p.page for p in passages if '1.70' in p.text] == [15]


def test_numerical_error_is_not_displaced_by_throughput():
    setup = reader.Passage('FP8 kernel speedup by 2x compared to FP8 baseline.', 1)
    accuracy = reader.Passage('FP8 has 3x lower numerical error.', 1)
    assert reader._matches([setup, accuracy], 'FP8 误差降低多少倍？', 1) == [accuracy]
