from __future__ import annotations

import json

import pytest
from sqlalchemy import create_engine, text

from lazymind.review.skill_organize import db


@pytest.fixture
def core_db(tmp_path, monkeypatch):
    engine = create_engine(f'sqlite:///{tmp_path / "core.sqlite"}')
    with engine.begin() as conn:
        conn.exec_driver_sql("""CREATE TABLE skill_review_stats (
            id TEXT PRIMARY KEY, requestid TEXT, userid TEXT, status TEXT, started_at TEXT, duration_ms INTEGER,
            summary TEXT)""")
        conn.exec_driver_sql("""CREATE TABLE resource_update_tasks (
            id TEXT PRIMARY KEY, user_id TEXT, trigger_id TEXT, task_type TEXT, status TEXT, result_id TEXT,
            request_json TEXT, error_code TEXT, error_message TEXT, locked_by TEXT, locked_until DATETIME,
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
