import json

import pytest

from lazymind.chat.service.component import AgentEventFrameTranslator
from lazymind.chat.service.component.tool_rendering import (
    _tool_call_frame_text,
    _tool_result_status,
    _tool_result_frame_text,
)
from lazymind.chat.service.utils.citations import (
    CITATION_REFS_KEY,
    annotate_citations,
    register_external_search_result,
)


def test_business_failed_status_is_not_a_tool_execution_failure():
    assert _tool_result_status({'status': 'failed', 'message': 'Task did not finish.'}) == 'ok'


def test_hidden_reasoning_keeps_streamed_and_final_answer_text():
    streamed = AgentEventFrameTranslator(query='q')
    streamed.include_reasoning = False
    frames = streamed.feed({'tag': 'think', 'delta': 'separate reasoning'})
    frames += streamed.feed({'tag': 'subagent_think', 'think': 'tool agent reasoning'})
    frames += streamed.feed({'tag': 'text', 'delta': '<thi'})
    frames += streamed.feed({'tag': 'text', 'delta': 'nk>inline reasoning</think>answer'})
    frames += streamed.finish('answer')
    assert ''.join(frame.get('text') or '' for frame in frames) == 'answer'
    assert not any(frame.get('think') for frame in frames)

    final = AgentEventFrameTranslator(query='q')
    final.include_reasoning = False
    frames = final.finish({'think': 'separate reasoning', 'text': '<think>draft</think>answer'})
    assert ''.join(frame.get('text') or '' for frame in frames) == 'answer'
    assert not any(frame.get('think') for frame in frames)


def test_translator_rewrites_citations_registered_by_tools():
    translator = AgentEventFrameTranslator(query='q')
    item = {
        'uid': 'node-1',
        'text': 'source text',
        'docid': 'doc-1',
        'kb_id': 'kb-1',
        'group': 'block',
        'number': 3,
        'metadata': {'file_name': 'doc.md'},
        'global_metadata': {'docid': 'doc-1', 'kb_id': 'kb-1', 'file_name': 'doc.md'},
    }
    annotate_citations(item, translator.citation_state)

    translator.feed({
        'tag': 'tool_results',
        'tool_results': [{
            'id': 'call-1',
            'name': 'kb_search',
            'result': {
                'total': 1,
                'items': [item],
            },
        }],
    })

    assert item['citation_index'] == '1.1'
    assert item['ref'] == '[[1.1]]'
    assert translator.citation_state[CITATION_REFS_KEY]['1.1']['content'] == 'source text'

    frames = translator.feed({'tag': 'text', 'delta': 'Use [[1.1]].'})
    assert ''.join(frame['text'] for frame in frames) == 'Use [1](#source-1.1 "doc.md").'
    streamed_sources = next(frame['sources'] for frame in frames if frame.get('sources'))
    assert streamed_sources[0]['index'] == '1.1'
    assert streamed_sources[0]['file_name'] == 'doc.md'

    final_frames = translator.finish('')
    assert final_frames[-1]['sources'][0]['index'] == '1.1'


def test_final_answer_citation_display_starts_from_first_cited_document():
    translator = AgentEventFrameTranslator(query='q')
    for idx in range(1, 4):
        annotate_citations({
            'uid': f'node-{idx}',
            'text': f'source text {idx}',
            'docid': f'doc-{idx}',
            'kb_id': 'kb-1',
            'group': 'block',
            'number': idx,
            'metadata': {'file_name': f'doc-{idx}.md'},
            'global_metadata': {
                'docid': f'doc-{idx}',
                'kb_id': 'kb-1',
                'file_name': f'doc-{idx}.md',
            },
        }, translator.citation_state)

    frames = translator.finish('Use [[3.1]] and [3](#source-3.1 "doc-3.md").')
    text = ''.join(frame.get('text') or '' for frame in frames)
    sources = frames[-1]['sources']

    assert '[1](#source-3.1 "doc-3.md")' in text
    assert '[3](#source-3.1 "doc-3.md")' not in text
    assert sources[0]['index'] == '3.1'
    assert sources[0]['display_index'] == 1


def test_translator_merges_searched_and_cited_sources_with_roles():
    translator = AgentEventFrameTranslator(query='q')
    first = register_external_search_result({
        'title': 'First',
        'url': 'https://example.test/first',
    }, translator.citation_state)
    register_external_search_result({
        'title': 'Second',
        'url': 'https://example.test/second',
    }, translator.citation_state)

    frames = translator.finish({
        'text': f'Use {first["ref"]}.',
        'sources': [{
            'index': '9.1',
            'source_type': 'external',
            'title': 'Unused existing source',
            'url': 'https://example.test/unused',
        }],
    })
    assert [(source['title'], source['source_roles']) for source in frames[-1]['sources']] == [
        ('First', ['cited', 'searched']),
        ('Second', ['searched']),
    ]
    assert 'searched_sources' not in frames[-1]


def test_translator_reuses_stream_display_indices_on_finish():
    translator = AgentEventFrameTranslator(query='q')
    first = register_external_search_result({
        'title': 'First',
        'url': 'https://example.test/first',
    }, translator.citation_state)
    second = register_external_search_result({
        'title': 'Second',
        'url': 'https://example.test/second',
    }, translator.citation_state)

    streamed = ''.join(
        frame.get('text') or ''
        for frame in translator.feed({'tag': 'text', 'delta': f'Use {second["ref"]}.'})
    )
    assert '[1](#source-2.1' in streamed

    frames = translator.finish(f'Use {first["ref"]} and {second["ref"]}.')
    finish_text = ''.join(frame.get('text') or '' for frame in frames)
    by_index = {
        source['index']: source['display_index']
        for source in frames[-1]['sources']
    }
    assert by_index['2.1'] == 1
    assert by_index['1.1'] == 2
    assert '[2](#source-1.1' in finish_text
    assert '[1](#source-1.1' not in finish_text


def test_stream_then_finish_citation_continues_display_index():
    translator = AgentEventFrameTranslator(query='q')
    first = register_external_search_result({
        'title': 'First',
        'url': 'https://example.test/first',
    }, translator.citation_state)
    second = register_external_search_result({
        'title': 'Second',
        'url': 'https://example.test/second',
    }, translator.citation_state)

    streamed = ''.join(
        frame.get('text') or ''
        for frame in translator.feed({'tag': 'text', 'delta': f'A {first["ref"]}'})
    )
    assert '[1](#source-1.1' in streamed

    frames = translator.finish(f'A {first["ref"]}\nB {second["ref"]}')
    finish_text = ''.join(frame.get('text') or '' for frame in frames)
    by_index = {
        source['index']: source['display_index']
        for source in frames[-1]['sources']
    }
    assert by_index['1.1'] == 1
    assert by_index['2.1'] == 2
    assert '[1](#source-1.1' in streamed
    assert '[2](#source-2.1' in finish_text
    assert finish_text.count('[1](#source-2.1') == 0


def test_finish_repairs_late_repeated_citation_occurrence():
    translator = AgentEventFrameTranslator(query='q')
    first = register_external_search_result({
        'title': 'First',
        'url': 'https://example.test/first',
    }, translator.citation_state)

    streamed = ''.join(
        frame.get('text') or ''
        for frame in translator.feed({
            'tag': 'text',
            'delta': f'First paragraph {first["ref"]}\nSecond paragraph',
        })
    )
    assert streamed.count('#source-1.1') == 1
    assert translator.citation_plugin.streamed_indices == ('1.1',)

    frames = translator.finish(
        f'First paragraph {first["ref"]}\nSecond paragraph {first["ref"]}',
    )
    finish_text = ''.join(frame.get('text') or '' for frame in frames)

    assert finish_text.count('#source-1.1') == 1


def test_finish_does_not_cite_refs_inside_fenced_or_inline_code():
    translator = AgentEventFrameTranslator(query='q')
    first = register_external_search_result({
        'title': 'First',
        'url': 'https://example.test/first',
    }, translator.citation_state)
    second = register_external_search_result({
        'title': 'Second',
        'url': 'https://example.test/second',
    }, translator.citation_state)

    translator.feed({'tag': 'text', 'delta': f'A {first["ref"]}'})
    frames = translator.finish(
        f'A {first["ref"]}\n```python\nclient.responses.create(...) {second["ref"]}\n```\n'
        f'and `{second["ref"]}` stays code.',
    )
    finish_text = ''.join(frame.get('text') or '' for frame in frames)
    assert '[2](#source-2.1' not in finish_text
    roles = {
        source['index']: source['source_roles']
        for source in frames[-1]['sources']
    }
    assert 'cited' not in (roles.get('2.1') or [])


def test_final_sources_preserve_distinct_citation_indices_for_same_url():
    translator = AgentEventFrameTranslator(query='q')
    register_external_search_result({
        'title': 'Search result',
        'url': 'https://example.test/shared#search',
    }, translator.citation_state)

    frames = translator.finish({
        'text': 'Use [[9.1]].',
        'sources': [{
            'index': '9.1',
            'source_type': 'external',
            'title': 'Existing source',
            'url': 'https://example.test/shared',
            'content': 'Existing evidence',
        }],
    })

    assert [(source['index'], source['source_roles']) for source in frames[-1]['sources']] == [
        ('9.1', ['cited']),
        ('1.1', ['searched']),
    ]


def test_translator_counts_tool_call_turns_not_individual_calls():
    translator = AgentEventFrameTranslator(query='q')

    translator.feed({'tag': 'tool_calls', 'tool_calls': []})
    assert translator.tool_call_turns == 0

    translator.feed({
        'tag': 'tool_calls',
        'tool_calls': [
            {'id': 'call-1', 'function': {'name': 'kb_search', 'arguments': {'query': 'q'}}},
            {'id': 'call-2', 'function': {'name': 'calculator', 'arguments': {'exp': '1+1'}}},
        ],
    })
    assert translator.tool_call_turns == 1

    translator.feed({
        'tag': 'tool_calls',
        'tool_calls': [
            {'id': 'call-3', 'function': {'name': 'web_search', 'arguments': {'query': 'q'}}},
        ],
    })
    assert translator.tool_call_turns == 2


def test_translator_forwards_tool_limit_pending_as_structured_frame():
    translator = AgentEventFrameTranslator(query='q')
    pending = {
        'decision_id': 'decision-1',
        'used_rounds': 21,
        'round_limit': 21,
        'expanded_max_rounds': 200,
        'timeout_seconds': 120,
    }

    frames = translator.feed({'tag': 'tool_limit_pending', **pending})

    assert frames == [{
        'think': None,
        'text': None,
        'sources': [],
        'tool_limit_pending': pending,
    }]


def test_translator_forwards_media_capability_failure_as_structured_frame():
    translator = AgentEventFrameTranslator(query='生成一张柯基犬')
    dependency = {
        'status': 'blocked',
        'workflow': 'DIRECT_CHAT',
        'required': ['image_generator'],
        'missing': [{
            'id': 'image_generator',
            'label': '文生图模型',
            'available': False,
            'settings_url': '/settings?section=models&target=image_generator',
            'reason': '尚未配置文生图模型。',
        }],
        'message': '当前任务缺少：文生图模型。',
    }

    frames = translator.feed({
        'tag': 'tool_results',
        'tool_results': [{
            'id': 'call-image',
            'name': 'image_generator',
            'result': {
                'ok': False,
                'value': (
                    'MEDIA_CAPABILITY_DEPENDENCY_MISSING '
                    + json.dumps(dependency, ensure_ascii=False)
                ),
            },
        }],
    })

    assert frames[0]['capability_dependency'] == dependency


def test_translator_suppresses_ask_after_media_capability_failure():
    translator = AgentEventFrameTranslator(query='生成一张柯基犬')
    dependency = {
        'status': 'blocked',
        'workflow': 'DIRECT_CHAT',
        'required': ['image_generator'],
        'missing': [{
            'id': 'image_generator',
            'label': '文生图模型',
            'available': False,
            'settings_url': '/settings?section=models&target=image_generator',
            'reason': '尚未配置文生图模型。',
        }],
        'message': '当前任务缺少：文生图模型。',
    }
    marker = (
        'MEDIA_CAPABILITY_DEPENDENCY_MISSING '
        + json.dumps(dependency, ensure_ascii=False)
    )

    translator.feed({
        'tag': 'tool_results',
        'tool_results': [{
            'id': 'call-image',
            'name': 'image_generator',
            'result': {
                **dependency,
                '_agent_control': {'stop': True, 'final_text': marker},
            },
        }],
    })

    assert translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'redundant-ask',
        'questions': [{'text': '你希望怎么处理？', 'type': 'single'}],
    }) == []
    assert translator.ask_pending_emitted is False
    assert translator.finish(marker) == []


def test_translator_renders_every_parallel_tool_call_and_result():
    translator = AgentEventFrameTranslator(query='批量读取这些网页')
    calls = [
        {
            'id': f'call-{index}',
            'function': {
                'name': 'url_fetch',
                'arguments': {'url': f'https://example.test/{index}'},
            },
        }
        for index in range(5)
    ]

    call_text = ''.join(
        frame.get('text') or ''
        for frame in translator.feed({'tag': 'tool_calls', 'tool_calls': calls})
    )
    assert call_text.count('<tp id=') == 5
    assert call_text.count('<tool_call>') == 5
    for index in range(5):
        assert f'https://example.test/{index}' in call_text

    results = [
        {
            'id': f'call-{index}',
            'name': 'url_fetch',
            'result': {'final_url': f'https://example.test/{index}'},
        }
        for index in range(5)
    ]
    result_text = ''.join(
        frame.get('text') or ''
        for frame in translator.feed({'tag': 'tool_results', 'tool_results': results})
    )
    assert result_text.count('<trp id=') == 5
    assert result_text.count('<tool_result>') == 5


def test_searchbase_tool_rendering_extracts_provider_brand():
    text, preview_value = _tool_call_frame_text({
        'id': 'call-tavily',
        'function': {
            'name': 'TavilySearch_search',
            'arguments': {'query': 'agent news', 'max_results': 5},
        },
    })

    assert preview_value == 'agent news'
    assert 'Using **Tavily** search for **agent news**.' in text
    assert '"name":"TavilySearch_search"' in text

    result_text = _tool_result_frame_text({
        'id': 'call-tavily',
        'name': 'TavilySearch_search',
        'result': [{'title': 'Agent news item', 'url': 'https://example.test'}],
    }, preview_value=preview_value)

    assert '**Tavily** search for **agent news** returned **1** results.' in result_text
    assert '"name":"TavilySearch_search"' in result_text


def test_searchbase_tool_rendering_handles_multiword_and_special_brands():
    google_books_text, _ = _tool_call_frame_text({
        'id': 'call-books',
        'function': {
            'name': 'GoogleBooksSearch_search',
            'arguments': {'query': 'database internals'},
        },
    })
    semantic_text, _ = _tool_call_frame_text({
        'id': 'call-semantic',
        'function': {
            'name': 'SemanticScholarSearch_search',
            'arguments': {'query': 'retrieval augmented generation'},
        },
    })
    arxiv_text, _ = _tool_call_frame_text({
        'id': 'call-arxiv',
        'function': {
            'name': 'ArxivSearch_search',
            'arguments': {'query': 'tool use agents'},
        },
    })

    assert 'Using **Google Books** search for **database internals**.' in google_books_text
    assert 'Using **Semantic Scholar** search for **retrieval augmented generation**.' in semantic_text
    assert 'Using **Arxiv** search for **tool use agents**.' in arxiv_text


def test_searchbase_tool_rendering_supports_zh_and_content_methods():
    call_text, preview_value = _tool_call_frame_text({
        'id': 'call-content',
        'function': {
            'name': 'SciverseSearch_get_content',
            'arguments': {'item': {'title': '论文标题', 'url': 'https://example.test/paper'}},
        },
    }, language='zh')

    assert preview_value == '论文标题/https://example.test/paper'
    assert '正在读取 **Sciverse** 搜索结果 **论文标题/https://example.test/paper**。' in call_text

    result_text = _tool_result_frame_text({
        'id': 'call-content',
        'name': 'SciverseSearch_get_content',
        'result': {'text': '论文正文'},
    }, language='zh', preview_value=preview_value)

    assert '已成功读取 **Sciverse** 搜索结果 **论文标题/https://example.test/paper** 的内容。' in result_text


def test_skill_reference_rendering_does_not_treat_content_error_words_as_failure():
    result_text = _tool_result_frame_text({
        'id': 'call-reference',
        'name': 'read_reference',
        'result': 'Error handling for failed PDF operations is documented here.',
    }, language='zh', preview_value='reference.md')

    assert '已成功加载 **reference.md** 技能的参考资料。' in result_text


def test_tool_rendering_preserves_explicit_approval_signal():
    result_text = _tool_result_frame_text({
        'id': 'call-reference',
        'name': 'read_reference',
        'result': {
            'ok': False,
            'value': 'Reading reference.md requires approval.',
            'needs_approval': True,
        },
    }, language='zh', preview_value='reference.md')

    assert '此操作需要确认后才能继续。' in result_text


def test_skill_reference_rendering_preserves_explicit_tool_failure():
    result_text = _tool_result_frame_text({
        'id': 'call-reference',
        'name': 'read_reference',
        'result': {
            'ok': False,
            'value': 'reference.md not found',
        },
    }, language='zh', preview_value='reference.md')

    assert '未能读取 **reference.md** 技能参考资料。' in result_text


def test_workflow_rendering_normalizes_canonical_success_and_failure():
    success_text = _tool_result_frame_text({
        'id': 'call-workflow-success',
        'name': 'trigger_writer_workflow',
        'result': {
            'ok': True,
            'value': {'outcome': 'queued', 'reason': 'accepted'},
        },
    })
    failure_text = _tool_result_frame_text({
        'id': 'call-workflow-failure',
        'name': 'trigger_writer_workflow',
        'result': {
            'ok': False,
            'value': 'Workflow service is unavailable',
        },
    })

    assert 'The workflow is queued and waiting to run.' in success_text
    assert 'The workflow could not start. Please review the error details.' in failure_text
    assert 'Workflow service is unavailable' in failure_text
    assert '{result.' not in success_text
    assert '{result.' not in failure_text


def test_create_skill_rendering_uses_single_segment_name_and_preserves_failure():
    call_text, preview_value = _tool_call_frame_text({
        'id': 'call-create-skill',
        'function': {
            'name': 'SkillManagementToolkit_create_skill',
            'arguments': {
                'name': 'skill',
                'content': '---\nname: skill\ndescription: Test skill.\n---\nUse it.',
            },
        },
    }, language='zh')

    assert preview_value == 'skill'
    assert '正在创建 **skill** 技能。' in call_text

    result_text = _tool_result_frame_text({
        'id': 'call-create-skill',
        'name': 'SkillManagementToolkit_create_skill',
        'result': {
            'ok': False,
            'value': "Skill name 'internal2/skill' is invalid.",
        },
    }, language='zh', preview_value='internal2/skill')

    assert '未能创建 **internal2/skill** 技能。' in result_text


def test_html_edit_counts_in_default_tool_preview():
    for name in ('write', 'edit'):
        event = {'id': 'change', 'name': name, 'result': {'ok': True, 'value': json.dumps({
            'path': '/work/article.html', 'lines_added': 3, 'lines_removed': 0,
        })}}
        preview = _tool_result_frame_text(event, language='zh', preview_value='/work/article.html').split('</trp>')[0]
        assert '/work/article.html' in preview and '+3 −0' in preview


def test_unified_grep_rendering_uses_target_and_distinguishes_zero_hits():
    call_text, preview = _tool_call_frame_text({
        'id': 'grep-1',
        'function': {
            'name': 'grep',
            'arguments': {'target': 'papers.pdf', 'pattern': '实验'},
        },
    }, language='zh')
    result_text = _tool_result_frame_text({
        'id': 'grep-1',
        'name': 'grep',
        'result': {
            'success': True,
            'tool': 'grep',
            'result': {'target': 'papers.pdf', 'total': 0, 'matches': []},
        },
    }, language='zh', preview_value=preview)

    assert '正在用 grep 搜索 **实验**' in call_text
    assert 'papers.pdf' not in call_text.split('</tp>', 1)[0]
    assert '文件中没有找到匹配行' in result_text
    assert '已找到' not in result_text


def test_translator_accumulates_mail_draft_cards():
    translator = AgentEventFrameTranslator(query='send two mails')
    first = translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'a1',
        'questions': [{'text': '确认发送这封邮件？', 'type': 'boolean', 'choices': ['是', '否']}],
        'mail_draft': {'draft_id': 'draft_one', 'subject': 'one'},
    })
    second = translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'a2',
        'questions': [{'text': '确认发送这封邮件？', 'type': 'boolean', 'choices': ['是', '否']}],
        'mail_draft': {'draft_id': 'draft_two', 'subject': 'two'},
    })
    assert len(first[0]['ask_pending']['mail_drafts']) == 1
    assert first[0]['ask_pending']['mail_draft_only'] is True
    drafts = second[0]['ask_pending']['mail_drafts']
    assert [item['draft_id'] for item in drafts] == ['draft_one', 'draft_two']
    assert second[0]['ask_pending']['mail_draft']['draft_id'] == 'draft_two'
    assert translator.ask_pending_emitted is True
    assert translator.run.ask_pending is True


def test_translator_sent_mail_draft_keeps_final_answer():
    translator = AgentEventFrameTranslator(query='send mail')
    frames = translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'a1',
        'mail_draft': {
            'draft_id': 'draft_one',
            'status': 'sent',
            'subject': 'one',
            'attachments': ['invoice.pdf'],
        },
    })
    assert frames[0]['ask_pending']['mail_draft']['status'] == 'sent'
    assert translator.ask_pending_emitted is False
    assert translator.run.ask_pending is False
    final_frames = translator.finish({'text': '邮件已发送'})
    assert any('邮件已发送' in str(frame.get('text') or '') for frame in final_frames)


def test_translator_keeps_mail_draft_after_capability_marker():
    translator = AgentEventFrameTranslator(query='send mail')
    translator.capability_dependency_emitted = True
    dropped = translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'plain',
        'questions': [{'text': 'configure?', 'type': 'boolean', 'choices': ['yes', 'no']}],
    })
    kept = translator.feed({
        'tag': 'ask_pending',
        'ask_id': 'mail',
        'mail_draft': {'draft_id': 'draft_keep', 'subject': 'preview', 'status': 'draft'},
    })
    assert dropped == []
    assert kept[0]['ask_pending']['mail_draft']['draft_id'] == 'draft_keep'


def test_translator_clears_mail_wait_after_all_receipts_but_preserves_other_questions():
    for other_question in (False, True):
        translator = AgentEventFrameTranslator(query='send mail')
        if other_question:
            translator.feed({'tag': 'ask_pending', 'questions': [{'text': 'Other question'}]})
        for draft_id in ('one', 'two'):
            translator.feed({'tag': 'ask_pending', 'mail_draft': {'draft_id': draft_id, 'status': 'draft'}})
        first = translator.feed({'tag': 'ask_pending', 'mail_draft': {'draft_id': 'one', 'status': 'sent'}})
        assert first[0]['ask_pending']['mail_draft']['draft_id'] == 'one'
        assert translator.run.ask_pending is True
        translator.feed({'tag': 'ask_pending', 'mail_draft': {'draft_id': 'two', 'status': 'sent'}})
        assert translator.ask_pending_emitted is other_question
        assert translator.run.ask_pending is other_question


@pytest.mark.parametrize('mail_first', [False, True])
def test_translator_composite_ask_preserves_ordinary_question_and_latest_mail_cards(mail_first):
    translator = AgentEventFrameTranslator(query='mail and question')
    ordinary = {
        'tag': 'ask_pending', 'ask_id': 'ordinary-1', 'title': 'Choose a date',
        'description': 'Scheduling question', 'questions': [{'text': 'Which date?', 'type': 'text'}],
    }
    mail = {
        'tag': 'ask_pending', 'ask_id': 'mail-1', 'title': 'Mail preview',
        'questions': [{'text': 'Confirm mail?', 'type': 'boolean'}],
        'mail_draft': {'draft_id': 'one', 'status': 'draft', 'revision': 1},
    }
    for event in ([mail, ordinary] if mail_first else [ordinary, mail]):
        frames = translator.feed(event)
    composite = frames[0]['ask_pending']
    for key in ('ask_id', 'title', 'description', 'questions'):
        assert composite[key] == ordinary[key]
    assert composite['mail_draft_only'] is False
    assert composite['mail_drafts'] == [mail['mail_draft']]
    assert translator.run.ask_pending is True

    latest = translator.feed({
        **mail, 'ask_id': 'mail-receipt', 'questions': [],
        'mail_draft': {'draft_id': 'one', 'status': 'sent', 'revision': 1},
    })[0]['ask_pending']
    assert latest['ask_id'] == 'ordinary-1'
    assert latest['questions'] == ordinary['questions']
    assert latest['mail_drafts'][0]['status'] == 'sent'
    assert latest['mail_draft_only'] is False
    assert translator.run.ask_pending is True
    assert composite['mail_drafts'][0]['status'] == 'draft'

    newer = {**ordinary, 'ask_id': 'ordinary-2', 'title': 'Choose a place'}
    latest = translator.feed(newer)[0]['ask_pending']
    assert latest['ask_id'] == 'ordinary-2'
    assert latest['title'] == 'Choose a place'
    assert latest['mail_drafts'][0]['status'] == 'sent'


def test_translator_recognizes_explicit_composite_ask_and_plain_asks():
    translator = AgentEventFrameTranslator(query='question')
    plain = translator.feed({
        'tag': 'ask_pending', 'ask_id': 'plain', 'questions': [{'text': 'Question'}],
    })[0]['ask_pending']
    assert plain['mail_draft_only'] is False
    assert plain['mail_drafts'] == []
    composite = {
        'tag': 'ask_pending', 'ask_id': 'composite', 'mail_draft_only': False,
        'questions': [{'text': 'Another question'}],
        'mail_drafts': [{'draft_id': 'one', 'status': 'draft'}],
    }
    translator.feed(composite)
    latest = translator.feed({
        'tag': 'ask_pending', 'ask_id': 'receipt',
        'mail_draft': {'draft_id': 'one', 'status': 'sent'},
    })[0]['ask_pending']
    assert latest['ask_id'] == 'composite'
    assert latest['questions'] == composite['questions']
    assert latest['mail_drafts'][0]['status'] == 'sent'
    assert latest['mail_draft_only'] is False
