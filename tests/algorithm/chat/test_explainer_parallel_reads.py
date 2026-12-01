"""Exercise workspace tool scheduling through the real ToolManager."""
import threading

import pytest
from lazyllm.tools.agent import ToolManager
from lazymind.chat.service.knowledge_explainer.workspace import ExplainerWorkspace


@pytest.mark.parametrize('tool_name,method,args', [
    ('list', 'listing', {}), ('read', 'read', {}),
    ('grep', 'grep', {'pattern': 'example'}), ('view_image', 'view', {}),
])
def test_read_peers_overlap_and_write_is_an_ordered_barrier(tool_name, method, args):
    # Substitute only IO bodies: real registered workspace wrappers, metadata,
    # argument validation, and ToolManager scheduling run unchanged.
    workspace = object.__new__(ExplainerWorkspace)
    barrier = threading.Barrier(2, timeout=3)
    lock = threading.Lock()
    events = []

    def record(event):
        with lock:
            events.append(event)

    def observe(path, *unused):
        record(path + ':start')
        if path in {'/work/first', '/work/peer'}:
            barrier.wait()
        record(path + ':end')
        return path

    def write(path, content, append=False):
        record('write')
        return path

    setattr(workspace, method, observe)
    workspace.write = write
    selected = [tool for tool in workspace.tools() if tool.__name__ in {tool_name, 'write'}]
    manager = ToolManager(selected)
    calls = [
        {'function': {'name': tool_name, 'arguments': {'path': '/work/first', **args}}},
        {'function': {'name': tool_name, 'arguments': {'path': '/work/peer', **args}}},
        {'function': {'name': 'write', 'arguments': {'path': '/work/file', 'content': 'new'}}},
        {'function': {'name': tool_name, 'arguments': {'path': '/work/after', **args}}},
    ]
    results = manager(calls)
    assert all(result['ok'] for result in results), results
    assert [result['value'] for result in results] == [
        '/work/first', '/work/peer', '/work/file', '/work/after',
    ]
    assert events.index('/work/first:start') < events.index('/work/peer:end')
    assert events.index('/work/peer:start') < events.index('/work/first:end')
    assert events.index('/work/first:end') < events.index('write')
    assert events.index('/work/peer:end') < events.index('write')
    assert events.index('write') < events.index('/work/after:start')


def test_same_visual_cache_key_serializes_but_other_pages_share_segment():
    workspace = object.__new__(ExplainerWorkspace)
    manager = ToolManager([tool for tool in workspace.tools() if tool.__name__ == 'view_image'])
    def call(page, question='', path='/sources/attachments/attachment-1', offset=1):
        return {'function': {'name': 'view_image', 'arguments': {
            'path': path, 'page': page, 'question': question, 'offset': offset,
        }}}
    batch = manager.prepare_tool_calls([
        call(1, 'what?'), call(1, 'what?', offset=100), call(2, 'what?'), call(1, 'other?'),
    ])
    assert manager._build_execution_segments([item.access for item in batch]) == [[0], [1, 2, 3]]


def test_read_and_grep_share_normalized_source_cache_key():
    workspace = object.__new__(ExplainerWorkspace)
    manager = ToolManager([tool for tool in workspace.tools() if tool.__name__ in {'read', 'grep'}])
    def call(name, path):
        args = {'path': path}
        if name == 'grep':
            args['pattern'] = 'example'
        return {'function': {'name': name, 'arguments': args}}
    batch = manager.prepare_tool_calls([
        call('read', '/sources/attachments/attachment-1'),
        call('grep', 'sources/attachments/./attachment-1'),
        call('read', '/sources/attachments/attachment-2'),
    ])
    assert manager._build_execution_segments([item.access for item in batch]) == [[0], [1, 2]]


def test_distinct_preview_states_can_run_together_but_same_state_serializes():
    workspace = object.__new__(ExplainerWorkspace)
    manager = ToolManager([tool for tool in workspace.tools() if tool.__name__ == 'view_image'])
    def call(value):
        return {'function': {'name': 'view_image', 'arguments': {
            'path': '/work/chart.html', 'selector': '#plot',
            'controls': [{'selector': '#range', 'value': value}],
        }}}
    batch = manager.prepare_tool_calls([call(1), call(24), call(1)])
    assert manager._build_execution_segments([item.access for item in batch]) == [[0, 1], [2]]
