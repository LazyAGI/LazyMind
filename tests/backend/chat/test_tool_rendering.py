import json
import re
import sys
from pathlib import Path

import pytest


sys.path.insert(0, str(Path(__file__).resolve().parents[3] / 'algorithm'))

from lazymind.chat.service.component import tool_rendering  # noqa: E402
from lazymind.chat.service.component.tool_rendering import (  # noqa: E402
    _render_preview_template,
    _tool_call_frame_text,
    _tool_result_frame_text,
)
from lazymind.chat.engine.tools.system_query import list_data_sources  # noqa: E402


_SEARCH_PROVIDER_TOOL_NAMES = {
    'search_provider_search': 'ExampleSearch_search',
    'search_provider_get_content': 'ExampleSearch_get_content',
    'search_provider_get_contents': 'ExampleSearch_get_contents',
    'search_provider_meta_search': 'ExampleSearch_meta_search',
    'search_provider_meta_catalog': 'ExampleSearch_meta_catalog',
}

_REGEX_TOOL_NAMES = {
    'regex:get_(.+)_methods': 'get_Example_methods',
    'regex:trigger_(.+)_workflow': 'trigger_example_workflow',
    'regex:WriterCreateToolkit_(.+)': 'WriterCreateToolkit_generate_outline',
    'regex:WriterRevisionToolkit_(.+)': 'WriterRevisionToolkit_plan_revision',
}


def _preview_and_payload(frame, preview_tag, payload_tag):
    preview = re.search(rf'<{preview_tag} id="retrieval-call">(.*?)</{preview_tag}>', frame, re.S).group(1)
    payload = json.loads(re.search(rf'<{payload_tag}>(.*?)</{payload_tag}>', frame, re.S).group(1))
    assert re.search(r'\{[^{}]+\}', preview) is None
    return preview.strip(), payload


@pytest.mark.parametrize('prefix', ['', 'Agent_'])
@pytest.mark.parametrize('language', ['zh', 'en'])
@pytest.mark.parametrize('wrapped', [False, True])
@pytest.mark.parametrize('empty', [False, True])
def test_search_tools_preview_counts_candidates(prefix, language, wrapped, empty):
    name = prefix + 'search_tools'
    args = {'query': 'document search'}
    candidates = [] if empty else [
        {'name': 'Docs', 'type': 'group', 'matched_members': [{'name': 'read'}, {'name': 'search'}]},
        {'name': 'lookup', 'type': 'tool'},
    ]
    result = {'ok': True, 'value': json.dumps(candidates)} if wrapped else candidates
    call, value = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': name, 'arguments': json.dumps(args)},
    }, language)
    rendered = _tool_result_frame_text({
        'id': 'retrieval-call', 'name': name, 'result': result,
    }, language, value)
    call_preview, call_payload = _preview_and_payload(call, 'tp', 'tool_call')
    result_preview, result_payload = _preview_and_payload(rendered, 'trp', 'tool_result')
    assert call_preview == (
        '正在检索与 **document search** 相关的工具…' if language == 'zh'
        else 'Searching for tools related to **document search**…'
    )
    expected = {
        ('zh', False): '检索到 **2** 个相关工具。',
        ('zh', True): '未检索到相关工具。',
        ('en', False): 'Found **2** relevant tools.',
        ('en', True): 'No relevant tools found.',
    }
    assert result_preview == expected[language, empty]
    assert call_payload == {'id': 'retrieval-call', 'name': name, 'arguments': args}
    assert result_payload == {'id': 'retrieval-call', 'name': name, 'result': result}


@pytest.mark.parametrize('prefix', ['', 'Agent_'])
@pytest.mark.parametrize('language', ['zh', 'en'])
@pytest.mark.parametrize('wrapped', [False, True])
@pytest.mark.parametrize(
    ('args', 'loaded', 'unloaded', 'call_zh', 'result_zh', 'call_en', 'result_en'),
    [
        ({'tool_names': ['Docs']}, ['Docs_read', 'Docs_search'], [],
         '正在加载工具：**Docs**…', '工具 **Docs_read, Docs_search** 加载完成。',
         'Loading tools: **Docs**…', 'Tools **Docs_read, Docs_search** loaded.'),
        ({'tool_names': ['A', 'B']}, ['A', 'B'], [],
         '正在加载工具：**A, B**…', '工具 **A, B** 加载完成。',
         'Loading tools: **A, B**…', 'Tools **A, B** loaded.'),
        ({'unload_tool_names': ['B']}, [], ['B'],
         '正在卸载工具：**B**…', '工具 **B** 已卸载。',
         'Unloading tools: **B**…', 'Tools **B** unloaded.'),
        ({'tool_names': ['A'], 'unload_tool_names': ['B']}, ['A'], ['B'],
         '正在加载工具：**A**；卸载工具：**B**…', '工具 **A** 加载完成；工具 **B** 已卸载。',
         'Loading tools: **A**; unloading tools: **B**…', 'Tools **A** loaded; tools **B** unloaded.'),
        ({}, [], [],
         '正在更新工具加载状态…', '工具加载状态未变更。',
         'Updating tool loading state…', 'Tool loading state unchanged.'),
        ({'tool_names': [], 'unload_tool_names': None}, [], [],
         '正在更新工具加载状态…', '工具加载状态未变更。',
         'Updating tool loading state…', 'Tool loading state unchanged.'),
    ],
)
def test_load_tools_preview_uses_requested_and_actual_operations(
    prefix, language, wrapped, args, loaded, unloaded, call_zh, result_zh, call_en, result_en,
):
    name = prefix + 'load_tools'
    result = {'status': 'ok', 'loaded': loaded, 'unloaded': unloaded}
    if wrapped:
        result = {'ok': True, 'value': json.dumps(result)}
    call, value = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': name, 'arguments': json.dumps(args) if wrapped else args},
    }, language)
    rendered = _tool_result_frame_text({
        'id': 'retrieval-call', 'name': name, 'result': result,
    }, language, value)
    call_preview, call_payload = _preview_and_payload(call, 'tp', 'tool_call')
    result_preview, result_payload = _preview_and_payload(rendered, 'trp', 'tool_result')
    assert call_preview == (call_zh if language == 'zh' else call_en)
    assert result_preview == (result_zh if language == 'zh' else result_en)
    assert call_payload == {'id': 'retrieval-call', 'name': name, 'arguments': args}
    assert result_payload == {'id': 'retrieval-call', 'name': name, 'result': result}


@pytest.mark.parametrize('name', ['search_tools', 'load_tools'])
@pytest.mark.parametrize('language', ['zh', 'en'])
@pytest.mark.parametrize('wrapped', [False, True])
def test_retrieval_tool_failure_keeps_error_instead_of_success(name, language, wrapped):
    result = {'ok': False, 'value': 'loading threshold exceeded', 'loaded': ['A'], 'unloaded': ['B']}
    if wrapped:
        result = json.dumps(result)
    rendered = _tool_result_frame_text({
        'id': 'retrieval-call', 'name': name, 'result': result,
    }, language, 'document search')
    preview, payload = _preview_and_payload(rendered, 'trp', 'tool_result')
    expected = {
        ('search_tools', 'zh'): '工具检索失败：**loading threshold exceeded**。',
        ('load_tools', 'zh'): '工具加载状态更新失败：**loading threshold exceeded**。',
        ('search_tools', 'en'): 'Tool search failed: **loading threshold exceeded**.',
        ('load_tools', 'en'): 'Tool loading state update failed: **loading threshold exceeded**.',
    }
    assert preview == expected[name, language]
    assert payload['result'] == result


def test_load_tools_preview_summarizes_long_lists_without_changing_payload():
    names = ['A', 'B', 'C', 'D']
    call, _ = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': 'load_tools', 'arguments': {'tool_names': names}},
    }, 'zh')
    preview, payload = _preview_and_payload(call, 'tp', 'tool_call')
    assert preview == '正在加载工具：**A, B and 2 more**…'
    assert payload['arguments']['tool_names'] == names
    names = ['X' * 250]
    rendered = _tool_result_frame_text({
        'id': 'retrieval-call', 'name': 'load_tools', 'result': {'loaded': names, 'unloaded': []},
    }, 'zh')
    preview, payload = _preview_and_payload(rendered, 'trp', 'tool_result')
    assert preview == '工具 **' + 'X' * 200 + '...** 加载完成。'
    assert payload['result']['loaded'] == names


@pytest.mark.parametrize('name', ['GoogleDriveFS_read', 'GoogleDriveFS_read_file', 'Cloud_GoogleDriveFS_read_file'])
@pytest.mark.parametrize('language', ['zh', 'en'])
def test_google_drive_read_file_uses_path_for_call_success_and_failure(name, language):
    call, value = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': name, 'arguments': {'path': '/report.txt'}},
    }, language)
    preview, _ = _preview_and_payload(call, 'tp', 'tool_call')
    assert preview == (
        '正在读取 Google Drive 文件 **/report.txt**。' if language == 'zh'
        else 'Reading Google Drive content from **/report.txt**.'
    )
    for ok in (True, False):
        rendered = _tool_result_frame_text({
            'id': 'retrieval-call', 'name': name,
            'result': {'ok': ok, 'value': 'file content' if ok else 'read failed'},
        }, language, value)
        preview, _ = _preview_and_payload(rendered, 'trp', 'tool_result')
        expected = {
            ('zh', True): '已成功读取 Google Drive 文件 **/report.txt**。',
            ('zh', False): '未能读取 Google Drive 文件 **/report.txt**。',
            ('en', True): 'Google Drive content from **/report.txt** was loaded.',
            ('en', False): 'Google Drive content from **/report.txt** could not be read.',
        }
        assert preview == expected[language, ok]


def _concrete_template_tool_name(template_key):
    return (
        _SEARCH_PROVIDER_TOOL_NAMES.get(template_key)
        or _REGEX_TOOL_NAMES.get(template_key)
        or template_key
    )


def _template_cases():
    groups = (
        ('call-en', tool_rendering._TOOL_CALL_PREVIEW_TEMPLATES, {'ok': True, 'value': {}}),
        ('call-zh', tool_rendering._ZH_TOOL_CALL_PREVIEW_TEMPLATES, {'ok': True, 'value': {}}),
        (
            'success-en',
            tool_rendering._TOOL_RESULT_PREVIEW_TEMPLATES,
            {'ok': True, 'value': {'outcome': 'ready', 'reason': 'accepted'}},
        ),
        (
            'success-zh',
            tool_rendering._ZH_TOOL_RESULT_PREVIEW_TEMPLATES,
            {'ok': True, 'value': {'outcome': 'ready', 'reason': 'accepted'}},
        ),
        (
            'failure-en',
            tool_rendering._TOOL_RESULT_FAILURE_TEMPLATES,
            {'ok': False, 'value': 'sample failure'},
        ),
        (
            'failure-zh',
            tool_rendering._ZH_TOOL_RESULT_FAILURE_TEMPLATES,
            {'ok': False, 'value': 'sample failure'},
        ),
        (
            'approval-en',
            tool_rendering._TOOL_RESULT_APPROVAL_TEMPLATES,
            {'ok': False, 'value': 'sample approval', 'needs_approval': True},
        ),
        (
            'approval-zh',
            tool_rendering._ZH_TOOL_RESULT_APPROVAL_TEMPLATES,
            {'ok': False, 'value': 'sample approval', 'needs_approval': True},
        ),
    )
    for group_name, templates, result in groups:
        for template_key in templates:
            if group_name.startswith('success'):
                if template_key == 'search_provider_search':
                    result = {'ok': True, 'value': [{'title': 'sample result', 'url': 'https://example.test'}]}
                elif template_key == 'calculator':
                    result = {'ok': True, 'value': '42'}
                elif template_key == 'set_session_env':
                    result = {'ok': True, 'value': {'status': 'ok', 'name': 'DEMO'}}
                elif template_key == 'MailToolkit_send_draft':
                    result = {'ok': True, 'value': {'status': 'sent', 'sent_at': '2026-09-15T10:00:00Z'}}
                else:
                    result = {
                        'ok': True,
                        'value': {
                            'outcome': 'ready',
                            'reason': 'accepted',
                            'skill_key': 'sample-skill',
                            'total': 3,
                            'total_count': 3,
                        },
                    }
            yield pytest.param(
                templates,
                template_key,
                result,
                id=f'{group_name}:{template_key}',
            )


@pytest.mark.parametrize(('templates', 'template_key', 'result'), list(_template_cases()))
def test_every_configured_render_template_resolves(templates, template_key, result):
    rendered = _render_preview_template(
        _concrete_template_tool_name(template_key),
        'sample value',
        templates,
        'unexpected fallback',
        result,
    )

    assert rendered != 'unexpected fallback\n'
    assert rendered.endswith('\n')
    assert re.search(r'\{[^{}]+\}', rendered) is None


@pytest.mark.parametrize(
    ('templates', 'fallback'),
    [
        ({}, tool_rendering._TOOL_CALL_FALLBACK_TEMPLATE),
        ({}, tool_rendering._ZH_TOOL_CALL_FALLBACK_TEMPLATE),
        ({}, tool_rendering._TOOL_RESULT_FALLBACK_TEMPLATE),
        ({}, tool_rendering._ZH_TOOL_RESULT_FALLBACK_TEMPLATE),
        ({}, tool_rendering._TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE),
        ({}, tool_rendering._ZH_TOOL_RESULT_FAILURE_FALLBACK_TEMPLATE),
        ({}, tool_rendering._TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE),
        ({}, tool_rendering._ZH_TOOL_RESULT_APPROVAL_FALLBACK_TEMPLATE),
    ],
)
def test_every_render_fallback_template_resolves(templates, fallback):
    rendered = _render_preview_template(
        'unknown_tool',
        'sample value',
        templates,
        fallback,
        {'ok': False, 'value': 'sample failure'},
    )

    assert rendered.endswith('\n')
    assert re.search(r'\{[^{}]+\}', rendered) is None


def test_render_template_maps_have_matching_english_and_chinese_keys():
    pairs = (
        (
            tool_rendering._TOOL_CALL_PREVIEW_TEMPLATES,
            tool_rendering._ZH_TOOL_CALL_PREVIEW_TEMPLATES,
        ),
        (
            tool_rendering._TOOL_RESULT_PREVIEW_TEMPLATES,
            tool_rendering._ZH_TOOL_RESULT_PREVIEW_TEMPLATES,
        ),
        (
            tool_rendering._TOOL_RESULT_FAILURE_TEMPLATES,
            tool_rendering._ZH_TOOL_RESULT_FAILURE_TEMPLATES,
        ),
        (
            tool_rendering._TOOL_RESULT_APPROVAL_TEMPLATES,
            tool_rendering._ZH_TOOL_RESULT_APPROVAL_TEMPLATES,
        ),
    )

    for english, chinese in pairs:
        assert english.keys() == chinese.keys()


def test_render_profiles_keep_localized_states_together():
    for profile in tool_rendering.TOOL_RENDER_PROFILES.values():
        for state in ('call', 'success', 'failure', 'approval'):
            localized = profile.get(state)
            if localized is not None:
                assert localized.keys() == {'en', 'zh'}
                assert localized['en'].strip()
                assert localized['zh'].strip()


@pytest.mark.parametrize(
    ('tool_name', 'arguments', 'expected_call', 'expected_result'),
    [
        (
            'MemoryTools_read_memory',
            {'target': 'preference'},
            '正在读取 **preference** 记忆文档。',
            '已成功读取 **preference** 记忆文档。',
        ),
        (
            'read',
            {'path': '/workspace/report.md'},
            '正在读取文件 **/workspace/report.md**。',
            '已成功加载文件 **/workspace/report.md** 的内容。',
        ),
        (
            'create_schedule',
            {'name': '每日摘要'},
            '正在创建定时任务 **每日摘要**。',
            '已成功创建定时任务 **每日摘要**。',
        ),
        (
            'read_user_attachment',
            {'filename': 'notes.txt'},
            '正在读取附件 **notes.txt**。',
            '已成功读取附件 **notes.txt**。',
        ),
        (
            'FeishuWikiFS_search',
            {'query': '项目计划'},
            '正在飞书文档中搜索 **项目计划**。',
            '已成功加载 **项目计划** 的飞书搜索结果。',
        ),
        (
            'GoogleDriveFS_read',
            {'path': '/project/spec'},
            '正在读取 Google Drive 文件 **/project/spec**。',
            '已成功读取 Google Drive 文件 **/project/spec**。',
        ),
        (
            'NotionFS_create_document',
            {'title': '方案', 'parent': '/项目'},
            '正在创建 Notion 页面 **方案**。',
            '已成功创建 Notion 页面 **方案**。',
        ),
        (
            'image_generator',
            {'prompt': 'a diagram'},
            '正在生成图片。',
            '已成功生成图片。',
        ),
        (
            'WriterCreateToolkit_generate_outline',
            {'writing_task_json': '{}', 'writing_context_json': '{}'},
            '正在执行文档创建步骤。',
            '文档创建步骤已完成。',
        ),
        (
            'WriterRevisionToolkit_apply_string_replace',
            {'markdown_document': '# Old', 'string_replace_set_json': '{}'},
            '正在执行文档修订步骤。',
            '文档修订步骤已完成。',
        ),
    ],
)
def test_user_visible_tool_families_do_not_fall_back_to_generic_copy(
    tool_name,
    arguments,
    expected_call,
    expected_result,
):
    tool_call = {
        'id': f'call-{tool_name}',
        'function': {'name': tool_name, 'arguments': json.dumps(arguments)},
    }
    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': f'call-{tool_name}',
            'name': tool_name,
            'result': {'ok': True, 'value': {'status': 'ok'}},
        },
        'zh',
        preview_value,
    )

    assert expected_call in call_text
    assert expected_result in result_text
    assert '正在调用工具' not in call_text
    assert f'工具 **{tool_name}** 已调用完成' not in result_text


def test_mail_send_failure_preview_does_not_dump_json_or_body():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-mail-send',
            'name': 'MailToolkit_send_draft',
            'result': {
                'ok': False,
                'value': json.dumps({
                    'ok': False,
                    'last_error': 'SMTP authentication failed',
                    'body': 'this is the email body',
                    'status': 'failed',
                }),
            },
        },
        'zh',
    )

    preview = result_text.split('<trp>', 1)[-1].split('</trp>', 1)[0]
    assert '邮件发送失败' in result_text
    assert '{' not in preview
    assert 'this is the email body' not in preview
    assert '"ok"' not in preview


def test_non_mail_structured_failure_keeps_value_preview():
    from lazymind.chat.service.component.tool_rendering import _tool_result_failure_detail

    detail = _tool_result_failure_detail({'ok': False, 'value': {'code': 42, 'hint': 'quota exceeded'}})
    assert detail
    assert '42' in detail


@pytest.mark.parametrize('value', [
    'ToolExecutionError: {"error": {"message": "Attachment unavailable"}}',
    {'result': {'error': {'message': 'Attachment unavailable'}}},
    '[{"message": "Attachment unavailable"}]',
])
def test_mail_failure_preview_unwraps_errors(value):
    text = _tool_result_frame_text({
        'id': 'mail', 'name': 'MailToolkit_send_draft',
        'result': {'ok': False, 'value': value},
    }, 'en')
    preview = text.split('</trp>', 1)[0]
    assert 'Attachment unavailable' in preview
    assert '{' not in preview


def test_mail_failure_preview_unwraps_serialized_failure_inside_success_envelope():
    text = _tool_result_frame_text({
        'id': 'mail', 'name': 'MailToolkit_send_draft',
        'result': {'ok': True, 'value': json.dumps({'ok': False, 'error': 'Attachment unavailable'})},
    }, 'en')
    preview = text.split('</trp>', 1)[0]
    assert 'Attachment unavailable' in preview
    assert 'Email sent' not in preview


@pytest.mark.parametrize('status', ['failed', 'partial_sent', 'delivery_unknown'])
def test_mail_unsuccessful_receipt_never_renders_as_sent(status):
    text = _tool_result_frame_text({
        'id': 'mail', 'name': 'MailToolkit_send_draft',
        'result': {'ok': True, 'value': json.dumps({'status': status, 'last_error': 'Delivery needs attention'})},
    }, 'en')
    preview = text.split('</trp>', 1)[0]
    assert 'Delivery needs attention' in preview


def test_mail_search_preview_uses_search_filters_not_mailbox_copy():
    tool_call = {
        'id': 'call-mail-search',
        'function': {
            'name': 'MailToolkit_search',
            'arguments': json.dumps({
                'mailbox': 'user@163.com',
                'folder': 'INBOX',
                'after': '2026-05-27',
                'keyword': '',
            }),
        },
    }
    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call-mail-search',
            'name': 'MailToolkit_search',
            'result': {'ok': True, 'value': {'items': [{'id': '1'}, {'id': '2'}]}},
        },
        'zh',
        preview_value,
    )
    disabled_text = _tool_result_frame_text(
        {
            'id': 'call-mail-search',
            'name': 'MailToolkit_search',
            'result': {
                'status': 'mailbox_not_enabled',
                'message': 'Mailbox is not enabled.',
            },
        },
        'zh',
        preview_value,
    )

    assert '正在搜索邮件：' in call_text
    assert 'user@163.com/INBOX/2026-05-27' in call_text
    assert '正在检索邮箱' not in call_text
    assert '找到 **2** 封邮件（请求 **2** 封）。' in result_text
    assert '邮箱检索完成' not in result_text
    assert '邮件搜索失败' in disabled_text


def test_default_registered_tools_have_explicit_rendering_and_valid_argument_selectors():
    from lazyllm.tools.agent.toolsManager import ToolManager
    from lazymind.chat.lazyllm_tool_docs import ensure_lazyllm_tool_docs
    from lazymind.chat.service.component.tool_registry import DEFAULT_TOOLS

    template_maps = (
        tool_rendering._TOOL_CALL_PREVIEW_TEMPLATES,
        tool_rendering._TOOL_RESULT_PREVIEW_TEMPLATES,
        tool_rendering._TOOL_RESULT_FAILURE_TEMPLATES,
    )
    missing_templates = []
    invalid_selectors = []

    for config in DEFAULT_TOOLS:
        ensure_lazyllm_tool_docs([config.tool])
        manager = ToolManager([config.tool])
        expanded_gateways = set()
        while True:
            gateways = [
                name for name in manager._tool_call
                if name.startswith('get_')
                and name.endswith('_methods')
                and name not in expanded_gateways
            ]
            if not gateways:
                break
            for gateway in gateways:
                expanded_gateways.add(gateway)
                manager._tool_call[gateway]({})

        for tool_name, tool in manager._tool_call.items():
            render_name, _ = tool_rendering._render_tool_context(tool_name)
            for templates in template_maps:
                exact = tool_rendering._resolve_tool_key(render_name, templates)
                regex, _ = tool_rendering._resolve_tool_key_regex(render_name, templates)
                if exact is None and regex is None:
                    missing_templates.append((config.name, tool_name))
                    break

            selector = tool_rendering._resolve_tool_key(
                render_name,
                tool_rendering._REPRESENTATIVE_TOOL_ARGUMENTS,
            )
            if not selector or tool_name in expanded_gateways:
                continue
            roots = {
                part.split('.', 1)[0]
                for part in re.split(r'\s*(?:/|<->)\s*', selector)
            }
            argument_names = set((getattr(tool, 'args', {}) or {}).keys())
            if roots.isdisjoint(argument_names):
                invalid_selectors.append((config.name, tool_name, selector, argument_names))

    assert missing_templates == []
    assert invalid_selectors == []


def test_lazy_tool_group_gateway_uses_group_expansion_preview_in_chinese():
    tool_call = {
        'id': 'call_1',
        'function': {
            'name': 'get_KBToolkit_methods',
            'arguments': json.dumps({}),
        },
    }

    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call_1',
            'name': 'get_KBToolkit_methods',
            'result': 'Activated Toolkit "KBToolkit". Available tools: kb_search',
        },
        'zh',
        preview_value,
    )

    assert '正在展开**KBToolkit**工具箱。' in call_text
    assert '已经展开**KBToolkit**工具箱。' in result_text


def test_list_data_sources_preview_hides_empty_keyword_and_internal_ids():
    tool_call = {
        'id': 'call-data-sources',
        'function': {'name': 'list_data_sources', 'arguments': '{}'},
    }
    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call-data-sources',
            'name': 'list_data_sources',
            'result': {
                'provider_groups': [
                    {'group_id': '593b933b257a492b9098eb771c6d9c06'}
                ],
            },
        },
        'zh',
        preview_value,
    )

    assert '正在检查已配置的数据源服务。' in call_text
    assert '已成功加载数据源服务列表。' in result_text
    call_preview = call_text.split('</tp>', 1)[0]
    result_preview = result_text.split('</trp>', 1)[0]
    assert 'the current item' not in call_preview
    assert '593b933b257a492b9098eb771c6d9c06' not in result_preview


def test_list_data_sources_description_excludes_tool_catalog_questions():
    description = list_data_sources.__doc__ or ''

    assert 'Do not call it to answer which tools' in description
    assert 'does not provide a tool catalog' in description


def test_instance_toolkit_method_with_class_prefix_uses_kb_template():
    tool_call = {
        'id': 'call-kb',
        'function': {
            'name': 'KBToolkit_kb_search',
            'arguments': json.dumps({'query': 'LazyMind'}),
        },
    }

    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call-kb',
            'name': 'KBToolkit_kb_search',
            'result': json.dumps({'total': 1, 'data': [{'text': 'matched'}]}),
        },
        'zh',
        preview_value,
    )

    assert '正在检索资料库…' in call_text
    assert '资料库检索返回 **1** 条结果。' in result_text


def test_nested_cloud_supplier_method_with_class_prefix_uses_supplier_template():
    tool_call = {
        'id': 'call-notion',
        'function': {
            'name': 'NotionFS_read',
            'arguments': json.dumps({'path': '/project/spec'}),
        },
    }

    call_text, _ = _tool_call_frame_text(tool_call, 'en')

    assert 'Reading Notion content from **/project/spec**.' in call_text


def test_url_fetch_preview_uses_single_url():
    tool_call = {
        'id': 'call-url',
        'function': {
            'name': 'url_fetch',
            'arguments': json.dumps({'url': 'https://example.test/page'}),
        },
    }

    call_text, _ = _tool_call_frame_text(tool_call, 'zh')

    assert '正在读取网页 **https://example.test/page**' in call_text


def test_google_drive_search_uses_provider_specific_preview():
    tool_call = {
        'id': 'call_drive',
        'function': {
            'name': 'GoogleDriveFS_search',
            'arguments': json.dumps({'keywords': ['release', 'owner']}),
        },
    }

    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call_drive',
            'name': 'GoogleDriveFS_search',
            'result': [{'title': 'Release Plan'}],
        },
        'zh',
        preview_value,
    )

    assert '正在 Google Drive 中搜索' in call_text
    assert '已查询到' in result_text
    assert 'Google Drive 搜索结果' in result_text


@pytest.mark.parametrize(
    ('tool_name', 'brand'),
    [
        ('GoogleSearch_search', 'Google'),
        ('BingSearch_search', 'Bing'),
        ('BochaSearch_search', 'Bocha'),
        ('TavilySearch_search', 'Tavily'),
        ('ArxivSearch_search', 'Arxiv'),
        ('SciverseSearch_search', 'Sciverse'),
        ('WikipediaToolkit_search', 'Wikipedia'),
    ],
)
def test_search_provider_preview_uses_query_and_business_result_count(tool_name, brand):
    tool_call = {
        'id': f'call-{brand}',
        'function': {
            'name': tool_name,
            'arguments': json.dumps({'query': 'DeepSeek'}),
        },
    }

    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': f'call-{brand}',
            'name': tool_name,
            'result': {
                'ok': True,
                'value': [
                    {'title': 'DeepSeek', 'url': 'https://example.test/deepseek'},
                    {'title': 'DeepSeek-V2', 'url': 'https://example.test/deepseek-v2'},
                ],
            },
        },
        'zh',
        preview_value,
    )

    assert f'正在用 **{brand}** 搜索 **DeepSeek**。' in call_text
    assert f'已找到 **DeepSeek** 的 **2** 条 **{brand}** 搜索结果。' in result_text


def test_search_result_count_excludes_tavily_summary_item():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-tavily-summary',
            'name': 'TavilySearch_search',
            'result': {
                'ok': True,
                'value': [
                    {'title': 'Result', 'url': 'https://example.test/result'},
                    {'title': 'summary', 'url': '', 'snippet': 'Synthesized answer'},
                ],
            },
        },
        'en',
        'DeepSeek',
    )

    assert 'returned **1** results' in result_text


@pytest.mark.parametrize(('language', 'items', 'total', 'expected'), [
    ('zh', [{'title': 'A'}, {'title': 'B'}, {'title': 'C'}], 10000,
     '已获取 **3** 条 **Sciverse** 元数据，接口报告总命中 **10000** 条。'),
    ('en', [{'title': 'A'}, {'title': 'B'}], 10000,
     'Retrieved **2** **Sciverse** metadata records. The API reports **10000** total matches.'),
    ('zh', [{'title': 'A'}], None, '已获取 **1** 条 **Sciverse** 元数据。'),
    ('en', [], 7, 'No **Sciverse** metadata records returned for this request.'),
])
def test_search_provider_meta_search_distinguishes_retrieved_records(language, items, total, expected):
    result_text = _tool_result_frame_text(
        {
            'id': 'call-meta-search',
            'name': 'SciverseSearch_meta_search',
            'result': {'ok': True, 'value': {'total_count': total, 'items': items}},
        },
        language,
        'machine learning',
    )

    assert expected in result_text


def test_calculator_preview_uses_wrapped_business_result_instead_of_expression():
    tool_call = {
        'id': 'call-calculator',
        'function': {
            'name': 'calculator',
            'arguments': json.dumps({'expression': '17*23'}),
        },
    }
    _, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': 'call-calculator',
            'name': 'calculator',
            'result': {'ok': True, 'value': '391'},
        },
        'zh',
        preview_value,
    )
    result_preview = result_text.split('</trp>', 1)[0]

    assert '已计算完成，结果为 **391**' in result_preview
    assert '17*23' not in result_preview


def test_install_skill_preview_uses_wrapped_skill_key_instead_of_source_url():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-install',
            'name': 'SkillManagementToolkit_install_skill',
            'result': {
                'ok': True,
                'value': {'skill_key': 'example-skill'},
            },
        },
        'zh',
        'https://github.com/example/skill',
    )
    result_preview = result_text.split('</trp>', 1)[0]

    assert '已成功安装 **example-skill** 技能' in result_preview
    assert 'github.com' not in result_preview


def test_kb_empty_preview_uses_wrapped_business_result():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-kb-empty',
            'name': 'KBToolkit_kb_search',
            'result': {
                'ok': True,
                'value': {'total': 0, 'data': []},
            },
        },
        'zh',
        '没有匹配内容的问题',
    )

    assert '资料库检索未返回匹配结果。' in result_text
    assert '已查询到' not in result_text


@pytest.mark.parametrize(
    ('tool_name', 'arguments', 'expected_call', 'expected_result'),
    [
        (
            'KBToolkit_kb_search',
            {'query': 'LazyMind'},
            '正在检索资料库…',
            '资料库检索返回 **3** 条结果。',
        ),
        (
            'KBToolkit_kb_tmp_search',
            {'semantic_query': '附件内容'},
            '正在用 kb_tmp_search 检索 **附件内容**。',
            'kb_tmp_search 完成，共找到 **3** 条相关内容。',
        ),
        (
            'KBToolkit_kb_get_parent_node',
            {'node_id': 'node-parent'},
            '正在读取片段所在的上下文…',
            '已读取片段所在的上下文。',
        ),
        (
            'KBToolkit_kb_get_window_nodes',
            {'node_id': 'node-window', 'before': 2, 'after': 2},
            '正在读取相邻片段…',
            '已读取 **3** 条相邻片段。',
        ),
        (
            'KBToolkit_kb_keyword_search',
            {'keyword': '工具调用'},
            '正在按关键词检索资料库…',
            '关键词检索返回 **3** 条文档片段。',
        ),
    ],
)
def test_kb_tools_use_localized_calls_and_structured_total_for_success(
    tool_name,
    arguments,
    expected_call,
    expected_result,
):
    tool_call = {
        'id': f'call-{tool_name}',
        'function': {'name': tool_name, 'arguments': json.dumps(arguments)},
    }
    call_text, preview_value = _tool_call_frame_text(tool_call, 'zh')
    result_text = _tool_result_frame_text(
        {
            'id': f'call-{tool_name}',
            'name': tool_name,
            'result': {'ok': True, 'value': {'total': 3, 'data': []}},
        },
        'zh',
        preview_value,
    )

    assert expected_call in call_text
    assert expected_result in result_text


@pytest.mark.parametrize(
    ('tool_name', 'expected'),
    [
        ('KBToolkit_kb_search', '资料库检索未返回匹配结果。'),
        ('KBToolkit_kb_tmp_search', '附件检索已完成，但没有找到匹配结果'),
        ('KBToolkit_kb_get_parent_node', '未返回片段所在的上下文。'),
        ('KBToolkit_kb_get_window_nodes', '未返回相邻片段。'),
        ('KBToolkit_kb_keyword_search', '关键词搜索已完成，但没有找到匹配的文档片段'),
    ],
)
def test_kb_empty_results_take_precedence_over_success_templates(tool_name, expected):
    result_text = _tool_result_frame_text(
        {
            'id': f'call-empty-{tool_name}',
            'name': tool_name,
            'result': {'ok': True, 'value': {'total': 0, 'data': []}},
        },
        'zh',
        'sample input',
    )

    assert expected in result_text
    assert '共找到 **0** 条' not in result_text


@pytest.mark.parametrize('tool_name', ['KBToolkit_kb_search', 'KBToolkit_kb_keyword_search', 'KBToolkit_kb_tmp_search'])
def test_kb_execution_failure_is_not_rendered_as_no_matches(tool_name):
    text = _tool_result_frame_text(
        {'id': 'failed-search', 'name': tool_name, 'result': {'ok': False, 'msg': 'search failed'}},
        'zh', 'sample input',
    )
    assert '检索失败' in text
    assert '未能找到' not in text


def test_kb_total_normalizes_json_string_and_nested_result_value():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-kb-nested',
            'name': 'KBToolkit_kb_search',
            'result': {
                'ok': True,
                'value': json.dumps({'result': {'total': 4, 'data': []}}),
            },
        },
        'en',
        'LazyMind',
    )

    assert 'Library search returned **4** results.' in result_text


def test_plugin_preflight_result_renders_user_facing_outcome_in_chinese():
    reason = 'The request can be answered directly without a multi-stage workflow.'
    result_text = _tool_result_frame_text(
        {
            'id': 'call-writer',
            'name': 'trigger_writer_workflow',
            'result': json.dumps({
                'outcome': 'not_applicable',
                'reason': reason,
            }),
        },
        'zh',
    )

    assert '当前请求可以直接处理，无需启动工作流。' in result_text


@pytest.mark.parametrize('language', ['zh', 'en'])
@pytest.mark.parametrize('tool_name', ['trigger_ppt_workflow', 'Agent_trigger_writer_workflow'])
@pytest.mark.parametrize('wrapped', [False, True])
def test_workflow_clarification_is_not_rendered_as_completed(language, tool_name, wrapped):
    payload = {
        'status': 'needs_input',
        'missing_clarification_fields': ['generate_background_images'],
        '_agent_control': {'stop': True, 'reason': 'awaiting_user', 'final_text': '请补充问题卡片中的必要信息后继续。'},
    }
    result = {'ok': True, 'value': json.dumps(payload)} if wrapped else payload
    frame = _tool_result_frame_text({'id': 'retrieval-call', 'name': tool_name, 'result': result}, language)
    preview, raw = _preview_and_payload(frame, 'trp', 'tool_result')
    assert preview == (
        '工作流正在等待补充必要信息，请填写问题卡片后继续。' if language == 'zh'
        else 'The workflow is waiting for required information. Complete the question card to continue.'
    )
    assert raw['result'] == result


def test_workflow_clarification_status_does_not_hide_explicit_failure():
    result = {'ok': False, 'status': 'needs_input', 'msg': 'question card could not be created'}
    frame = _tool_result_frame_text(
        {'id': 'retrieval-call', 'name': 'trigger_ppt_workflow', 'result': result}, 'en',
    )
    preview, raw = _preview_and_payload(frame, 'trp', 'tool_result')
    assert preview == 'The workflow could not start. Please review the error details.'
    assert raw['result'] == result


def test_result_template_supports_generic_dotted_paths_for_nested_json_fields():
    result = json.dumps({
        'result': json.dumps({
            'outcome': 'custom_outcome',
            'reason': 'custom explanation',
            'details': {'count': 3},
        }),
    })

    rendered = _render_preview_template(
        'custom_tool',
        '',
        {
            'custom_tool': (
                'Outcome {result.outcome}; reason {result.reason}; '
                'count {result.details.count}.'
            ),
        },
        'fallback',
        result,
    )

    assert rendered == (
        'Outcome **custom_outcome**; reason **custom explanation**; count **3**.\n'
    )


def test_plugin_preflight_result_supports_ready_status_payload():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-writer',
            'name': 'trigger_writer_workflow',
            'result': {
                'status': 'ready',
                'outcome': 'ready',
                'reason': 'The user explicitly requested this plugin.',
            },
        },
        'en',
    )

    assert 'The workflow is ready and will start shortly.' in result_text


def test_workflow_failure_template_handles_canonical_failure():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-workflow',
            'name': 'trigger_test_workflow',
            'result': {
                'ok': False,
                'value': 'workflow or revision was not found',
            },
        },
        'zh',
    )

    assert '工作流未能启动，请查看错误详情。' in result_text
    assert 'workflow or revision was not found' in result_text


def test_workflow_success_template_normalizes_json_string_value():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-workflow-json',
            'name': 'trigger_writer_workflow',
            'result': {
                'ok': True,
                'value': json.dumps({'outcome': 'queued', 'reason': 'accepted'}),
            },
        },
        'en',
    )

    assert 'The workflow is queued and waiting to run.' in result_text


def test_workflow_success_template_normalizes_nested_result_value():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-workflow-nested',
            'name': 'trigger_writer_workflow',
            'result': {
                'ok': True,
                'value': {
                    'result': {'outcome': 'queued', 'reason': 'accepted'},
                },
            },
        },
        'en',
    )

    assert 'The workflow is queued and waiting to run.' in result_text


def test_permission_failure_uses_canonical_failure_rendering():
    result_text = _tool_result_frame_text(
        {
            'id': 'call-delete',
            'name': 'delete_file',
            'result': {
                'ok': False,
                'value': 'Deleting /workspace/a.txt requires approval.',
                'needs_approval': True,
            },
        },
        'en',
    )

    assert 'Please review the confirmation note' in result_text


@pytest.mark.parametrize('name,argument,value,verb', [
    ('glob', 'pattern', '/*.{yaml,yml}', '查找'),
    ('edit', 'path', '/workspace/a.txt', '编辑'),
    ('move', 'src', '/workspace/a.txt', '移动'),
    ('remove', 'path', '/workspace/a.txt', '删除'),
    ('stat', 'path', '/workspace/a.txt', '信息'),
    ('shell', 'cmd', 'pwd', '命令'),
])
def test_generic_file_and_shell_rendering(name, argument, value, verb):
    call, _ = _tool_call_frame_text({'id': 'render-test', 'function': {
        'name': name, 'arguments': {argument: value},
    }}, language='zh')
    assert verb in call and value in call
    for result in ({'ok': True, 'value': {'status': 'ok'}}, {'ok': False, 'msg': 'failed'}):
        preview = tool_rendering._tool_result_preview(name, result, value, language='zh')
        assert verb in preview and '工具 **' not in preview


@pytest.mark.parametrize('name', ['advance_step', 'advance_step_and_hand_off', 'resume_and_rerun_step'])
@pytest.mark.parametrize('language', ['zh', 'en'])
@pytest.mark.parametrize('status,outcome,expected_zh,expected_en', [
    ('paused', 'workflow_paused', '已暂停', 'paused'),
    ('failed', 'step_failed', '执行失败', 'failed'),
    ('waiting', 'workflow_approval_required', '人工确认', 'approval'),
    ('waiting_input', 'workflow_input_required', '补充信息', 'additional information'),
    ('completed', '', '工作流已完成', 'Workflow completed'),
    ('active', 'step_succeeded', '步骤已完成', 'Step completed'),
])
def test_execution_preview_uses_business_outcome(name, language, status, outcome, expected_zh, expected_en):
    result = {'ok': True, 'value': {'status': status, 'outcome': outcome}}
    preview = tool_rendering._tool_result_preview(name, result, language=language)
    assert (expected_zh if language == 'zh' else expected_en) in preview
    assert '已启动' not in preview and 'launched' not in preview


@pytest.mark.parametrize('lang', ['en', 'zh'])
@pytest.mark.parametrize(('tool', 'payload', 'zh', 'en'), [
    ('mcp_kbmanager_document_list', {'structuredContent': {
        'items': [{'name': 'secret.pdf'}, {'name': 'private folder'}], 'page': {'total': 500}}},
     '本页返回 **2** 个条目。', 'Returned **2** entries on this page.'),
    ('knowledge.document.list', {'structuredContent': {'items': [{'name': 'secret'}]}},
     '本页返回 **1** 个条目。', 'Returned one entry on this page.'),
    ('mcp_kbmanager_document_list', {'structuredContent': {'items': []}},
     '本页没有匹配的条目。', 'No entries on this page.'),
    ('mcp_kbmanager_list', {'items': [{'name': 'secret'}]},
     '本页返回 **1** 个资料库。', 'Returned one library on this page.'),
    ('mcp_kbmanager_document_aggregate', {'structuredContent': {'total_count': 5}},
     '统计范围内共有 **5** 份文档。', 'Counted **5** documents.'),
    ('KBToolkit_read_document', {'content': {'text': 'secret text'}, 'file_name': 'secret.pdf'},
     '已获取文档正文。', 'Received document text.'),
    ('KBToolkit_read_document', {'content': {'text': 'secret text', 'truncated': True}},
     '已获取文档摘录。', 'Received document excerpts.'),
    ('KBToolkit_read_document', {'passages': [{'text': 'secret excerpt', 'parsed_page': 3}]},
     '已获取文档摘录。', 'Received document excerpts.'),
    ('KBToolkit_read_document', {'passages': [], 'content': {'text': '  '}},
     '本次未返回可读正文。', 'No readable text was returned.'),
    ('KBToolkit_kb_search', {'items': [{'text': 'secret text'}], 'total': 100},
     '资料库检索返回 **1** 条结果。', 'Library search returned one result.'),
    ('KBToolkit_kb_keyword_search', {'total': 'secret count'},
     '未能确认本次查询结果。', 'Query results were not confirmed.'),
])
def test_library_previews_hide_private_arguments_and_use_only_confirmed_fields(tool, payload, zh, en, lang):
    args = {'sort_by': 'display_name asc', 'document_id': 'doc_secret', 'query': 'secret query',
            'evidence_query': 'secret intent', 'title': 'secret.pdf', 'node_id': 'secret'}
    name = 'Group_' + tool
    call, value = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': name, 'arguments': json.dumps(args)},
    }, lang)
    preview, raw = _preview_and_payload(call, 'tp', 'tool_call')
    assert raw['arguments'] == args
    assert not value
    if tool == 'mcp_kbmanager_document_list':
        assert preview == ('正在查看资料库中的文档和文件夹…' if lang == 'zh'
                           else 'Listing library documents and folders…')
    if tool == 'KBToolkit_read_document':
        assert preview == ('正在读取资料库文档…' if lang == 'zh' else 'Reading a library document…')
    for forbidden in ('secret', 'display_name', 'asc', 'doc_', 'kb_', 'mcp_'):
        assert forbidden not in preview
    result = {'ok': True, 'value': json.dumps(payload)}
    frame = _tool_result_frame_text({'id': 'retrieval-call', 'name': name, 'result': result}, lang, 'secret')
    preview, raw = _preview_and_payload(frame, 'trp', 'tool_result')
    assert raw['result'] == result
    assert preview == (zh if lang == 'zh' else en)


@pytest.mark.parametrize('tool', ['mcp_kbmanager_document_list', 'KBToolkit_read_document', 'KBToolkit_kb_search'])
@pytest.mark.parametrize('failure', [
    {'ok': False, 'value': 'secret'},
    {'ok': True, 'value': '{"isError":true,"structuredContent":{"items":[],"message":"secret"}}'},
    {'result': {'ok': False, 'message': 'secret', 'outcome': 'workflow_input_required', 'user_notice': 'secret'}},
])
def test_library_errors_do_not_expose_details_or_claim_success(tool, failure):
    frame = _tool_result_frame_text({'id': 'retrieval-call', 'name': tool, 'result': failure}, 'zh', 'secret')
    preview, _ = _preview_and_payload(frame, 'trp', 'tool_result')
    assert preview in {'未能获取资料库条目。', '未能读取资料库文档。', '资料库检索失败。'}


def test_library_listing_does_not_override_file_listing():
    call, _ = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': 'list', 'arguments': {'path': 'workspace'}},
    }, 'zh')
    preview, _ = _preview_and_payload(call, 'tp', 'tool_call')
    assert preview == '正在查看目录 **workspace**。'


@pytest.mark.parametrize('lang', ['en', 'zh'])
def test_intent_progress_does_not_echo_requirements_or_internal_names(lang):
    args = {'scope': 'conversation', 'operations': [{'evidence': 'private question'}]}
    call, value = _tool_call_frame_text({
        'id': 'retrieval-call', 'function': {'name': 'intentwrite', 'arguments': json.dumps(args)},
    }, lang)
    preview, raw = _preview_and_payload(call, 'tp', 'tool_call')
    assert raw['arguments'] == args
    assert preview == ('正在更新任务要求…' if lang == 'zh' else 'Updating task requirements…')
    for ok in (True, False):
        result = {'ok': ok, 'value': 'private question'}
        frame = _tool_result_frame_text({'id': 'retrieval-call', 'name': 'intentwrite', 'result': result}, lang, value)
        preview, raw = _preview_and_payload(frame, 'trp', 'tool_result')
        assert raw['result'] == result
        assert preview == (('已更新任务要求。' if ok else '未能更新任务要求。') if lang == 'zh'
                           else ('Task requirements updated.' if ok else 'Could not update task requirements.'))
