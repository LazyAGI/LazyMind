"""Manuscript recovery through the native and external paper tool contracts."""
import base64
import hashlib
import json
from dataclasses import asdict, replace
from types import SimpleNamespace

import pytest

from lazymind.chat.workflow import external_tools as gateway
from lazymind.document_tools.paper import agent_tools as tools
from lazymind.document_tools.paper.workflow import pool_from_business
from test_paper_host_sources import package_request


def test_failed_third_chapter_resumes_with_the_original_markdown(monkeypatch, tmp_path):
    monkeypatch.setenv('LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN', 'test')
    outline = '# 论文\n## 摘要\n## 方法\n## 结果'
    pool = pool_from_business({'topic': '论文', 'outline': outline})
    ctx = tools.PaperContext('run', 'first', 'revision', 'write_document', {}, {'seed_pool': pool},
                             available_tools=['paper_save_section'])
    chapters = ['## 摘要\n\n原文  \n换行。', '## 方法\n\n保留方法。', '## 结果\n\n实际结果。']
    rows = []

    def data(_ctx, _name, arguments):
        if 'markdown' in arguments:
            row = {**arguments, 'sha256': hashlib.sha256(arguments['markdown'].encode()).hexdigest()}
            rows.append(row)
            return {'section_id': row['section_id'], 'sha256': row['sha256']}
        return [dict(row) if arguments['include_text'] else {k: v for k, v in row.items() if k != 'markdown'}
                for row in rows]

    monkeypatch.setattr(tools, '_paper_data_call', data)
    inputs = tmp_path / 'pool.json'
    inputs.write_text(json.dumps(pool))
    identity = asdict(ctx)
    identity.pop('values')
    native = SimpleNamespace(params={'_paper_execution': identity, 'remote_inputs': {'seed_pool': str(inputs)}},
                             emit=lambda event: None)
    monkeypatch.setattr('lazymind.chat.engine.subagent.context.require_context', lambda: native)
    for section_id, markdown in enumerate(chapters[:2], 1):
        tools.paper_save_section(section_id, markdown)

    retry = replace(ctx, attempt_id='replacement', lease_hash='new lease')
    package = package_request(retry)

    def external(name, args):
        return gateway.call_external_tool(gateway.ExternalToolCallRequest(
            **package, trusted_context=asdict(retry), tool_name=name, arguments=args))['result']

    with pytest.raises(gateway.ExternalToolError, match='尚有未完成'):
        external('paper_prepare_candidate', {'output': {}, 'receipts': []})
    plan = external('paper_prepare_inputs', {})['draft_sections']['chapters']
    assert [(item['section_id'], item['status']) for item in plan] == [(1, 'completed'), (2, 'completed'), (3, 'pending')]
    assert external('paper_read_material', {'material_id': plan[0]['material_id']})['text'] == chapters[0]
    external('paper_save_section', {'section_id': 3, 'markdown': chapters[2]})

    bundle = external('paper_prepare_candidate', {'output': {}, 'receipts': []})
    article = next(a for a in bundle['artifacts'] if a['slot'] == 'write_document_document')
    assert base64.b64decode(article['value']['content_base64']) == '\n\n'.join(['# 论文', *chapters]).encode()
