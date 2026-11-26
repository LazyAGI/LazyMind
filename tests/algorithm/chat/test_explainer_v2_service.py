import asyncio
import json

import lazyllm
from unittest.mock import Mock

from lazymind.chat.service import chat_service
from lazymind.chat.service.chat_request import ChatRequest
from lazymind.chat.service.explainer_v2 import harness, service
from lazymind.chat.service.explainer_v2.storage import RunStore


def test_v2_stream_uses_fresh_stages_and_delivers_only_after_browser(provider, monkeypatch, tmp_path):
    model = 'v2-model'
    claim = {'claim_id': 'c1', 'statement': 'A grows to AB.', 'evidence_type': 'teaching_example'}
    outline = {'id': 's1', 'kind': 'point', 'title': 'Add B', 'message': 'A grows to AB.',
               'estimated_seconds': 60, 'claim_ids': ['c1']}
    slide = {**outline, 'visual': {'items': [{'id': 'a', 'label': 'AB'}]},
             'speaker_notes': 'Explain the transition. ' * 40}
    outputs = [{'evidence': [claim]}, {'title': 'One transition', 'slides': [outline]}, slide, {'issues': []}]
    provider.script[model] = [
        {'finish': 'tool_calls', 'message': {'role': 'assistant', 'content': '', 'tool_calls': [
            {'index': 0, 'id': f'result-{i}', 'type': 'function',
             'function': {'name': 'submit_result', 'arguments': json.dumps({'payload': json.dumps(output)})}}
        ]}} for i, output in enumerate(outputs)
    ]
    cfg = provider.config(model)
    monkeypatch.setattr(lazyllm, 'AutoModel', lambda **_: lazyllm.OnlineChatModule(
        source='openai', model=model, type='llm', url=cfg['llm']['base_url'], api_key=cfg['llm']['api_key']))
    monkeypatch.setattr(chat_service, 'resolve_task_profile', Mock(side_effect=AssertionError('profile used')))
    store = RunStore(tmp_path)
    checks = []

    async def browser(path, output):
        checks.append(path)
        assert path.is_file()
        return {'status': 'passed', 'issues': [], 'screenshots': []}

    original_generate = harness.generate

    async def generate(request, **kwargs):
        return await original_generate(request, **kwargs, store=store, browser=browser)

    monkeypatch.setattr(service, 'generate', generate)
    req = ChatRequest.model_validate({
        'message': {'query': 'Explain A to AB', 'history': [{'role': 'user', 'content': 'HISTORY_POISON'}]},
        'conversation': {'surface': 'knowledge_document_preview', 'user_id': 'alice',
                         'session_id': 'v2-service-test', 'conversation_id': 'reader'},
        'runtime': {'llm_config': cfg, 'skip_sensitive_filter': True,
                    'environment_context': {'detail': 'ENV_POISON'}},
        'agent': {'loaded_skills': [{'name': 'SKILL_POISON'}]},
        'document_context': {'technical_explainer': 'harness_v2', 'include_current_paper': False,
                             'explainer_brief': {'topic': 'Explain A to AB', 'duration_minutes': 1,
                                                 'audience': {'knowledge_level': '  '}}}
    })

    async def consume():
        response = await chat_service.handle_chat(req)
        return [json.loads(line.removeprefix('data:'))['data'] async for line in response.body_iterator]

    frames = asyncio.run(consume())
    assert frames[-1]['runtime_event']['data']['status'] == 'completed', frames
    assert len(checks) == 1
    html = ''.join(f.get('text') or '' for f in frames)
    assert '<!doctype html>' in html.lower()
    assert 'data-lazymind-technical-explainer' in html
    text = json.dumps(provider.requests, ensure_ascii=False)
    for poison in ('HISTORY_POISON', 'ENV_POISON', 'SKILL_POISON'):
        assert poison not in text
    assert '该专业大学本科已毕业水平' in text
    final = list(tmp_path.rglob('final.html'))
    assert len(final) == 1
    assert final[0].read_text() in html
