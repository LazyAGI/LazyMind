from __future__ import annotations

import json

import pytest
from sqlalchemy import create_engine, text

from lazymind.review.service import skill_organize as service
from lazymind.review.skill_organize import db
from lazymind.review.skill_organize.schemas import SkillOrganizeRequest
from test_skill_organize_category import _FakeStore


@pytest.fixture
def core_db(tmp_path, monkeypatch):
    engine = create_engine(f'sqlite:///{tmp_path / "core.sqlite"}')
    with engine.begin() as conn:
        conn.exec_driver_sql("""CREATE TABLE skill_review_stats (
            id TEXT PRIMARY KEY, requestid TEXT, userid TEXT, status TEXT, started_at TEXT, duration_ms INTEGER,
            summary TEXT)""")
        conn.exec_driver_sql("""CREATE TABLE resource_update_tasks (
            id TEXT PRIMARY KEY, user_id TEXT, trigger_id TEXT, task_type TEXT, status TEXT, result_id TEXT,
            request_json JSON, error_code TEXT, error_message TEXT, locked_by TEXT, locked_until DATETIME,
            finished_at DATETIME, updated_at DATETIME)""")
        conn.exec_driver_sql("""CREATE TABLE skills (
            id TEXT PRIMARY KEY, owner_user_id TEXT, deleted_at DATETIME)""")
        conn.exec_driver_sql("""INSERT INTO skills VALUES ('source', 'u', NULL)""")
        conn.execute(text("""INSERT INTO resource_update_tasks
            (id, user_id, trigger_id, task_type, status, request_json, locked_by, locked_until)
            VALUES ('reservation', 'u', 'skill_organize:u:org_example', 'organize_skill', 'running',
            :request, 'skill-organize-staged', '2099-01-01 00:00:00')"""), {
                'request': json.dumps({'skill_ids': ['source']}),
            })
    monkeypatch.setattr(db, '_get_app_conn', lambda: engine)
    yield engine
    engine.dispose()


def save(status, record_id='worker', **summary):
    return db.insert_skill_organize_result(record_id=record_id, requestid='org_example', user_id='u',
                                           organize_result={'status': status, **summary})


def state(engine):
    with engine.connect() as conn:
        result = conn.exec_driver_sql("SELECT status, result_id, error_code FROM resource_update_tasks").one()
        stats = conn.exec_driver_sql("SELECT id, status, summary FROM skill_review_stats ORDER BY id").all()
    return result, [(id_, status, json.loads(summary)) for id_, status, summary in stats]


@pytest.mark.parametrize('outcome', ['completed', 'skipped', 'failed'])
def test_desktop_multi_skill_optimization_commits_only_valid_proposals(core_db, monkeypatch, outcome):
    skills = ['external/first', 'design/second']
    request = SkillOrganizeRequest(requestid='org_example', user_id='u', skills=skills, mode='light')
    # Core's SQLite driver binds Go json.RawMessage as a BLOB, even in a JSON column.
    payload = json.dumps({'skills': [f'skills/{key}' for key in skills], 'skill_ids': ['source', 'other']})
    with core_db.begin() as conn:
        conn.exec_driver_sql("INSERT INTO skills VALUES ('other', 'u', NULL)")
        conn.exec_driver_sql('UPDATE resource_update_tasks SET request_json = ?', (payload.encode(),))
        assert conn.exec_driver_sql('SELECT typeof(request_json) FROM resource_update_tasks').scalar() == 'blob'

    packages = {
        (category, name): {'SKILL.md': f'---\nname: {name}\ndescription: Before.\n---\nSteps.'}
        for category, name in (key.split('/') for key in skills)
    }
    store = _FakeStore(packages)
    monkeypatch.setattr(service, 'load_search_metadata', lambda keys: {key: {} for key in keys})

    def model(*_args, **_kwargs):
        if outcome == 'failed':
            with core_db.begin() as conn:
                conn.exec_driver_sql("UPDATE skills SET deleted_at = CURRENT_TIMESTAMP WHERE id = 'other'")
        return {'plans': [] if outcome == 'skipped' else [
            dict(type='refactor', source_keys=[key], target_name=key.split('/')[1],
                 target_description='优化后的描述', step_handling_policy='keep_steps', reason='Clarify')
            for key in skills
        ]}

    assert service.record_skill_organize_pending(request, 'worker') == 1
    result = service._run_skill_organize(request, model, taskid='worker', remote_store=store)
    task, stats = state(core_db)
    assert result.success == (outcome != 'failed')
    assert len(stats) == 1 and stats[0][:2] == ('worker', outcome)
    summary = stats[0][2]
    assert store.packages == packages
    if outcome == 'failed':
        assert task == ('failed', 'worker', 'skill_organize_source_changed')
        assert 'fs_apply' not in summary
    elif outcome == 'skipped':
        assert task == ('skipped', 'worker', 'skill_organize_no_changes')
        assert summary['fs_apply']['approval_items'] == []
    else:
        assert task == ('done', 'worker', '')
        items = summary['fs_apply']['approval_items']
        assert [item['source_keys'] for item in items] == [[key] for key in skills]
        assert all('优化后的描述' in item['content'] for item in items)


@pytest.mark.parametrize(('run_status', 'task_status', 'code'), [
    ('completed', 'done', ''),
    ('skipped', 'skipped', 'skill_organize_no_changes'),
    ('failed', 'failed', 'skill_organize_model_timeout'),
])
def test_terminal_stats_and_core_task_commit_together(core_db, run_status, task_status, code):
    assert save('pending') == 1
    assert save(run_status, error_code=code) == 1
    task, stats = state(core_db)
    assert task == (task_status, 'worker', code)
    assert [(id_, status) for id_, status, _ in stats] == [('worker', run_status)]
    assert save('organize_draft', record_id='other-worker') == 0
    assert state(core_db) == (task, stats)


def test_old_worker_cannot_publish_after_core_has_failed_the_reservation(core_db):
    assert save('pending') == 1
    with core_db.begin() as conn:
        conn.exec_driver_sql("UPDATE resource_update_tasks SET status = 'failed', error_code = 'skill_organize_call_failed'")
    assert save('completed', fs_apply={'approval_items': [{'id': 'late'}]}) == 0
    task, stats = state(core_db)
    assert task.status == 'failed'
    assert stats[0][1] == 'pending'


def test_deleted_source_cannot_appear_in_a_new_approval_batch(core_db):
    assert save('pending') == 1
    with core_db.begin() as conn:
        conn.exec_driver_sql("UPDATE skills SET deleted_at = CURRENT_TIMESTAMP WHERE id = 'source'")
    with pytest.raises(db.OrganizeSourceChanged):
        save('completed', fs_apply={'approval_items': [{'id': 'refactor'}]})
    task, stats = state(core_db)
    assert task.status == 'running'
    assert stats[0][1] == 'pending'
    assert 'fs_apply' not in stats[0][2]


@pytest.mark.parametrize('payload', [b'{', b'[]', b'{}', b'{"skill_ids":[]}', b'{"skill_ids":[null]}'])
def test_corrupt_staged_selection_cannot_bypass_source_check(core_db, payload):
    assert save('pending') == 1
    with core_db.begin() as conn:
        conn.exec_driver_sql('UPDATE resource_update_tasks SET request_json = ?', (payload,))
    with pytest.raises(db.OrganizeSourceChanged):
        save('completed', fs_apply={'approval_items': [{'id': 'refactor'}]})
    task, stats = state(core_db)
    assert task.status == 'running'
    assert stats[0][1] == 'pending'


def test_already_decoded_postgres_selection_still_checks_owner(core_db):
    with core_db.begin() as conn:
        db._assert_sources_still_exist(conn, 'u', {'skill_ids': ['source']})
        with pytest.raises(db.OrganizeSourceChanged):
            db._assert_sources_still_exist(conn, 'other', {'skill_ids': ['source']})
