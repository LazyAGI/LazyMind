import json

from lazymind.chat.service.component import AgentEventFrameTranslator
from lazymind.chat.service.knowledge_explainer.service import _chunk_frame


def test_tool_activity_pairs_calls_and_results_without_injecting_html():
    translator = AgentEventFrameTranslator(query='解释一下原理', run_id='run-1')
    call_frames = [chunk for frame in translator.feed({'tag': 'tool_calls', 'tool_calls': [
        {'id': 'read-1', 'function': {'name': 'read', 'arguments': '{"path":"/sources/paper.pdf"}'}},
    ]}) for chunk in _chunk_frame(frame)]
    text = ''.join(frame.get('text') or '' for frame in call_frames)
    assert '<tp id="read-1">' in text and '</tp>' in text
    call_json = text.split('<tool_call>', 1)[1].split('</tool_call>', 1)[0]
    assert json.loads(call_json) == {'id': 'read-1', 'name': 'read', 'arguments': {'path': '/sources/paper.pdf'}}

    result_frames = [chunk for frame in translator.feed({'tag': 'tool_results', 'tool_results': [
        {'id': 'read-1', 'name': 'read', 'result': {'text': '</tool_result><script>bad()</script>'}},
    ]}) for chunk in _chunk_frame(frame)]
    text = ''.join(frame.get('text') or '' for frame in result_frames)
    assert '<trp id="read-1">' in text and '</trp>' in text
    assert text.count('</tool_result>') == 1 and '<script>' not in text
    result_json = text.split('<tool_result>', 1)[1].split('</tool_result>', 1)[0]
    assert json.loads(result_json)['result']['text'].startswith('</tool_result>')


def test_large_tool_details_are_split_into_safe_sse_frames():
    translator = AgentEventFrameTranslator(query='explain', run_id='run-2')
    frames = [chunk for frame in translator.feed({'tag': 'tool_results', 'tool_results': [
        {'id': 'write', 'name': 'read', 'result': '中🌱' * 150_000},
    ]}) for chunk in _chunk_frame(frame)]
    assert len(frames) > 1
    assert all(len(json.dumps({'text': frame.get('text'), 'think': frame.get('think')})) < 512 * 1024 for frame in frames)
