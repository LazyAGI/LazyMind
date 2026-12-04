from __future__ import annotations

import copy
import json

import pytest

from lazyllm.tools.agent.base import TOOL_OBSERVATION_KEY

from lazymind.chat.engine.agent_runtime.pruner import make_history_compactor
from lazymind.chat.engine.agent_runtime.projection_state import (
    clone_entries,
    fingerprint_message,
    message_tokens,
    reconcile_projection,
    render_projection,
    split_projection,
    transition_metrics,
)
from lazymind.config import config


VALID_SUMMARY = '\n'.join([
    '## Current task',
    'Compress context.',
    '## Key constraints',
    'Keep authoritative history.',
    '## Progress and decisions',
    'Older context was summarized.',
    '## Important files and tool results',
    'No files changed.',
    '## Pending work',
    'Continue the task.',
    '## Active skills',
    '[]',
    '## Artifact coordinates',
    '[]',
    '## Citation map',
    '[]',
    '## Spill paths',
    '[]',
])


def _projected(result):
    prior, current = result
    return list(prior) + list(current)


def test_projection_append_preserves_existing_entries_byte_for_byte() -> None:
    state: dict[str, object] = {}
    history = [{'role': 'user', 'content': 'first'}]
    reconcile_projection(history, state)
    before = json.dumps(state['entries'], ensure_ascii=False, sort_keys=True)

    reconcile_projection(history + [{'role': 'assistant', 'content': 'second'}], state)

    assert json.dumps(state['entries'][:1], ensure_ascii=False, sort_keys=True) == before
    assert state['entries'][1]['source_start'] == 1
    assert state['entries'][1]['model_visible'] is False


def test_projection_prefix_mutation_and_shorter_view_rebuild_safely() -> None:
    state: dict[str, object] = {}
    history = [
        {'role': 'user', 'content': 'first'},
        {'role': 'assistant', 'content': 'second'},
    ]
    reconcile_projection(history, state)

    mutated = copy.deepcopy(history)
    mutated[0]['content'] = 'changed'
    _state, rebuilt = reconcile_projection(mutated, state)
    assert rebuilt
    assert state['last_reconcile_reason'] == 'source_prefix_mismatch'
    assert state['entries'][0]['message']['content'] == 'changed'

    _state, rebuilt = reconcile_projection(mutated[:1], state)
    assert rebuilt
    assert state['last_reconcile_reason'] == 'source_shortened'
    assert len(state['entries']) == 1


def test_projection_render_strips_internal_message_fields_upstream() -> None:
    state: dict[str, object] = {}
    reconcile_projection([{
        'role': 'user',
        'content': 'raw',
        'history_seq': 3,
        TOOL_OBSERVATION_KEY: {
            'version': 1,
            'ok': True,
            'value': {'secret': 'large observation' * 100},
            'error': '',
        },
    }], state)
    state['entries'][0]['message']['_lazymind_meta'] = {'kind': 'runtime_summary'}

    rendered = render_projection(state['entries'])

    assert '_lazymind_meta' in state['entries'][0]['message']
    assert 'history_seq' in state['entries'][0]['message']
    assert TOOL_OBSERVATION_KEY in state['entries'][0]['message']
    assert '_lazymind_meta' not in rendered[0]
    assert 'history_seq' not in rendered[0]
    assert TOOL_OBSERVATION_KEY not in rendered[0]


def test_observation_sidecar_does_not_change_model_tokens_or_fingerprint() -> None:
    message = {'role': 'tool', 'name': 'read_file', 'content': 'visible result'}
    with_observation = {
        **message,
        TOOL_OBSERVATION_KEY: {
            'version': 1,
            'ok': True,
            'value': {'secret': 'large observation' * 1_000},
            'error': '',
        },
    }

    assert message_tokens(with_observation) == message_tokens(message)
    assert fingerprint_message(with_observation) == fingerprint_message(message)


def test_cache_disruption_excludes_newly_appended_unseen_entries() -> None:
    previous = [
        {
            'source_start': 0,
            'source_end': 1,
            'message': {'role': 'tool', 'content': 'old visible'},
            'kind': 'full',
            'model_visible': True,
        },
        {
            'source_start': 1,
            'source_end': 2,
            'message': {'role': 'tool', 'content': 'new unseen'},
            'kind': 'full',
            'model_visible': False,
        },
    ]
    candidate = clone_entries(previous)
    candidate[0]['message']['content'] = 'short'
    candidate[0]['kind'] = 'compacted'
    metrics = transition_metrics(
        previous,
        candidate,
        before_total=100,
        after_total=80,
    )

    assert metrics['first_changed_projection_index'] == 0
    assert metrics['changed_model_visible'] == [True, False]
    assert metrics['cache_disruption_tokens'] > 0


def test_new_oversized_result_spills_before_first_exposure(tmp_path) -> None:
    state: dict[str, object] = {}
    compact = make_history_compactor(
        max_input_tokens=100_000,
        keep_recent=2,
        workspace=str(tmp_path),
    )
    history: list[dict[str, object]] = []
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 1024):
        compact(history, runtime_state=state)
        history.append({
            'role': 'tool',
            'name': 'read_user_attachment',
            'tool_call_id': 'new',
            'content': 'X' * 20_000,
        })
        projected = _projected(compact(history, runtime_state=state))

    assert state['entries'][0]['kind'] == 'spilled'
    assert state['entries'][0]['model_visible'] is True
    assert 'offloaded to workspace' in projected[0]['content']
    assert len(list((tmp_path / 'tool_spills').glob('*.txt'))) == 1


def test_first_exposure_spill_write_failure_keeps_original_projection(tmp_path) -> None:
    state = {}
    history = [{'role': 'tool', 'name': 'read_user_attachment', 'content': 'X' * 20_000}]
    original = copy.deepcopy(history)
    (tmp_path / 'tool_spills').write_text('blocked directory', encoding='utf-8')
    compact = make_history_compactor(max_input_tokens=100_000, workspace=str(tmp_path))
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 1024):
        compact([], runtime_state=state)
        with pytest.raises(OSError):
            compact(history, runtime_state=state)

    assert history == original
    assert state['entries'][0]['message'] == original[0]
    assert state['entries'][0]['kind'] == 'full'
    assert state['entries'][0]['model_visible'] is False
    assert (tmp_path / 'tool_spills').read_text(encoding='utf-8') == 'blocked directory'


def test_profile_first_read_preserves_paper_but_default_and_huge_results_stay_bounded():
    body = 'A complete derivation with its intermediate dependencies. ' * 550
    message = {'role': 'tool', 'name': 'url_fetch', 'tool_call_id': 'paper',
               'content': json.dumps({'url': 'https://example.test/paper', 'content': body})}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 16384):
        default = make_history_compactor(max_input_tokens=100_000)
        profile = make_history_compactor(max_input_tokens=100_000, first_exposure_tool_bytes=65536)
        for compact, retained in [(default, False), (profile, True)]:
            state = {}
            compact([], runtime_state=state)
            out = _projected(compact([message], runtime_state=state))
            assert (out[0]['content'] == message['content']) is retained
        huge = {**message, 'content': json.dumps({'content': body * 4})}
        state = {}
        profile([], runtime_state=state)
        out = _projected(profile([huge], runtime_state=state))
        assert len(out[0]['content']) < len(huge['content']) / 2


def test_profile_first_read_does_not_disable_later_context_pressure():
    body = 'source reasoning evidence ' * 1400
    message = {'role': 'tool', 'name': 'url_fetch', 'tool_call_id': 'paper',
               'content': json.dumps({'content': body})}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 16384):
        compact = make_history_compactor(max_input_tokens=100_000, first_exposure_tool_bytes=65536)
        state = {}
        compact([], runtime_state=state)
        first = _projected(compact([message], runtime_state=state))
        assert first[0]['content'] == message['content']
        # The next model request has substantially less available history budget.
        pressured = _projected(compact([message], runtime_state=state,
                                      reserved_runtime_context_tokens=65_000))
        assert len(pressured[0]['content']) < len(message['content']) / 2


def test_profile_first_read_relaxation_yields_to_actual_context_capacity():
    message = {'role': 'tool', 'name': 'url_fetch', 'tool_call_id': 'paper',
               'content': json.dumps({'content': 'source reasoning evidence ' * 1400})}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 16384):
        compact = make_history_compactor(max_input_tokens=100_000, first_exposure_tool_bytes=65536)
        state = {}
        compact([], runtime_state=state)
        first = _projected(compact([message], runtime_state=state,
                                  reserved_runtime_context_tokens=65_000))
        assert len(first[0]['content']) < len(message['content']) / 2


def test_image_message_survives_summary_without_spill_plans(tmp_path, monkeypatch) -> None:
    from lazyllm import globals as lazy_globals

    lazy_globals['agentic_config'] = lazy_globals.get('agentic_config') or {}
    monkeypatch.setitem(lazy_globals, 'agentic_config', {})
    history = [
        {'role': 'user', 'content': 'Keep the original task.'},
        {'role': 'assistant', 'content': 'old context\n' * 2500},
        {'role': 'user', 'content': 'recent request'},
    ]
    image = {'role': 'user', 'content': [
        {'type': 'text', 'text': 'current image'},
        {'type': 'image_url', 'image_url': {'url': 'https://images.example/fixture.png'}},
    ]}
    original = copy.deepcopy(history)
    original_current = copy.deepcopy([image])
    state = {}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_reserved_output_tokens', 0), \
            config.temp('context_compression_trigger_ratio', 0.5), \
            config.temp('context_compression_target_ratio', 0.4):
        compact = make_history_compactor(max_input_tokens=8000, summarizer=lambda _s, _u: VALID_SUMMARY,
                                         workspace=str(tmp_path))
        prior, current = compact(history, current_round_messages=[image], runtime_state=state)

    assert any(entry['kind'] == 'summary' for entry in state['entries'])
    assert current == original_current
    assert [image] == original_current
    assert history == original
    assert any('## Current task' in str(message['content']) for message in prior)
    assert not (tmp_path / 'tool_spills').exists()


def test_image_message_does_not_prevent_real_tool_spill(tmp_path) -> None:
    image = {'role': 'user', 'content': [
        {'type': 'image_url', 'image_url': {'url': 'https://images.example/fixture.png'}},
    ]}
    content = 'tool evidence\n' * 3000
    history = [image, {'role': 'assistant', 'tool_calls': [
        {'id': 'read', 'type': 'function', 'function': {'name': 'read_user_attachment', 'arguments': '{}'}},
    ]}, {'role': 'tool', 'name': 'read_user_attachment', 'tool_call_id': 'read', 'content': content}]
    original = copy.deepcopy(history)
    state = {}
    compact = make_history_compactor(max_input_tokens=100_000, workspace=str(tmp_path))
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 1024):
        compact([], runtime_state=state)
        projected = _projected(compact(history, runtime_state=state))

    assert projected[0] == image
    assert history == original
    assert 'offloaded to workspace' in projected[-1]['content']
    files = list((tmp_path / 'tool_spills').glob('*.txt'))
    assert len(files) == 1
    assert files[0].read_text(encoding='utf-8') == content


def test_cache_unjustified_old_prune_is_rolled_back_when_summary_fails() -> None:
    old_tool = 'old output\n' * 800
    history = [
        {'role': 'tool', 'name': 'run_script', 'content': old_tool},
        {'role': 'user', 'content': 'cached suffix\n' * 12_000},
        {'role': 'user', 'content': 'recent'},
    ]
    state: dict[str, object] = {}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_trigger_ratio', 0.20), \
            config.temp('context_compression_target_ratio', 0.10), \
            config.temp('context_prune_cache_amortization_calls', 1), \
            config.temp('context_prune_cached_token_cost_ratio', 1.0):
        compact = make_history_compactor(
            max_input_tokens=100_000,
            keep_recent=0,
            summarizer=lambda _system, _user: 'invalid summary',
        )
        projected = _projected(compact(history, runtime_state=state, remaining_rounds=1))

    assert projected[0]['content'] == old_tool
    assert state['entries'][0]['kind'] == 'full'


def test_rejected_spill_candidate_creates_no_file(tmp_path) -> None:
    huge = 'X' * 20_000
    history = [
        {'role': 'tool', 'name': 'read_user_attachment', 'content': huge},
        {'role': 'user', 'content': 'cached suffix\n' * 12_000},
    ]
    state: dict[str, object] = {}
    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', False), \
            config.temp('context_compression_spill_bytes', 1024), \
            config.temp('context_compression_trigger_ratio', 0.20), \
            config.temp('context_compression_target_ratio', 0.05), \
            config.temp('context_prune_cache_amortization_calls', 1), \
            config.temp('context_prune_cached_token_cost_ratio', 1.0):
        compact = make_history_compactor(
            max_input_tokens=100_000,
            keep_recent=0,
            workspace=str(tmp_path),
        )
        projected = _projected(compact(history, runtime_state=state, remaining_rounds=1))

    assert projected[0]['content'] == huge
    assert not (tmp_path / 'tool_spills').exists()


def test_summary_is_stable_until_context_reaches_trigger_again() -> None:
    history = [
        {'role': 'user', 'content': 'old request\n' * 500},
        {'role': 'assistant', 'content': 'old response\n' * 500},
        {'role': 'user', 'content': 'recent request'},
    ]
    state: dict[str, object] = {}
    calls: list[str] = []

    def summarize(_system: str, user: str) -> str:
        calls.append(user)
        return VALID_SUMMARY

    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_trigger_ratio', 0.20), \
            config.temp('context_compression_target_ratio', 0.10), \
            config.temp('context_summary_keep_recent_ratio', 0.05):
        compact = make_history_compactor(
            max_input_tokens=4_000,
            keep_recent=0,
            summarizer=summarize,
        )
        first = _projected(compact(history, runtime_state=state))
        summary_bytes = json.dumps(state['entries'][0], ensure_ascii=False, sort_keys=True)
        second = _projected(compact(history, runtime_state=state))

    assert len(calls) == 1
    assert first == second
    assert json.dumps(state['entries'][0], ensure_ascii=False, sort_keys=True) == summary_bytes
    assert state['entries'][0]['kind'] == 'full'
    assert state['entries'][0]['message']['content'] == history[0]['content']
    assert state['entries'][1]['kind'] == 'summary'
    assert '_lazymind_meta' not in first[1]


def test_context_safety_overrides_summary_hysteresis(monkeypatch) -> None:
    from lazyllm import globals as lazy_globals
    from lazymind.chat.engine.agent_runtime.projection_state import projection_tokens

    monkeypatch.setitem(lazy_globals, 'agentic_config', {})
    history = [
        {'role': 'user', 'content': 'old request ' * 1300},
        {'role': 'assistant', 'content': 'old response ' * 1300},
        {'role': 'user', 'content': 'current request'},
    ]
    state: dict[str, object] = {}
    reconcile_projection(history, state)
    # A previous accepted compression has rearmed above the hard input budget.
    state['next_pressure_tokens'] = projection_tokens(state['entries']) + 4000
    history.append({'role': 'assistant', 'content': 'current details ' * 850})
    reconcile_projection(history, state)
    before = projection_tokens(state['entries'])
    assert 10_000 < before < state['next_pressure_tokens']
    calls = []

    def summarize(_system: str, user: str) -> str:
        calls.append(user)
        return VALID_SUMMARY

    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_reserved_output_tokens', 0), \
            config.temp('context_compression_trigger_ratio', 0.90), \
            config.temp('context_compression_target_ratio', 0.50), \
            config.temp('context_summary_keep_recent_ratio', 0.05):
        compact = make_history_compactor(
            max_input_tokens=10_000, keep_recent=0, summarizer=summarize,
        )
        compact(history, runtime_state=state)

    assert len(calls) == 1
    assert projection_tokens(state['entries']) < 10_000
    assert state['entries'][0]['message'] == history[0]
    assert state['entries'][0]['kind'] == 'full'
    assert state['entries'][1]['kind'] == 'summary'


def test_split_projection_keeps_spanning_summary_in_prior() -> None:
    entries = [
        {'source_start': 0, 'source_end': 4, 'message': {'role': 'user', 'content': 'summary'}},
        {'source_start': 4, 'source_end': 5, 'message': {'role': 'tool', 'content': 'now', 'tool_call_id': 'c1'}},
    ]
    prior, current = split_projection(entries, 3)
    assert prior == [{'role': 'user', 'content': 'summary'}]
    assert current == [{'role': 'tool', 'content': 'now', 'tool_call_id': 'c1'}]


def test_accepted_prune_below_trigger_does_not_summarize_above_target() -> None:
    history = [
        {'role': 'tool', 'name': 'calculator', 'content': 'X' * 8_000},
        {'role': 'user', 'content': 'fixed recent context ' * 800},
    ]
    calls = {'summary': 0}

    def summarize(_system: str, _user: str) -> str:
        calls['summary'] += 1
        return VALID_SUMMARY

    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_reserved_output_tokens', 0), \
            config.temp('context_compression_trigger_ratio', 0.50), \
            config.temp('context_compression_target_ratio', 0.30):
        compact = make_history_compactor(
            max_input_tokens=10_000,
            keep_recent=0,
            summarizer=summarize,
        )
        projected = _projected(compact(history, runtime_state={}))

    assert '[Earlier tool result compacted]' in projected[0]['content']
    assert calls['summary'] == 0


def test_rolling_summary_uses_prior_summary_plus_new_delta() -> None:
    history = [
        {'role': 'user', 'content': 'ORIGINAL_RAW_PREFIX\n' * 500},
        {'role': 'assistant', 'content': 'old response\n' * 500},
        {'role': 'user', 'content': 'first recent request'},
    ]
    state: dict[str, object] = {}
    prompts: list[str] = []

    def summarize(_system: str, user: str) -> str:
        prompts.append(user)
        return VALID_SUMMARY

    with config.temp('context_compression_enabled', True), \
            config.temp('context_summary_compression_enabled', True), \
            config.temp('context_compression_trigger_ratio', 0.20), \
            config.temp('context_compression_target_ratio', 0.10), \
            config.temp('context_summary_keep_recent_ratio', 0.05):
        compact = make_history_compactor(
            max_input_tokens=4_000,
            keep_recent=0,
            summarizer=summarize,
        )
        compact(history, runtime_state=state)
        history.extend([
            {'role': 'assistant', 'content': 'NEW_COVERABLE_DELTA\n' * 800},
            {'role': 'user', 'content': 'latest protected request'},
        ])
        compact(history, runtime_state=state)

    assert len(prompts) == 2
    assert 'NEW_COVERABLE_DELTA' in prompts[1]
    assert 'ORIGINAL_RAW_PREFIX' not in prompts[1]
    summary = next(entry for entry in state['entries'] if entry['kind'] == 'summary')
    assert state['entries'][0]['kind'] == 'full'
    assert summary['source_end'] > 2
