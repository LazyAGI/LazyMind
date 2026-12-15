from unittest.mock import Mock

from bs4 import BeautifulSoup
import pytest
from lazyllm.tools.agent import ToolExecutionError

from lazymind.chat.engine.subagent import ppt_html_edit


def test_recolor_reads_last_published_copy_and_patches_one_stable_index(monkeypatch):
    # The selected visual page 2 is stable index 9 after a prior page move.
    original = ('<!DOCTYPE html>\n<html><head><title>测试结果</title></head>\n'
                '<body><h1 data-el="title" style="font-size: 24px">测试结果</h1>'
                '<p>三项中两项通过，一项待复测。</p><aside hidden>测试结果</aside></body></html>\n')
    ctx = Mock(agent_type='ppt_html_color_edit', params={'session_id': 'session'})
    ctx.local_artifacts.return_value = []
    monkeypatch.setattr(ppt_html_edit, 'require_context', lambda: ctx)
    client = Mock()
    monkeypatch.setattr(ppt_html_edit, '_workflow_client', lambda: client)
    client.list_artifacts.return_value.result = {'artifacts': [
        {'artifact_id': f'page-{index}', 'slot': 'preview_html', 'list_index': index,
         'sort_order': page, 'order_version': 1, 'validity': 'effective', 'revision': 3}
        for page, index in enumerate((6, 9, 2), 1)
    ]}
    client.read_artifact.return_value.result = {'artifact_id': 'page-9', 'list_index': 9,
                                                'revision': 3, 'draft_version': 2,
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
        'session', 9, 3, original.replace('font-size: 24px', 'font-size: 24px; color: #007C78 !important'),
        draft_version=2,
    )
    assert all(call.args == ('page-9',) for call in client.read_artifact.call_args_list)
    assert result['revision'] == 4
    ctx.record_local_artifact.assert_called_once()


def test_html_edits_keep_prior_changes_and_reference_branding(monkeypatch):
    markup = ('<html><head><title>年度总结</title></head><body>'
              '<div id="bg" style="background-image: url(brand-bg.png)"></div>'
              '<header><p>Company brand</p></header><img data-el="logo" src="brand-logo.png">'
              '<h1 data-el="title">年度<span>总结</span></h1>'
              '<img data-el="hero" src="old.png" srcset="old@2x.png 2x" width="200">'
              '<p data-el="body">Long <span>text</span></p><footer>Company</footer>'
              '<aside hidden data-el="speaker-notes">Old notes</aside></body></html>')
    copied = ppt_html_edit._replace_text(markup, 'Long text', 'Short text')
    copied = ppt_html_edit._replace_text(copied, '年度总结', '季度回顾')
    edited = ppt_html_edit._recolor(copied, '季度回顾', '#007C78')
    assert '<title>季度回顾</title>' in edited
    assert '<span style="color: #007C78 !important">回顾</span>' in edited
    body = BeautifulSoup(edited, 'html.parser').select_one('[data-el="body"]')
    assert body.get_text() == 'Short text'
    assert body.span is not None

    monkeypatch.setattr(ppt_html_edit, '_read_ppt_image', lambda _: ('image/png', b'image'))
    edited = ppt_html_edit._replace_image(edited, 'new.png', 2)
    assert '<img data-el="hero" src="data:image/png;base64,aW1hZ2U=" width="200">' in edited
    assert '<img data-el="logo" src="brand-logo.png">' in edited

    new = ppt_html_edit._new_page(edited, 'Added', 'New body')
    assert '<h1 data-el="title">Added</h1>' in new
    assert '<p data-el="body">New body</p>' in new
    assert 'brand-bg.png' in new
    assert 'brand-logo.png' in new
    assert '<header><p>Company brand</p></header>' in new
    assert '<footer>Company</footer>' in new
    assert 'Old notes' not in new
