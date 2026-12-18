from __future__ import annotations

import json
import threading
from datetime import date, datetime
from decimal import Decimal
from typing import Any, Optional
from uuid import UUID

from sqlalchemy import bindparam, inspect, text
from sqlalchemy.engine import Connection, Engine

from lazymind.common.database.postgres import (
    create_database_engine,
    normalize_postgres_sqlalchemy_url,
    sqlalchemy_engine_options,
)
from lazymind.config import config as _cfg
from lazymind.review.traj_to_skill.db import SKILL_REVIEW_RUN_STATS_TABLE

_DB_URL_ENV = 'LAZYMIND_DATABASE_URL'
_CORE_DB_URL_ENV = 'LAZYMIND_CORE_DATABASE_URL'
_DB_ENV_HINT = f'{_CORE_DB_URL_ENV} or {_DB_URL_ENV}'
_engine_cache: dict[str, Engine] = {}
_engine_cache_lock = threading.Lock()


class OrganizeSourceChanged(ValueError):
    category = 'source_changed'


class OrganizeWorkerTimeout(RuntimeError):
    category = 'worker_timeout'


_STAGED_OWNER = 'skill-organize-staged'
_TERMINAL_TASK_STATUS = {'completed': 'done', 'failed': 'failed', 'skipped': 'skipped', 'cancelled': 'skipped'}


def insert_skill_organize_result(
    *,
    record_id: str,
    requestid: str,
    user_id: str,
    organize_result: dict[str, Any],
) -> int:
    summary = json.dumps(_jsonable_value(organize_result), ensure_ascii=False)
    status = str(organize_result.get('status') or 'completed').strip()
    if not status:
        status = 'completed'
    engine = _get_app_conn()
    summary_value = _summary_value_sql(engine)
    with engine.begin() as conn:
        reservation = _lock_reservation(conn, user_id, requestid)
        if reservation and (reservation.status != 'running' or reservation.result_id not in (None, '', record_id)):
            return 0
        staged = reservation is not None and reservation.locked_by == _STAGED_OWNER
        if staged and reservation.expired and status not in ('failed', 'cancelled'):
            raise OrganizeWorkerTimeout('Skill organize exceeded its execution deadline.')
        if staged and status in ('completed', 'skipped'):
            _assert_sources_still_exist(conn, user_id, reservation.request_json)
        result = conn.execute(
            text(
                f"""INSERT INTO {SKILL_REVIEW_RUN_STATS_TABLE}
                       (id, requestid, userid, status, started_at, duration_ms,
                        summary)
                    SELECT :id, :requestid, :userid, :status, :started_at,
                           :duration_ms, {summary_value}
                    WHERE NOT EXISTS (
                        SELECT 1 FROM {SKILL_REVIEW_RUN_STATS_TABLE}
                        WHERE requestid = :requestid AND userid = :userid AND status = 'cancelled'
                    )
                    ON CONFLICT (id) DO UPDATE SET
                       requestid = EXCLUDED.requestid,
                       userid = EXCLUDED.userid,
                       status = EXCLUDED.status,
                       started_at = EXCLUDED.started_at,
                       duration_ms = EXCLUDED.duration_ms,
                       summary = EXCLUDED.summary
                    WHERE {SKILL_REVIEW_RUN_STATS_TABLE}.status NOT IN ('cancelled', 'completed', 'failed', 'skipped')
                        AND {SKILL_REVIEW_RUN_STATS_TABLE}.userid = EXCLUDED.userid
                        AND {SKILL_REVIEW_RUN_STATS_TABLE}.requestid = EXCLUDED.requestid"""
            ),
            {
                'id': record_id,
                'userid': user_id,
                'requestid': requestid,
                'status': status,
                'started_at': organize_result.get('started_at') or organize_result.get('created_at') or None,
                'duration_ms': int(organize_result.get('duration_ms') or 0),
                'summary': summary,
            },
        )
        if result.rowcount and staged:
            _update_reservation(conn, reservation.id, record_id, status, organize_result)
    return result.rowcount


def _lock_reservation(conn: Connection, user_id: str, request_id: str):
    # Older standalone algorithm instances can have a stats database without
    # Core tables. Core-managed requests always share Core's database.
    if not inspect(conn).has_table('resource_update_tasks'):
        return None
    where = "user_id = :user_id AND trigger_id = :trigger_id AND task_type = 'organize_skill'"
    params = {'user_id': user_id, 'trigger_id': f'skill_organize:{user_id}:{request_id}'}
    # SQLite starts a write transaction here. PostgreSQL takes the same row
    # lock as Core's cancellation path before either side touches stats.
    conn.execute(text(f'UPDATE resource_update_tasks SET updated_at = updated_at WHERE {where}'), params)
    return conn.execute(
        text(f'''SELECT id, status, result_id, request_json, locked_by,
                        locked_until <= CURRENT_TIMESTAMP AS expired
                 FROM resource_update_tasks WHERE {where}'''), params,
    ).first()


def _assert_sources_still_exist(conn: Connection, user_id: str, raw_request):
    # Core binds json.RawMessage as a BLOB on desktop SQLite. PostgreSQL
    # normally returns an already-decoded object. Both need the same ID check.
    try:
        request = raw_request if isinstance(raw_request, dict) else json.loads(raw_request)
    except (TypeError, ValueError) as exc:
        raise OrganizeSourceChanged('Cannot verify the selected skills for this task.') from exc
    ids = request.get('skill_ids') if isinstance(request, dict) else None
    if not isinstance(ids, list) or not ids or not all(isinstance(key, str) and key.strip() for key in ids):
        raise OrganizeSourceChanged('Cannot verify the selected skill IDs for this task.')
    skill_ids = set(ids)
    lock = 'FOR UPDATE' if conn.dialect.name == 'postgresql' else ''
    existing = conn.execute(text(
        'SELECT id FROM skills WHERE owner_user_id = :user_id AND deleted_at IS NULL '
        f'AND id IN :skill_ids ORDER BY id {lock}'
    ).bindparams(bindparam('skill_ids', expanding=True)), {'user_id': user_id, 'skill_ids': sorted(skill_ids)}).scalars()
    if set(existing) != skill_ids:
        raise OrganizeSourceChanged('A selected skill was deleted or replaced during organization.')


def _update_reservation(conn: Connection, reservation_id: str, record_id: str, status: str, summary: dict[str, Any]):
    task_status = _TERMINAL_TASK_STATUS.get(status)
    args = {'id': reservation_id, 'result_id': record_id}
    if task_status is None:
        conn.execute(text(
            'UPDATE resource_update_tasks SET result_id = :result_id, updated_at = CURRENT_TIMESTAMP WHERE id = :id'
        ), args)
        return
    conn.execute(text(
        """UPDATE resource_update_tasks SET status = :status, result_id = :result_id,
               error_code = :error_code, error_message = :error_message,
               locked_by = '', locked_until = NULL, finished_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
           WHERE id = :id"""
    ), {
        **args, 'status': task_status, 'error_code': summary.get('error_code') or '',
        'error_message': summary.get('error') or '',
    })


def is_skill_organize_cancelled(requestid: str, user_id: str) -> bool:
    with _get_app_conn().connect() as conn:
        return conn.execute(text(
            f'SELECT 1 FROM {SKILL_REVIEW_RUN_STATS_TABLE} '
            "WHERE requestid = :requestid AND userid = :userid AND status = 'cancelled' LIMIT 1"
        ), {'requestid': requestid, 'userid': user_id}).first() is not None


def _summary_value_sql(engine: Engine) -> str:
    if engine.dialect.name == 'postgresql':
        return 'CAST(:summary AS JSONB)'
    return ':summary'


def _get_app_conn() -> Engine:
    core_db_url = _get_core_db_url()
    if core_db_url:
        return _get_engine(core_db_url)
    db_url = _get_db_url()
    if db_url:
        return _get_engine(db_url)
    raise RuntimeError(f'[SkillOrganize] {_DB_ENV_HINT} is not set; cannot connect to app database.')


def _get_db_url() -> Optional[str]:
    value = _cfg['database_url']
    return value if value and value.strip() else None


def _get_core_db_url() -> Optional[str]:
    value = _cfg['core_database_url']
    return value if value and value.strip() else None


def _get_engine(url: str) -> Engine:
    engine_url = normalize_postgres_sqlalchemy_url(url)
    engine = _engine_cache.get(engine_url)
    if engine is not None:
        return engine
    with _engine_cache_lock:
        engine = _engine_cache.get(engine_url)
        if engine is None:
            engine = create_database_engine(
                engine_url, future=True, pool_pre_ping=True, **sqlalchemy_engine_options(engine_url),
            )
            _engine_cache[engine_url] = engine
    return engine


def _jsonable_value(value: Any) -> Any:
    if isinstance(value, dict):
        return {key: _jsonable_value(item) for key, item in value.items()}
    if isinstance(value, list):
        return [_jsonable_value(item) for item in value]
    if isinstance(value, (datetime, date)):
        return value.isoformat()
    if isinstance(value, Decimal):
        return float(value)
    if isinstance(value, UUID):
        return str(value)
    return value
