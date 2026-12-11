"""The authoring projection must not discard evidence or editable read windows."""
import copy
import json

from lazyllm.tools.agent import TOOL_OBSERVATION_KEY
from lazymind.chat.service.topic_explainer.context import make_explainer_history_compactor


def turn(key, name, args, value=None, ok=True):
    return [
        {'role': 'assistant', 'tool_calls': [{'id': key, 'type': 'function',
          'function': {'name': name, 'arguments': json.dumps(args)}}]},
        {'role': 'tool', 'name': name, 'tool_call_id': key, 'content': str(value),
         TOOL_OBSERVATION_KEY: {'version': 1, 'ok': ok, 'value': value, 'error': '' if ok else 'failed'}},
    ]


def test_applied_payload_reduced_without_mutating_transcript_or_latest_turn():
    history = turn('a', 'write', {'path': '/work/a.html', 'content': 'long body ' * 1000}, {'path': '/work/a.html'})
    history += turn('b', 'edit', {'path': '/work/a.html', 'old_text': 'x' * 1000, 'new_text': 'y' * 1000}, {'path': '/work/a.html'})
    original = copy.deepcopy(history)
    prior, current = make_explainer_history_compactor()(history, 1)
    assert len(json.dumps(prior)) < len(json.dumps(history)) / 2
    assert history == original
    assert prior[2:] == history[2:]
    assert prior[0]['tool_calls'][0]['id'] == 'a'
    assert json.loads(prior[0]['tool_calls'][0]['function']['arguments'])['path'] == '/work/a.html'
    assert prior[1] == history[1]
    assert current == []


def test_sources_failed_calls_user_messages_and_current_split_are_preserved():
    history = [{'role': 'user', 'content': 'preserve request'}]
    history += turn('s', 'read', {'path': '/sources/a'}, {'path': '/sources/a', 'text': 'source ' * 1000})
    history += turn('e', 'edit', {'path': '/work/a', 'old_text': 'error ' * 1000, 'new_text': ''}, 'failed', False)
    history += turn('c', 'write', {'path': '/work/a', 'content': 'current ' * 1000}, {'path': '/work/a'})
    prior, current = make_explainer_history_compactor()(history[:-1], 0, current_round_messages=history[-1:])
    assert prior + current == history


def test_latest_read_windows_survive_until_mutation_or_same_window_reread():
    first = turn('a', 'read', {'path': '/work/a', 'offset': 1}, {'path': '/work/a', 'text': 'old ' * 1000})
    second = turn('b', 'read', {'path': '/work/a', 'offset': 100}, {'path': '/work/a', 'text': 'next ' * 1000})
    latest = turn('c', 'read', {'path': '/work/a', 'offset': 1}, {'path': '/work/a', 'text': 'new ' * 1000})
    history = first + second + latest
    prior, _ = make_explainer_history_compactor()(history, 0)
    assert len(prior[1]['content']) < len(first[1]['content'])
    assert prior[2:] == history[2:]
    mutation = turn('d', 'edit', {'path': '/work/a', 'old_text': 'x', 'new_text': 'y'}, {'path': '/work/a'})
    prior, _ = make_explainer_history_compactor()(history + mutation, 1)
    assert len(prior[3]['content']) < len(second[1]['content'])
    assert len(prior[5]['content']) < len(latest[1]['content'])
    assert prior[-2:] == mutation


def test_base_receives_raw_history_and_dynamic_budget_arguments():
    seen = {}
    def base(history, keep, **kwargs):
        seen.update(kwargs)
        seen['history'] = copy.deepcopy(history)
        return history, kwargs['current_round_messages']
    history = turn('a', 'write', {'path': '/work/a', 'content': 'large ' * 1000}, {'path': '/work/a'})
    budget = lambda: None
    prior, _ = make_explainer_history_compactor(base_compactor=base)(history, 0, budget_provider=budget)
    assert len(json.dumps(prior)) < len(json.dumps(history))
    assert seen['budget_provider'] is budget
    assert seen['history'] == history


def test_mixed_parallel_call_preserves_failed_arguments_and_unknown_success():
    success = turn('a', 'write', {'path': '/work/a', 'content': 'body ' * 1000}, {'path': '/work/a'})
    failure = turn('b', 'edit', {'path': '/work/b', 'old_text': 'bad ' * 1000, 'new_text': ''}, 'failure', False)
    success[0]['tool_calls'].extend(failure[0]['tool_calls'])
    history = success + failure[1:]
    original = copy.deepcopy(history)
    prior, _ = make_explainer_history_compactor()(history, 0)
    assert prior[0]['tool_calls'][1] == original[0]['tool_calls'][1]
    assert prior[1:] == original[1:]
    assert history == original
    history[1][TOOL_OBSERVATION_KEY]['ok'] = None
    assert make_explainer_history_compactor()(history, 0)[0] == history


def test_partial_or_malformed_tool_turn_is_untouched():
    history = turn('a', 'write', {'path': '/work/a', 'content': 'body ' * 1000}, {'path': '/work/a'})
    history[1]['tool_call_id'] = 'different'
    assert make_explainer_history_compactor()(history, 0)[0] == history
    history[1]['tool_call_id'] = 'a'
    history[0]['tool_calls'][0]['function']['arguments'] = 'not JSON'
    assert make_explainer_history_compactor()(history, 0)[0] == history


def test_batch_edit_payloads_compact_and_preserve_order_and_flags():
    args = {'path': '/work/a', 'edits': [
        {'old_text': 'old ' * 1000, 'new_text': 'new ' * 1000, 'replace_all': True},
        {'old_text': 'keep small', 'new_text': 'large ' * 1000},
    ]}
    history = turn('a', 'edit', args, {'path': '/work/a', 'edits': 2})
    original = copy.deepcopy(history)
    prior, _ = make_explainer_history_compactor()(history, 0)
    projected = json.loads(prior[0]['tool_calls'][0]['function']['arguments'])
    assert len(json.dumps(projected)) < 1000
    assert len(projected['edits']) == 2
    assert projected['edits'][0]['replace_all'] is True
    assert projected['edits'][1]['old_text'] == 'keep small'
    assert history == original


def test_obsolete_read_structured_observation_does_not_restore_old_body():
    history = turn('a', 'read', {'path': '/work/a'},
                   {'path': '/work/a', 'text': 'obsolete body ' * 1000, 'next_offset': 151, 'offset': 1})
    history += turn('b', 'write', {'path': '/work/a', 'content': 'new'}, {'path': '/work/a'})
    original = copy.deepcopy(history)
    prior, _ = make_explainer_history_compactor()(history, 0)
    observation = prior[1][TOOL_OBSERVATION_KEY]
    assert len(observation['value']['text']) < 500
    assert observation['value']['next_offset'] == 151
    assert observation['value']['path'] == '/work/a'
    assert history == original


def test_same_offset_in_other_view_does_not_supersede_window():
    history = turn('a', 'read', {'path': '/work/a', 'view': 'source'}, {'path': '/work/a', 'text': 'source ' * 1000})
    history += turn('b', 'read', {'path': '/work/a', 'view': 'text'}, {'path': '/work/a', 'text': 'text ' * 1000})
    assert make_explainer_history_compactor()(history, 0)[0] == history


def test_local_edit_preserves_only_the_source_windows_still_valid(tmp_path):
    from test_topic_explainer_workspace import workspace

    w = workspace(tmp_path)
    path = '/work/a.html'
    w.write(path, 'first ' * 100 + '\nsecond ' * 100 + '\nlast ' * 100)
    first, changed = (w.read(path, offset=offset, limit=1) for offset in (1, 2))
    history = turn('first', 'read', {'path': path, 'offset': 1, 'limit': 1}, first)
    history += turn('changed', 'read', {'path': path, 'offset': 2, 'limit': 1}, changed)
    history += turn('prose', 'read', {'path': path, 'view': 'text'}, w.read(path, view='text'))
    edit = {'path': path, 'old_text': 'second', 'new_text': 'updated', 'replace_all': True}
    history += turn('edit', 'edit', edit, w.edit(**edit))
    compact = make_explainer_history_compactor(work_lines=w._lines)
    prior, _ = compact(history, 0)
    assert prior[1] == history[1]
    assert 'Obsolete work-file read' in prior[3]['content']
    assert 'Obsolete work-file read' in prior[5]['content']
    assert history[1][TOOL_OBSERVATION_KEY]['value']['revision'] != w.read(path)['revision']


def test_two_pass_projection_with_real_base_preserves_sources_and_errors():
    from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor
    compact = make_explainer_history_compactor(base_compactor=make_history_compactor(max_input_tokens=100_000))
    history = turn('a', 'write', {'path': '/work/a', 'content': 'body ' * 1000}, {'path': '/work/a'})
    history += turn('s', 'read', {'path': '/sources/a'}, {'path': '/sources/a', 'text': 'source evidence'})
    history += turn('e', 'edit', {'path': '/work/a', 'old_text': 'failed body ' * 1000, 'new_text': ''}, 'failed', False)
    runtime_state = {}
    first, _ = compact(history, 0, runtime_state=runtime_state)
    second, _ = compact(history, 0, runtime_state=runtime_state)
    assert first == second
    from lazyllm.tools.agent import strip_tool_observations
    assert first[2:] == strip_tool_observations(history[2:])
    assert len(first[0]['tool_calls'][0]['function']['arguments']) < 500


def test_aging_authoring_turn_preserves_base_projection_state():
    from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor
    compact = make_explainer_history_compactor(base_compactor=make_history_compactor(max_input_tokens=100_000))
    history = turn('a', 'write', {'path': '/work/a', 'content': 'first ' * 1000}, {'path': '/work/a'})
    history += turn('b', 'write', {'path': '/work/a', 'content': 'second ' * 1000}, {'path': '/work/a'})
    runtime_state = {}
    compact(history, 1, runtime_state=runtime_state)
    # Model a prior committed summary, retaining the source range it replaced.
    runtime_state['entries'][0]['kind'] = 'summary'
    runtime_state['entries'][0]['message'] = {'role': 'assistant', 'content': 'Committed summary'}
    runtime_state['next_pressure_tokens'] = 999_999
    history += turn('c', 'write', {'path': '/work/a', 'content': 'third ' * 1000}, {'path': '/work/a'})
    prior, _ = compact(history, 1, runtime_state=runtime_state)
    assert runtime_state['last_reconcile_reason'] == 'appended'
    assert runtime_state['next_pressure_tokens'] == 999_999
    assert prior[0] == {'role': 'assistant', 'content': 'Committed summary'}
    assert len(prior[2]['tool_calls'][0]['function']['arguments']) < 500
    assert prior[-2]['tool_calls'] == history[-2]['tool_calls']


def test_base_compacted_read_is_not_replaced_by_authoring_overlay():
    history = turn('a', 'read', {'path': '/work/a'}, {'path': '/work/a', 'text': 'body ' * 1000})
    history += turn('b', 'write', {'path': '/work/a', 'content': 'new'}, {'path': '/work/a'})
    def base(messages, keep, **kwargs):
        result = copy.deepcopy(messages)
        result[1]['content'] = 'Base spill reference'
        return result, []
    prior, _ = make_explainer_history_compactor(base_compactor=base)(history, 0)
    assert prior[1]['content'] == 'Base spill reference'


def test_native_thinking_with_parallel_tools_notices_and_real_compaction(monkeypatch):
    from inspect import signature
    from io import BytesIO
    import pytest
    import requests
    import lazyllm
    from lazyllm.common import new_session
    from lazyllm.module.llms.onlinemodule.supplier.claude import ClaudeChat
    from lazyllm.tools.agent.functionCall import FunctionCall
    from lazyllm.tools.agent.toolsManager import ToolManager
    from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor

    if ('persist_model_context' not in signature(FunctionCall).parameters
            or '_continuation_context' not in signature(ClaudeChat.forward).parameters):
        pytest.skip('Requires persistent model notices and native Claude continuation support')

    def write(path: str, content: str):
        '''Save content.

        Args:
            path (str): File path.
            content (str): File content.
        '''
        return {'path': path}

    def read(path: str):
        '''Read content.

        Args:
            path (str): File path.
        '''
        return {'path': path, 'text': 'saved'}

    for keep in [1, 100]:
        calls = [
            [{'type': 'tool_use', 'id': 'a', 'name': 'write',
              'input': {'path': '/work/a', 'content': 'body ' * 500}},
             {'type': 'tool_use', 'id': 'b', 'name': 'write',
              'input': {'path': '/work/b', 'content': 'body ' * 500}}],
            [{'type': 'tool_use', 'id': 'c', 'name': 'read', 'input': {'path': '/work/a'}}],
            [{'type': 'tool_use', 'id': 'd', 'name': 'read', 'input': {'path': '/work/b'}}],
            [{'type': 'text', 'text': 'Done'}],
        ]
        sent = []
        def send(session, request, **kwargs):
            sent.append(json.loads(request.body))
            index = len(sent) - 1
            content = [{'type': 'thinking', 'thinking': '', 'signature': f'signed-{index}'}, *calls[index]]
            response = requests.Response()
            response.status_code = 200
            response._content = json.dumps({'type': 'message', 'content': content,
                'stop_reason': 'tool_use' if index < 3 else 'end_turn',
                'usage': {'input_tokens': 100, 'output_tokens': 100}}).encode()
            response._content_consumed = True
            response.raw = BytesIO()
            response.request = request
            return response
        monkeypatch.setattr(requests.Session, 'send', send)
        with new_session(f'native-compaction-{keep}'):
            model = ClaudeChat(api_key='fixture', model='claude-sonnet-5-5',
                               base_url='https://provider.test/v1/', stream=False)
            notices = iter(['budget 1', 'budget 2', 'budget 3', 'budget 4'])
            compact = make_explainer_history_compactor(
                base_compactor=make_history_compactor(max_input_tokens=100_000))
            fc = FunctionCall(model, _tool_manager=ToolManager([write, read]), keep_full_turns=keep,
                              history_compactor=compact, model_context_provider=lambda: next(notices),
                              persist_model_context=True)
            result = fc('Create and check two files')
            result = fc(result)
            result = fc(result)
            assert fc(result) == 'Done'
            history = copy.deepcopy(lazyllm.locals['_lazyllm_agent']['history'])
        second = [m for m in sent[1]['messages'] if m['role'] == 'assistant']
        assert second[0]['content'][0]['type'] == 'thinking'
        third = [m for m in sent[3]['messages'] if m['role'] == 'assistant']
        assert all(any(b['type'] == 'thinking' for b in m['content']) == (keep == 100) for m in third)
        assert [m['content'] for m in sent[3]['messages'] if str(m.get('content', '')).startswith('budget')] == [
            'budget 1', 'budget 2', 'budget 3', 'budget 4']
        result_ids = [b['tool_use_id'] for m in sent[3]['messages'] if isinstance(m.get('content'), list)
                      for b in m['content'] if b['type'] == 'tool_result']
        assert result_ids == ['a', 'b', 'c', 'd']
        assert 'body body' in str(history)  # Compaction does not mutate the durable transcript.
