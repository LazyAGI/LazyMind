from __future__ import annotations

import pytest
from pydantic import ValidationError

from lazymind.common.skill.document import parse_skill_document
from lazymind.review.skill_organize.schemas import (
    SkillOrganizeRequest, SkillOrganizePlan, SourceSkill, SkillFsDraft, SkillFsDraftItem,
)
from lazymind.review.skill_organize.validator import validate_plan, validate_fs_draft
from lazymind.review.skill_organize.materializer import materialize_fs_draft
from lazymind.review.service.skill_organize import _apply_fs_draft, _with_evolution_or_chat_llm
from test_skill_organize_category import _FakeStore

CONTENT = '---\nname: demo\ndescription: Before.\nlicense: MIT\n---\n\n## Steps\nRun `scripts/do.py`.  \n'
SOURCE = SourceSkill(key='internal/demo', category='internal', name='demo', content=CONTENT)


def test_with_evolution_or_chat_llm_prefers_evo():
    configs = _with_evolution_or_chat_llm({
        'llm': {'source': 'deepseek', 'model': 'deepseek-v4-flash'},
        'evo_llm': {'source': 'openai', 'model': 'Qwen/Qwen3.8-Flash-Next', 'base_url': 'http://example/v1/'},
    })
    assert configs['llm']['model'] == 'Qwen/Qwen3.8-Flash-Next'
    assert configs['llm']['source'] == 'openai'


def test_with_evolution_or_chat_llm_keeps_chat_when_evo_missing():
    configs = _with_evolution_or_chat_llm({
        'llm': {'source': 'deepseek', 'model': 'deepseek-v4-flash'},
    })
    assert configs['llm']['model'] == 'deepseek-v4-flash'


def test_request_defaults_to_light_and_rejects_unknown_mode():
    args = dict(requestid='org-1', user_id='u', skills=['internal/demo'])
    assert SkillOrganizeRequest(**args).mode == 'light'
    with pytest.raises(ValidationError):
        SkillOrganizeRequest(**args, mode='unsafe')


@pytest.mark.parametrize('kind', ['merge', 'delete_duplicate'])
def test_light_rejects_destructive_plan(kind):
    plan = SkillOrganizePlan(plans=[dict(type=kind, source_keys=[SOURCE.key], reason='overlap')])
    with pytest.raises(ValueError, match='light'):
        validate_plan(plan, [SOURCE], mode='light')


def test_light_materializes_metadata_without_changing_body_or_files(monkeypatch):
    plan = SkillOrganizePlan(plans=[dict(
        type='refactor', source_keys=[SOURCE.key], target_name='demo', target_description='After.',
        target_metadata={'field': 'coding', 'tags': ['python'], 'aliases': ['演示'], 'keywords': ['script']},
        step_handling_policy='keep_steps', reason='Clarify',
    )])
    draft = materialize_fs_draft(plan, [SOURCE], None, mode='light')
    updated = parse_skill_document(draft.upsert_skills[0].content)
    assert updated.body == parse_skill_document(CONTENT).body
    assert updated.metadata['name'] == 'demo'
    assert updated.metadata['license'] == 'MIT'
    assert 'field' not in updated.metadata
    assert 'aliases' not in updated.metadata
    assert draft.upsert_skills[0].search_metadata.field == 'coding'
    assert draft.upsert_skills[0].search_metadata.aliases == ['演示']
    assert updated.metadata['description'] == 'After.'
    files = {'SKILL.md': CONTENT, 'scripts/do.py': 'print(1)\n', 'assets/image.png': b'\xff\x00\xfe'}
    store = _FakeStore({('internal', 'demo'): files})
    result = _apply_fs_draft(draft, store, [SOURCE], mode='light')
    assert result['staged'] is True
    assert result['upserted_keys'] == [SOURCE.key]
    assert store.packages[('internal', 'demo')] == files
    assert not any(call[0] in {'replace_files', 'rename', 'remove'} for call in store.calls)


@pytest.mark.parametrize('change', ['body', 'name', 'license', 'delete'])
def test_light_apply_rejects_untrusted_draft_before_any_write(change):
    updated = CONTENT.replace('Before.', 'After.')
    key = SOURCE.key
    if change == 'body':
        updated += 'New procedure.\n'
    elif change == 'name':
        key = 'internal/renamed'
        updated = updated.replace('name: demo', 'name: renamed')
    elif change == 'license':
        updated = updated.replace('MIT', 'GPL')
    draft = SkillFsDraft(delete_keys=[SOURCE.key]) if change == 'delete' else SkillFsDraft(upsert_skills=[
        SkillFsDraftItem(source_key=SOURCE.key, target_key=key, content=updated),
    ])
    store = _FakeStore({('internal', 'demo'): {'SKILL.md': CONTENT}})
    with pytest.raises(ValueError, match='light'):
        _apply_fs_draft(draft, store, [SOURCE], mode='light')
    assert store.calls == []


def test_deep_preserves_refactor_and_delete_support():
    updated = CONTENT + 'Refactored procedure.\n'
    validate_fs_draft(SkillFsDraft(upsert_skills=[
        SkillFsDraftItem(source_key=SOURCE.key, target_key=SOURCE.key, content=updated),
    ]), [SOURCE], mode='deep')
    validate_fs_draft(SkillFsDraft(delete_keys=[SOURCE.key]), [SOURCE], mode='deep')


def test_light_rejects_a_source_changed_after_planning():
    draft = SkillFsDraft(upsert_skills=[SkillFsDraftItem(
        source_key=SOURCE.key, target_key=SOURCE.key, content=CONTENT.replace('Before.', 'After.'),
    )])
    current = CONTENT + 'User added a step while organization ran.\n'
    store = _FakeStore({('internal', 'demo'): {'SKILL.md': current}})
    with pytest.raises(ValueError, match='source changed'):
        _apply_fs_draft(draft, store, [SOURCE], mode='light')
    assert store.packages[('internal', 'demo')]['SKILL.md'] == current


def test_service_passes_mode_through_every_stage(monkeypatch):
    from lazymind.review.service import skill_organize as service
    recorded = []
    request = SkillOrganizeRequest(requestid='org-1', user_id='u', skills=[SOURCE.key], mode='deep')
    plan = SkillOrganizePlan(plans=[dict(type='keep', source_keys=[SOURCE.key], reason='Already clear')])
    monkeypatch.setattr(service, '_load_source_skills', lambda *_: [SOURCE])
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {'field': 'writing'}})
    monkeypatch.setattr(service, 'write_stage_file', lambda *_: None)
    monkeypatch.setattr(service, '_record_skill_organize_stage_safely', lambda *_: None)
    monkeypatch.setattr(service, 'insert_skill_organize_result', lambda **_: 1)

    def build(*args, mode):
        recorded.append(('plan', mode))
        return plan

    def materialize(*args, mode):
        recorded.append(('draft', mode))
        return SkillFsDraft(), [SkillFsDraft()]

    def apply(*args, mode):
        recorded.append(('apply', mode))
        return {}

    monkeypatch.setattr(service, 'build_organize_plan', build)
    monkeypatch.setattr(service, 'materialize_organized_draft', materialize)
    monkeypatch.setattr(service, '_apply_fs_draft', apply)
    result = service._run_skill_organize(request, None, taskid='task-1', remote_store=None)
    assert result.success
    assert recorded == [('plan', 'deep'), ('draft', 'deep'), ('apply', 'deep')]


def test_apply_validation_failure_is_not_reported_as_invalid_source_package(monkeypatch):
    from lazymind.review.service import skill_organize as service
    captured = {}
    request = SkillOrganizeRequest(requestid='org-apply-invalid', user_id='u', skills=[SOURCE.key])
    plan = SkillOrganizePlan(plans=[dict(type='keep', source_keys=[SOURCE.key], reason='Already clear')])
    monkeypatch.setattr(service, '_load_source_skills', lambda *_: [SOURCE])
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(service, 'write_stage_file', lambda *_: None)
    monkeypatch.setattr(service, '_record_skill_organize_stage_safely', lambda *_: None)
    monkeypatch.setattr(service, 'build_organize_plan', lambda *_args, **_kwargs: plan)
    monkeypatch.setattr(service, 'materialize_organized_draft', lambda *_args, **_kwargs: (SkillFsDraft(), [SkillFsDraft()]))
    monkeypatch.setattr(service, '_apply_fs_draft', lambda *_args, **_kwargs: (_ for _ in ()).throw(
        ValueError('generated draft is inconsistent'),
    ))
    monkeypatch.setattr(service, 'insert_skill_organize_result', lambda **kwargs: captured.update(kwargs) or 1)

    result = service._run_skill_organize(request, None, taskid='task-apply-invalid', remote_store=None)

    assert not result.success
    assert captured['organize_result']['error_code'] == 'skill_organize_invalid_plan'
    assert captured['organize_result']['error_category'] == 'invalid_plan'


def test_light_keeps_imported_frontmatter_but_plans_from_system_metadata():
    from lazymind.review.skill_organize.parser import parse_skill_summary
    content = CONTENT.replace('license: MIT', 'license: MIT\nfield: old-domain\naliases: [original]')
    source = SourceSkill(key=SOURCE.key, category=SOURCE.category, name=SOURCE.name, content=content,
                         search_metadata={'field': 'system-domain', 'aliases': ['UI alias']})
    assert parse_skill_summary(source).search_metadata['aliases'] == ['UI alias']
    plan = SkillOrganizePlan(plans=[dict(
        type='refactor', source_keys=[source.key], target_name='demo',
        target_metadata={'field': 'new-domain', 'aliases': ['new alias']},
        step_handling_policy='keep_steps', reason='Metadata cleanup')])
    draft = materialize_fs_draft(plan, [source], None, mode='light')
    assert draft.upsert_skills[0].content == content
    assert draft.upsert_skills[0].search_metadata.field == 'new-domain'


def test_light_rejects_generated_search_fields_inside_l2():
    content = CONTENT.replace('license: MIT', 'license: MIT\nkeywords: [generated]')
    draft = SkillFsDraft(upsert_skills=[SkillFsDraftItem(
        source_key=SOURCE.key, target_key=SOURCE.key, content=content,
    )])
    with pytest.raises(ValueError, match='light'):
        validate_fs_draft(draft, [SOURCE], mode='light')


def test_deep_materializer_keeps_source_l2_metadata_separate_from_system_updates():
    import json
    content = CONTENT.replace('license: MIT', 'license: MIT\ntags: [imported]')
    source = SourceSkill(key=SOURCE.key, category=SOURCE.category, name=SOURCE.name, content=content)
    plan = SkillOrganizePlan(plans=[dict(
        type='refactor', source_keys=[source.key], target_name='demo', target_description='After.',
        target_metadata={'tags': ['system'], 'keywords': ['new-keyword']},
        step_handling_policy='keep_steps', reason='Clarify',
    )])

    def llm(*args, **kwargs):
        return json.dumps({'content': content.replace('imported', 'system').replace(
            'license: MIT', 'license: MIT\nkeywords: [new-keyword]',
        )})

    draft = materialize_fs_draft(plan, [source], llm, mode='deep')
    document = parse_skill_document(draft.upsert_skills[0].content)
    assert document.metadata['tags'] == ('imported',)
    assert 'keywords' not in document.metadata
    assert draft.upsert_skills[0].search_metadata.tags == ['system']


def test_search_metadata_client_uses_trusted_separate_api(monkeypatch):
    from lazymind.review.skill_organize import metadata_client
    calls = []

    def post(path, payload):
        calls.append((path, payload))
        return {'response': {'data': {'skills': [dict(skill_key=SOURCE.key, field='coding',
                tags=['db'], aliases=['UI alias'], keywords=[])]}}}

    monkeypatch.setattr(metadata_client, 'post_core_api', post)
    loaded = metadata_client.load_search_metadata([SOURCE.key])
    assert loaded[SOURCE.key]['aliases'] == ['UI alias']
    updates = [dict(skill_key=SOURCE.key, field='writing', aliases=[])]
    metadata_client.update_search_metadata(updates)
    assert calls == [('/internal/skills:metadata', {'skill_keys': [SOURCE.key]}),
                     ('/internal/skills:metadata:update', {'updates': updates})]


def test_cancel_before_plan_records_cancelled_summary(monkeypatch):
    from lazymind.review.service import skill_organize as service

    captured = {}
    request = SkillOrganizeRequest(requestid='org-cancel', user_id='u', skills=[SOURCE.key], mode='light')
    service.arm_skill_organize_cancel(request.requestid)
    assert service.cancel_skill_organize(request.requestid)
    monkeypatch.setattr(service, 'write_stage_file', lambda *_args, **_kwargs: None)
    monkeypatch.setattr(service, '_record_skill_organize_stage_safely', lambda *_args, **_kwargs: None)

    def capture(**kwargs):
        captured.update(kwargs)
        return 1

    monkeypatch.setattr(service, 'insert_skill_organize_result', capture)
    result = service._run_skill_organize(request, None, taskid='task-cancel', remote_store=None)
    assert result.success is False
    summary = captured['organize_result']
    assert summary['status'] == 'cancelled'
    assert summary['error_code'] == 'skill_organize_cancelled'
    assert summary['skills'] == [SOURCE.key]


@pytest.mark.parametrize('mode', ['light', 'deep'])
@pytest.mark.parametrize('error,category', [(ConnectionError('connection reset'), 'model_transport'), (TimeoutError('model timeout'), 'model_timeout')])
def test_model_transport_failure_keeps_category_in_organize_stats(monkeypatch, mode, error, category):
    from lazymind.review.service import skill_organize as service
    captured = []
    request = SkillOrganizeRequest(requestid='org_transport', user_id='u', skills=[SOURCE.key], mode=mode)
    monkeypatch.setattr(service, '_load_source_skills', lambda *_: [SOURCE])
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(service, 'insert_skill_organize_result', lambda **kw: captured.append(kw['organize_result']) or 1)

    def llm(*args, **kwargs):
        raise error

    result = service._run_skill_organize(request, llm, taskid='org_transport_run', remote_store=None)
    assert not result.success
    assert captured[-1]['error_code'] == 'skill_organize_' + category
    assert captured[-1]['error_category'] == category


def test_deep_materializer_preserves_transport_category():
    plan = SkillOrganizePlan(plans=[dict(
        type='refactor', source_keys=[SOURCE.key], target_name='demo', target_description='After.',
        step_handling_policy='keep_steps', reason='Clarify',
    )])

    def llm(*args, **kwargs):
        raise TimeoutError('model timed out')

    with pytest.raises(Exception) as caught:
        materialize_fs_draft(plan, [SOURCE], llm, mode='deep', max_retries=1)
    assert getattr(caught.value, 'category', None) == 'model_timeout'


@pytest.mark.parametrize('persisted', [False, True])
def test_cancel_releases_worker_while_model_is_stuck(monkeypatch, persisted):
    from threading import Event
    from concurrent.futures import ThreadPoolExecutor
    from lazymind.review.service import skill_organize as service
    entered, release = Event(), Event()
    db_cancelled = Event()
    captured = []
    request = SkillOrganizeRequest(requestid='org_stuck', user_id='u', skills=[SOURCE.key])

    def llm(*args, **kwargs):
        entered.set()
        release.wait(5)
        return {'plans': [dict(type='keep', source_keys=[SOURCE.key], reason='Clear')]}

    monkeypatch.setattr(service, 'AutoModel', lambda **_: llm)
    monkeypatch.setattr(service, 'inject_model_config', lambda *_: None)
    monkeypatch.setattr(service, '_load_source_skills', lambda *_: [SOURCE])
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(service, 'insert_skill_organize_result', lambda **kw: captured.append(kw['organize_result']) or 1)
    from lazymind.review.skill_organize import db
    monkeypatch.setattr(db, 'is_skill_organize_cancelled', lambda *_: db_cancelled.is_set())
    event = service.arm_skill_organize_cancel(request.requestid)
    with ThreadPoolExecutor(max_workers=1) as executor:
        future = executor.submit(service.run_skill_organize, request, 'org_stuck_run', remote_store=object(), cancel_event=event)
        try:
            assert entered.wait(2)
            if persisted:
                db_cancelled.set()
            else:
                assert service.cancel_skill_organize(request.requestid)
            result = future.result(timeout=1)
            assert not result.success
            assert captured[-1]['status'] == 'cancelled'
            assert executor.submit(lambda: 'next operation').result(timeout=1) == 'next operation'
        finally:
            release.set()


def test_model_initialization_failure_finishes_stats(monkeypatch):
    from lazymind.review.service import skill_organize as service
    request = SkillOrganizeRequest(requestid='org_init', user_id='u', skills=[SOURCE.key])
    recorded = []
    monkeypatch.setattr(service, 'inject_model_config', lambda *_: None)

    def unavailable(**kwargs):
        raise RuntimeError('provider is unavailable')

    monkeypatch.setattr(service, 'AutoModel', unavailable)
    monkeypatch.setattr(service, 'insert_skill_organize_result', lambda **kw: recorded.append(kw['organize_result']) or 1)
    result = service.run_skill_organize(request, 'org_init_run', remote_store=object())
    assert not result.success
    assert recorded[-1]['status'] == 'failed'
    assert recorded[-1]['error_code'] == 'skill_organize_model_transport'


def test_cancelled_pending_submission_does_not_start_worker(monkeypatch):
    import asyncio
    import json
    from lazymind.review.api import skill_organize_routes as routes
    from lazymind.review.service import skill_organize as service
    monkeypatch.setattr(service, 'record_skill_organize_pending', lambda *_: 0)
    monkeypatch.setattr(service, 'run_skill_organize', lambda *_args, **_kwargs: None)
    request = SkillOrganizeRequest(requestid='org_late_pending', user_id='u', skills=[SOURCE.key])
    response = asyncio.run(routes.skill_organize(request))
    assert response.status_code == 409
    assert json.loads(response.body)['data']['status'] == 'cancelled'


def test_approval_items_keep_merge_and_independent_changes_on_plan_items():
    from lazymind.review.skill_organize.approval import build_approval_items
    reading = SourceSkill(key='internal/paper-reading', category='internal', name='paper-reading', content=CONTENT)
    summary = SourceSkill(
        key='internal/paper-summary', category='internal', name='paper-summary',
        content=CONTENT.replace('name: demo', 'name: paper-summary'),
    )
    meeting = SourceSkill(
        key='internal/meeting-notes', category='internal', name='meeting-notes',
        content=CONTENT.replace('name: demo', 'name: meeting-notes'),
    )
    duplicate = SourceSkill(
        key='internal/paper-copy', category='internal', name='paper-copy',
        content=CONTENT.replace('name: demo', 'name: paper-copy'),
    )
    plan = SkillOrganizePlan(plans=[
        dict(type='merge', source_keys=[reading.key, summary.key], target_source_key=reading.key,
             target_name='paper-study', target_description='Merged.',
             step_handling_policy='merge_and_deduplicate_existing_steps', reason='Overlap'),
        dict(type='refactor', source_keys=[meeting.key], target_name='meeting-notes',
             target_description='Clearer.', step_handling_policy='keep_steps', reason='Clarify'),
        dict(type='delete_duplicate', source_keys=[duplicate.key], reason='Duplicate'),
    ])
    merged = CONTENT.replace('name: demo', 'name: paper-study').replace('Before.', 'Merged.')
    meeting_content = meeting.content.replace('Before.', 'Clearer.')
    partials = [
        SkillFsDraft(
            delete_keys=[summary.key],
            upsert_skills=[SkillFsDraftItem(source_key=reading.key, target_key='internal/paper-study', content=merged)],
        ),
        SkillFsDraft(upsert_skills=[SkillFsDraftItem(
            source_key=meeting.key, target_key=meeting.key, content=meeting_content,
        )]),
        SkillFsDraft(delete_keys=[duplicate.key]),
    ]
    items = build_approval_items(plan, partials)
    assert [item['id'] for item in items] == ['0', '1', '2']
    assert items[0]['type'] == 'merge'
    assert items[0]['source_keys'] == [reading.key, summary.key]
    assert items[0]['target_source_key'] == reading.key
    assert items[0]['target_name'] == 'paper-study'
    assert items[0]['delete_keys'] == [summary.key]
    assert items[0]['depends_on'] == []
    assert items[1]['type'] == 'refactor'
    assert items[1]['source_keys'] == [meeting.key]
    assert items[2]['type'] == 'delete_duplicate'
    assert items[2]['delete_keys'] == [duplicate.key]
    assert 'reason' not in items[0]


def test_cancel_events_are_user_scoped():
    from lazymind.review.service import skill_organize as service
    first = service.arm_skill_organize_cancel('org_shared', user_id='first')
    second = service.arm_skill_organize_cancel('org_shared', user_id='second')
    try:
        assert service.cancel_skill_organize('org_shared', user_id='first')
        assert first.is_set()
        assert not second.is_set()
    finally:
        service.disarm_skill_organize_cancel('org_shared', first, user_id='first')
        service.disarm_skill_organize_cancel('org_shared', second, user_id='second')


@pytest.mark.parametrize(('model_output', 'want_status'), [
    ({'plans': []}, 'skipped'),
    ({}, 'failed'),
    ({'plans': [dict(type='keep', source_keys=[SOURCE.key], reason='Already clear')]}, 'skipped'),
])
def test_organize_distinguishes_no_changes_from_incomplete_model_output(monkeypatch, model_output, want_status):
    from lazymind.review.service import skill_organize as service

    summaries = []
    request = SkillOrganizeRequest(requestid='org_outcome', user_id='u', skills=[SOURCE.key])
    store = _FakeStore({('internal', 'demo'): {'SKILL.md': CONTENT}})
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(
        service, 'insert_skill_organize_result', lambda **kw: summaries.append(kw['organize_result']) or 1,
    )

    result = service._run_skill_organize(
        request, lambda *_a, **_kw: model_output, taskid='org_outcome_run', remote_store=store,
    )

    assert summaries[-1]['status'] == want_status
    assert result.success == (want_status == 'skipped')
    if want_status == 'skipped':
        assert summaries[-1]['error_code'] == 'skill_organize_no_changes'
        assert summaries[-1]['fs_apply']['approval_items'] == []
    else:
        assert summaries[-1]['error_code'] == 'skill_organize_model_response'


def test_organize_times_out_even_when_provider_ignores_its_timeout(monkeypatch):
    from threading import Event
    from concurrent.futures import ThreadPoolExecutor
    from lazymind.review.service import skill_organize as service
    from lazymind.review.traj_to_skill import json_call

    release = Event()
    summaries = []
    request = SkillOrganizeRequest(requestid='org_unresponsive', user_id='u', skills=[SOURCE.key])
    monkeypatch.setattr(json_call, 'DEFAULT_LLM_CALL_TIMEOUT_SECONDS', 0.02)
    monkeypatch.setattr(service, 'inject_model_config', lambda *_: None)
    monkeypatch.setattr(service, 'AutoModel', lambda **_: lambda *_a, **_kw: release.wait(5))
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(
        service, 'insert_skill_organize_result', lambda **kw: summaries.append(kw['organize_result']) or 1,
    )
    store = _FakeStore({('internal', 'demo'): {'SKILL.md': CONTENT}})

    with ThreadPoolExecutor(max_workers=1) as executor:
        future = executor.submit(service.run_skill_organize, request, 'org_unresponsive_run', remote_store=store)
        try:
            result = future.result(timeout=1)
            assert not result.success
            assert summaries[-1]['error_code'] == 'skill_organize_model_timeout'
        finally:
            release.set()


@pytest.mark.parametrize('stage', ['pending', 'organize_apply'])
def test_remote_deleted_source_gets_a_persisted_source_changed_error(monkeypatch, stage):
    import requests
    from lazymind.common.integrations.remote_fs import RemoteFS
    from lazymind.common.skill.remote_store import SkillRemoteStore
    from lazymind.review.service import skill_organize as service

    response = requests.Response()
    response.status_code = 404
    response._content = b'{"message":"path does not exist"}'
    fs = RemoteFS(base_url='http://fixture.invalid')
    monkeypatch.setattr(fs, '_raw_request', lambda *_a, **_kw: response)
    summaries = []
    monkeypatch.setattr(
        service, 'insert_skill_organize_result', lambda **kw: summaries.append(kw['organize_result']) or 1,
    )
    request = SkillOrganizeRequest(requestid='org_deleted', user_id='u', skills=[SOURCE.key])

    store = SkillRemoteStore(fs)
    if stage == 'organize_apply':
        monkeypatch.setattr(service, '_load_source_skills', lambda *_: [SOURCE])
        monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
        monkeypatch.setattr(fs, 'exists', lambda _: True)

    def model(*_args, **_kwargs):
        return {'plans': [dict(type='refactor', source_keys=[SOURCE.key], target_name=SOURCE.name,
                               target_description='Refined description.', step_handling_policy='keep_steps',
                               reason='Make the routing boundary clear.')]}

    result = service._run_skill_organize(request, model, taskid='org_deleted_run', remote_store=store)

    assert not result.success
    assert summaries[-1]['error_code'] == 'skill_organize_source_changed'
    assert summaries[-1]['failed_stage'] == stage


def test_error_artifact_write_cannot_replace_the_model_failure(monkeypatch):
    from lazymind.review.service import skill_organize as service

    summaries = []
    monkeypatch.setattr(service, 'load_search_metadata', lambda _: {SOURCE.key: {}})
    monkeypatch.setattr(
        service, 'insert_skill_organize_result', lambda **kw: summaries.append(kw['organize_result']) or 1,
    )
    request = SkillOrganizeRequest(requestid='org_no_artifact', user_id='u', skills=[SOURCE.key])
    store = _FakeStore({('internal', 'demo'): {'SKILL.md': CONTENT}})

    def unavailable(*_a, **_kw):
        raise ConnectionError('provider offline')

    def write_artifact(_base, _task, stage, _value):
        if stage == service.STAGE_RESULT:
            raise OSError('artifact disk full')

    monkeypatch.setattr(service, 'write_stage_file', write_artifact)

    result = service._run_skill_organize(request, unavailable, taskid='org_no_artifact_run', remote_store=store)
    assert not result.success
    assert summaries[-1]['error_code'] == 'skill_organize_model_transport'
    assert summaries[-1]['failed_stage'] == 'organize_plan'


def test_cancelled_executor_future_finishes_the_queued_run(monkeypatch):
    import asyncio
    from lazymind.review.service import skill_organize as service
    from lazymind.review.api import skill_organize_routes as routes

    request = SkillOrganizeRequest(requestid='org_shutdown', user_id='u', skills=[SOURCE.key])
    summaries = []
    monkeypatch.setattr(
        service, 'insert_skill_organize_result', lambda **kw: summaries.append(kw['organize_result']) or 1,
    )

    async def finish_cancelled():
        future = asyncio.get_running_loop().create_future()
        future.cancel()
        routes._log_skill_organize_result(request, 'org_shutdown_worker', future)

    asyncio.run(finish_cancelled())
    assert summaries[-1]['status'] == 'failed'
    assert summaries[-1]['error_code'] == 'skill_organize_worker_unavailable'
