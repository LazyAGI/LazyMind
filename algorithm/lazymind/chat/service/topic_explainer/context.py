"""Project obsolete authoring payloads without changing the execution transcript.

The current /work file remains authoritative. An omitted applied edit is not a
historical snapshot; source observations and failed calls are never projected.
"""
from copy import deepcopy
import json

from lazyllm.tools.agent import TOOL_OBSERVATION_KEY, ToolExecutionError, describe_tool_turns
from lazymind.chat.engine.tools.file_resources.text_window import read_lines_window

from .reading import WORK_SOURCE_WINDOW_BYTES


def _arguments(call):
    value = call.get('function', {}).get('arguments')
    if isinstance(value, str):
        try:
            value = json.loads(value)
        except (TypeError, ValueError):
            return None
    return value if isinstance(value, dict) else None


def make_explainer_history_compactor(*, base_compactor=None, keep_recent=1, work_lines=None):
    """Wrap an optional budget compactor with deterministic authoring projection.

    Budget/runtime keyword arguments are forwarded unchanged. Callers supplying
    a base retain its existing overflow policy; this projection adds no summary.
    """
    def compact(history, keep_full_turns=None, **kwargs):
        current = list(kwargs.get('current_round_messages') or [])
        original = list(history) + current
        projected = list(original)
        turns = describe_tool_turns(list(history), current)
        keep = max(0, keep_recent if keep_full_turns is None else int(keep_full_turns))
        completed = [turn for turn in turns if not turn.current]
        protected = {turn.start for turn in completed[-keep:]} if keep else set()
        records = []
        current_lines = {}

        def source_window_unchanged(result_index, args):
            if work_lines is None or args.get('view', 'source') != 'source':
                return False
            value = original[result_index][TOOL_OBSERVATION_KEY]['value']
            offset, limit = value.get('offset'), value.get('limit')
            if not value.get('revision') or type(offset) is not int or type(limit) is not int:
                return False
            path = args['path']
            if path not in current_lines:
                try:
                    current_lines[path] = work_lines(path)
                except ToolExecutionError:
                    current_lines[path] = None
            lines = current_lines[path]
            if lines is None:
                return False
            live = read_lines_window(lines, offset=offset, limit=limit, byte_budget=WORK_SOURCE_WINDOW_BYTES)
            # Compare the numbered text including its footer. Keep the original
            # observation and its historical revision; never upgrade a stale edit token.
            return live['text'] == value.get('text')

        for turn in turns:
            calls = original[turn.start].get('tool_calls', [])
            results = {original[i].get('tool_call_id'): i for i in turn.result_indexes}
            for call_index, call in enumerate(calls):
                args = _arguments(call)
                result_index = results.get(call.get('id'))
                if args is None or result_index is None:
                    continue
                observation = original[result_index].get(TOOL_OBSERVATION_KEY, {})
                if not isinstance(observation, dict) or observation.get('ok') is not True:
                    continue
                path = args.get('path')
                if not isinstance(path, str) or not path.startswith('/work/') or '..' in path.split('/'):
                    continue
                value = observation.get('value')
                if not isinstance(value, dict) or value.get('path') != path:
                    continue
                name = call.get('function', {}).get('name')
                if name not in {'write', 'edit', 'read'}:
                    continue
                records.append((turn, call_index, result_index, name, args))

        for position, (turn, call_index, result_index, name, args) in enumerate(records):
            if turn.current or turn.start in protected:
                continue
            path = args['path']
            notice = (
                f'[Already applied payload omitted; read(path={path!r}) '
                'for current file, not this historical version.]'
            )
            if name in {'write', 'edit'}:
                fields = ('content',) if name == 'write' else ('old_text', 'new_text')
                replacement = deepcopy(args)
                for field in fields:
                    if isinstance(args.get(field), str) and len(args[field]) > len(notice):
                        replacement[field] = notice
                if name == 'edit':
                    for batch in ('edits', 'line_edits'):
                        if not isinstance(replacement.get(batch), list):
                            continue
                        for edit in replacement[batch]:
                            if isinstance(edit, dict):
                                for field in ('old_text', 'new_text'):
                                    if isinstance(edit.get(field), str) and len(edit[field]) > len(notice):
                                        edit[field] = notice
                if replacement == args:
                    continue
                message = deepcopy(projected[turn.start])
                function = message['tool_calls'][call_index]['function']
                function['arguments'] = (json.dumps(replacement, ensure_ascii=False)
                                         if isinstance(function.get('arguments'), str) else replacement)
                projected[turn.start] = message
            else:
                later = [(later_name, later_args) for _, _, _, later_name, later_args in records[position + 1:]
                         if later_args['path'] == path]
                repeated = any(later_name == 'read'
                               and later_args.get('offset', 1) == args.get('offset', 1)
                               and later_args.get('limit', 150) == args.get('limit', 150)
                               and later_args.get('view', 'source') == args.get('view', 'source')
                               for later_name, later_args in later)
                mutated = any(later_name in {'write', 'edit'} for later_name, _ in later)
                obsolete = repeated or (mutated and not source_window_unchanged(result_index, args))
                if not obsolete:
                    continue
                notice = (f'[Obsolete work-file read omitted: {path}, offset={args.get("offset", 1)}. '
                          f'Use read(path={path!r}) for current content; historical window is not current state.]')
                if len(notice) < len(str(original[result_index].get('content', ''))):
                    message = deepcopy(original[result_index])
                    message['content'] = notice
                    # The budget compactor consumes structured observations before
                    # LazyLLM strips them. Do not let it restore the obsolete body.
                    value = message[TOOL_OBSERVATION_KEY]['value']
                    if isinstance(value.get('text'), str):
                        value['text'] = notice
                    projected[result_index] = message
        prior, current = projected[:len(history)], projected[len(history):]
        if base_compactor is None:
            return prior, current
        # The base owns persistent projection state keyed by raw source fingerprints.
        # Feed it the immutable transcript, then overlay authoring omissions only on
        # messages it retained verbatim. Moving keep windows must not reset its
        # committed summaries, spills, or pressure hysteresis.
        base_prior, base_current = base_compactor(
            history, keep_full_turns, **{**kwargs, 'current_round_messages': current})
        argument_changes, content_changes = {}, {}
        for before, after in zip(original, projected):
            if before is after:
                continue
            for old_call, new_call in zip(before.get('tool_calls', []), after.get('tool_calls', [])):
                old_args = old_call.get('function', {}).get('arguments')
                new_args = new_call.get('function', {}).get('arguments')
                if old_args != new_args:
                    argument_changes[old_call.get('id')] = (old_args, new_args)
            if before.get('content') != after.get('content'):
                content_changes[before.get('tool_call_id')] = (before.get('content'), after.get('content'))

        def overlay(messages):
            result = deepcopy(messages)
            for message in result:
                for call in message.get('tool_calls', []):
                    change = argument_changes.get(call.get('id'))
                    if change and call.get('function', {}).get('arguments') == change[0]:
                        call['function']['arguments'] = deepcopy(change[1])
                change = content_changes.get(message.get('tool_call_id'))
                if change and message.get('content') == change[0]:
                    message['content'] = change[1]
                    observation = message.get(TOOL_OBSERVATION_KEY)
                    if isinstance(observation, dict) and isinstance(observation.get('value'), dict):
                        if isinstance(observation['value'].get('text'), str):
                            observation['value']['text'] = change[1]
            return result

        return overlay(base_prior), overlay(base_current)

    return compact
