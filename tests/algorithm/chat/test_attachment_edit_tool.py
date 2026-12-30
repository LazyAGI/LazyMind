from __future__ import annotations

import os
from pathlib import Path
from types import SimpleNamespace

import pytest
from lazyllm.tools.agent import ToolExecutionError
import lazymind.chat.engine.subagent.tools as attachment_tools
from lazymind.chat.engine.tools.file_resources import attachment_edit
from lazymind.chat.service import chat_service


def _attachment(monkeypatch, tmp_path, filename, content):
    source = tmp_path / filename
    source.write_bytes(content)
    monkeypatch.setattr(
        attachment_tools,
        '_resolve_attachment',
        lambda name, turn=None: (str(source), None),
    )
    monkeypatch.setattr(attachment_edit.lazyllm, 'globals', {
        'agentic_config': {
            'user_id': 'user-1',
            'conversation_id': 'conversation-1',
            'session_id': 'conversation-1_turn-1',
        },
    })
    monkeypatch.setattr(
        attachment_edit,
        'chat_agent_workspace',
        lambda user_id, conversation_id: str(tmp_path / 'workspace'),
    )
    return source


def test_attachment_tools_register_string_replace_only_when_files_exist():
    assert chat_service._build_user_attachment_tools(False) == []
    names = {tool.__name__ for tool in chat_service._build_user_attachment_tools(True)}
    assert names == {
        'find_user_attachment', 'read_user_attachment', 'string_replace', 'pptx_analyzer', 'edit_presentation',
    }


def test_attachment_registration_obeys_each_disabled_tool():
    names = {'find_user_attachment', 'read_user_attachment', 'string_replace', 'pptx_analyzer', 'edit_presentation'}
    for enabled in names:
        tools = chat_service._build_user_attachment_tools(True, names - {enabled})
        assert [tool.__name__ for tool in tools] == [enabled]
    assert chat_service._build_user_attachment_tools(True, names) == []


def test_string_replace_publishes_edited_copy_and_preserves_upload(monkeypatch, tmp_path):
    source = _attachment(
        monkeypatch, tmp_path, 'deepseek2.txt', b'before\ntarget value\nafter\n',
    )
    published = {}

    def fake_save(filename, path, caption=None, artifact_id=None, replace_existing=False):
        published.update(filename=filename, content=Path(path).read_bytes(), caption=caption)
        return {
            'artifact_id': artifact_id,
            'filename': filename,
            'message': f"Saved downloadable artifact '{filename}'.",
        }

    monkeypatch.setattr(attachment_edit, 'save_chat_file', fake_save)

    preview = attachment_tools.string_replace(
        'deepseek2.txt',
        'target value',
        'updated value',
    )
    result = attachment_tools.string_replace(
        'deepseek2.txt', action='apply', preview_id=preview['preview_id'],
    )

    assert preview['status'] == 'preview'
    assert preview['requires_apply'] is True
    assert 'target value' in preview['diff']
    assert result['status'] == 'ok'
    assert result['replacements'] == 1
    assert result['artifact_id']
    assert result['original_unchanged'] is True
    assert published['filename'] == 'deepseek2.txt'
    assert published['content'] == b'before\nupdated value\nafter\n'
    assert source.read_text(encoding='utf-8') == 'before\ntarget value\nafter\n'


def test_string_replace_does_not_publish_when_match_count_is_ambiguous(monkeypatch, tmp_path):
    source = _attachment(monkeypatch, tmp_path, 'duplicate.txt', b'same\nsame\n')
    monkeypatch.setattr(
        attachment_edit,
        'save_chat_file',
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError('must not publish')),
    )

    with pytest.raises(ToolExecutionError, match='found at least 2'):
        attachment_tools.string_replace('duplicate.txt', 'same', 'changed')

    assert source.read_text(encoding='utf-8') == 'same\nsame\n'


def test_repeated_string_replace_composes_one_draft_and_one_artifact(monkeypatch, tmp_path):
    source = _attachment(
        monkeypatch, tmp_path, 'paper.txt', b'first line\nsecond line\n',
    )
    published = []

    def fake_save(filename, path, caption=None, artifact_id=None, replace_existing=False):
        published.append((artifact_id, Path(path).read_bytes(), replace_existing))
        return {'artifact_id': artifact_id, 'filename': filename, 'message': 'saved'}

    monkeypatch.setattr(attachment_edit, 'save_chat_file', fake_save)

    first_preview = attachment_tools.string_replace('paper.txt', 'first', '第一')
    first = attachment_tools.string_replace(
        'paper.txt', action='apply', preview_id=first_preview['preview_id'],
    )
    attachment_edit.lazyllm.globals['agentic_config']['session_id'] = 'conversation-1_turn-4'
    second_preview = attachment_tools.string_replace('paper.txt', 'second', '第二')
    second = attachment_tools.string_replace(
        'paper.txt', action='apply', preview_id=second_preview['preview_id'],
    )

    assert first['continues_previous_edit'] is False
    assert second['continues_previous_edit'] is True
    assert len(published) == 2
    assert published[0][0] == published[1][0]
    assert all(item[2] is True for item in published)
    assert published[-1][1] == '第一 line\n第二 line\n'.encode()
    assert source.read_text(encoding='utf-8') == 'first line\nsecond line\n'

    undone = attachment_tools.string_replace('paper.txt', action='undo')
    assert undone['action'] == 'undo'
    assert undone['revision'] == 1
    assert published[-1][1] == '第一 line\nsecond line\n'.encode()


def test_literal_multiline_preview_matches_crlf_and_returns_locations(monkeypatch, tmp_path):
    _attachment(
        monkeypatch,
        tmp_path,
        'crlf.txt',
        b'header\r\nfirst line\r\nsecond line\r\ntail\r\n',
    )

    preview = attachment_tools.string_replace(
        'crlf.txt', 'first line\nsecond line', '合并行', action='preview',
    )

    assert preview['status'] == 'preview'
    assert preview['replacements'] == 1
    assert preview['matches'] == [{
        'index': 1,
        'start_line': 2,
        'end_line': 3,
        'matched_text': 'first line\r\nsecond line',
        'matched_text_truncated': False,
    }]
    assert '-first line\r\n' in preview['diff']
    assert '+\u5408\u5e76\u884c\r\n' in preview['diff']


def test_regex_preview_is_bounded_by_expected_count(monkeypatch, tmp_path):
    _attachment(
        monkeypatch,
        tmp_path,
        'regex.txt',
        b'BEGIN\nalpha\nEND\nBEGIN\nbeta\nEND\n',
    )

    with pytest.raises(ToolExecutionError, match='found at least 2'):
        attachment_tools.string_replace(
            'regex.txt', r'BEGIN.*?END', 'block', mode='regex', regex_flags='MULTILINE,DOTALL',
        )
    safe = attachment_tools.string_replace(
        'regex.txt', r'BEGIN\nalpha\nEND', 'block', mode='regex', expected_replacements=1,
    )

    assert safe['status'] == 'preview'
    assert safe['matches'][0]['start_line'] == 1


def test_apply_rejects_stale_preview(monkeypatch, tmp_path):
    _attachment(monkeypatch, tmp_path, 'stale.txt', b'alpha beta')
    monkeypatch.setattr(
        attachment_edit,
        'save_chat_file',
        lambda filename, path, **kwargs: {
            'artifact_id': kwargs['artifact_id'],
            'filename': filename,
            'message': 'saved',
        },
    )

    stale = attachment_tools.string_replace('stale.txt', 'alpha', 'A')
    current = attachment_tools.string_replace('stale.txt', 'beta', 'B')
    attachment_tools.string_replace(
        'stale.txt', action='apply', preview_id=current['preview_id'],
    )
    with pytest.raises(ToolExecutionError, match='stale'):
        attachment_tools.string_replace(
            'stale.txt', action='apply', preview_id=stale['preview_id'],
        )


@pytest.mark.parametrize('long_windows_path, existing_draft', [(False, False), (True, False), (True, True)])
def test_pptx_template_application_runs_in_main_chat_and_preserves_uploads(
    monkeypatch, tmp_path, long_windows_path, existing_draft, workspace_runtime,
):
    import builtins
    from pptx import Presentation
    from lazymind.chat.engine.tools import chat_artifact, conversation_workspace

    name = ('source-' + 'x' * 50 if long_windows_path else 'source') + '.pptx'
    source = tmp_path / name
    template = tmp_path / 'template.pptx'
    source_prs = Presentation()
    slide = source_prs.slides.add_slide(source_prs.slide_layouts[1])
    slide.shapes.title.text = 'Source title'
    slide.placeholders[1].text = 'Source content'
    source_prs.save(source)
    template_prs = Presentation()
    template_prs.slides.add_slide(template_prs.slide_layouts[1]).shapes.title.text = 'Template sample'
    template_prs.save(template)
    original_source, original_template = source.read_bytes(), template.read_bytes()

    monkeypatch.setattr(
        attachment_tools, '_resolve_attachment',
        lambda filename, turn=None: (str({name: source, 'template.pptx': template}[filename]), None),
    )
    destination = tmp_path / 'PPT制作'
    runtime, core, config = workspace_runtime(destination, extra_tools=[chat_artifact.save_presentation_copy])
    workspace = tmp_path / 'workspace'
    if long_windows_path:
        # Exercise the reported 249-character root and a pre-existing draft
        # at 248 characters, within the legacy Windows directory creation limit.
        workspace = Path(str(workspace).ljust(166 if existing_draft else 167, 'w'))
        monkeypatch.setattr(conversation_workspace, 'os', SimpleNamespace(name='nt', path=os.path))
        from lazymind.chat.engine.tools.file_resources import pptx_template_apply
        apply_template = pptx_template_apply.apply_pptx_template

        def apply_with_windows_limit(source, template, output):
            assert len(str(output).encode('utf-16-le')) < 260 * 2
            return apply_template(source, template, output)

        monkeypatch.setattr(pptx_template_apply, 'apply_pptx_template', apply_with_windows_limit)
    monkeypatch.setattr(attachment_edit, 'chat_agent_workspace', lambda *_: str(workspace))
    monkeypatch.setattr(conversation_workspace, 'chat_agent_workspace', lambda *_: str(workspace))
    publish_dir = tmp_path / 'published'
    if long_windows_path:
        publish_dir = Path(str(publish_dir).ljust(246, 'w'))
        assert len(str(publish_dir).encode('utf-16-le')) == 246 * 2

        def open_with_windows_limit(path, mode):
            assert not conversation_workspace.windows_path_too_long(path), path
            return builtins.open(path, mode)

        monkeypatch.setattr(chat_artifact, 'open', open_with_windows_limit, raising=False)
    monkeypatch.setattr(chat_artifact, '_published_file_directory', lambda *_: str(publish_dir))
    expected_title = 'Source title'
    if existing_draft:
        import hashlib
        identity = '\n'.join((config['user_id'], config['conversation_id'], str(source.resolve())))
        legacy_dir = workspace / 'attachment-edits' / hashlib.sha256(identity.encode('utf-8')).hexdigest()
        legacy_dir.mkdir(parents=True)
        expected_title = 'Previously edited title'
        slide.shapes.title.text = expected_title
        source_prs.save(legacy_dir / 'file.pptx')
    published = {}
    monkeypatch.setattr(chat_artifact, '_write_agent_data', lambda _tag, **event: published.update(event))
    result = attachment_tools.edit_presentation(
        name, 'apply_template', template_filename='template.pptx',
    )

    assert result['status'] == 'ok'
    assert result['action'] == 'apply_template'
    assert result['slide_count'] == 1
    assert published['filename'] == name
    assert result['file_markdown'] == f"[{name}](file_id:{published['artifact_id']})"
    applied = Path(published['value']['path'])
    assert applied.parent == publish_dir
    assert applied.name == ('file.pptx' if long_windows_path else name)
    assert list(publish_dir.iterdir()) == [applied]
    assert published['value']['size'] == applied.stat().st_size
    assert source.read_bytes() == original_source
    assert template.read_bytes() == original_template
    assert Presentation(applied).slides[0].shapes.title.text == expected_title

    arguments = {'artifact_id': result['artifact_id'], 'file_path': '成品.pptx'}
    call = {'id': 'save', 'function': {'name': 'save_presentation_copy', 'arguments': arguments}}
    target = destination / '成品.pptx'
    core.on_poll = lambda op: op.update(status='rejected', decision='denied')
    assert not runtime.execute_with_records(call).results[0]['ok']
    assert not target.exists()
    core.on_poll = None
    saved = runtime.execute_with_records(call).results[0]
    assert saved['ok'] and Path(saved['value']['file_path']) == target.resolve()
    assert target.read_bytes() == applied.read_bytes()
    target.write_bytes(b'existing')
    assert not runtime.execute_with_records(call).results[0]['ok']
    assert target.read_bytes() == b'existing'
