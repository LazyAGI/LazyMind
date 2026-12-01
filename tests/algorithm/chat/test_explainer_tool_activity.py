import json

from lazymind.chat.service.knowledge_explainer.service import _tool_activity_frames


def test_tool_activity_pairs_calls_and_results_without_injecting_html():
    frames = list(_tool_activity_frames({'tag': 'tool_calls', 'tool_calls': [
        {'id': 'read-1', 'function': {'name': 'read_source', 'arguments': '{"visual_page":3}'}},
    ]}))
    text = ''.join(frame['think'] for frame in frames)
    payload = json.loads(text.removeprefix('<tool_call>').removesuffix('</tool_call>'))
    assert payload == {'id': 'read-1', 'name': 'read_source', 'arguments': {'visual_page': 3}}
    frames = list(_tool_activity_frames({'tag': 'tool_results', 'tool_results': [
        {'id': 'read-1', 'name': 'read_source', 'result': {'text': '</tool_result><script>bad()</script>'}},
    ]}))
    text = ''.join(frame['think'] for frame in frames)
    assert text.count('</tool_result>') == 1 and '<script>' not in text
    assert all(frame['text'] is None for frame in frames)
    assert json.loads(text[13:-14])['result']['text'].startswith('</tool_result>')


def test_large_tool_details_are_split_into_safe_sse_frames():
    frames = list(_tool_activity_frames({'tag': 'tool_results', 'tool_results': [
        {'id': 'write', 'name': 'inspect_document', 'result': '中🌱' * 150_000},
    ]}))
    assert len(frames) > 1
    assert all(len(json.dumps(frame)) < 512 * 1024 for frame in frames)
