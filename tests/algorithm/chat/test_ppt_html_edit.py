from types import SimpleNamespace
from unittest.mock import Mock

import pytest
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.subagent import ppt_html_edit
from lazymind.workflow_sdk import WorkflowClient


def test_recolor_reads_last_published_copy_and_patches_one_stable_index(monkeypatch):
    # The selected visual page 2 is stable index 9 after a prior page move.
    original = ('<!DOCTYPE html>\n<html><head><title>测试结果</title></head>\n'
                '<body><h1 data-el="title" style="font-size: 24px">测试结果</h1>'
                '<p>三项中两项通过，一项待复测。</p><aside hidden>测试结果</aside></body></html>\n')
    ctx = Mock(agent_type='ppt_html_color_edit', params={'_ppt_html_edit_session_id': 'session'})
    ctx.local_artifacts.return_value = []
    monkeypatch.setattr(ppt_html_edit, 'require_context', lambda: ctx)
    client = Mock()
    monkeypatch.setattr(ppt_html_edit, '_workflow_client', lambda: client)
    client.list_artifacts.return_value.result = {'artifacts': [
        {'artifact_id': f'page-{index}', 'slot': 'preview_html', 'list_index': index,
         'sort_order': page, 'validity': 'effective', 'revision': 3}
        for page, index in enumerate((6, 9, 2), 1)
    ]}
    client.read_artifact.return_value.result = {'revision': 3, 'draft_version': 2,
                                               'value': {'text': original}}
    client.patch_ppt_page.return_value.result = {'revision': 4}
    inspected = ppt_html_edit.inspect_current_ppt_html(2)
    assert '测试结果' in inspected['visible_text']
    assert '三项中两项通过，一项待复测。' in inspected['visible_text']
    token = inspected['source_token']

    client.read_artifact.return_value.result['draft_version'] = 3
    with pytest.raises(ToolExecutionError, match='changed after inspection'):
        ppt_html_edit.publish_ppt_html_color(2, '测试结果', '#007C78', token)
    client.patch_ppt_page.assert_not_called()
    client.read_artifact.return_value.result['draft_version'] = 2

    result = ppt_html_edit.publish_ppt_html_color(2, '测试结果', '#007c78', token)
    client.patch_ppt_page.assert_called_once_with(
        'session', 9, 3, original.replace('font-size: 24px', 'font-size: 24px; color: #007C78 !important;'),
        draft_version=2,
    )
    assert all(call.args == ('page-9',) for call in client.read_artifact.call_args_list)
    assert result['revision'] == 4
    ctx.record_local_artifact.assert_called_once()


def test_ambiguous_text_does_not_choose_an_element():
    with pytest.raises(ToolExecutionError, match='exactly one'):
        ppt_html_edit._recolor('<h1>Results</h1><p>Results</p>', 'Results', '#007C78')


def test_ppt_page_patch_carries_revision_and_draft():
    transport = Mock()
    transport.patch.return_value = SimpleNamespace(status_code=200, json=lambda: {'code': 0, 'data': {'revision': 4}})
    client = WorkflowClient('http://localhost/api/core', 'owner', transport=transport)
    result = client.patch_ppt_page('session', 9, 3, '<div>updated</div>', draft_version=2)
    assert result.result == {'revision': 4}
    assert transport.patch.call_args.args[0].endswith('/workflow-sessions/session/slots/preview_html/items/idx/9')
    assert transport.patch.call_args.kwargs['json'] == {
        'ppt_page_edit': {'slide': {'revision': 3, 'draft_version': 2, 'text': '<div>updated</div>'}},
    }
