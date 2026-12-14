from __future__ import annotations

from datetime import datetime
from pathlib import Path
from threading import Event, Lock
from time import perf_counter
from typing import Any

import lazyllm
from requests import HTTPError
from lazyllm import AutoModel, LOG

from lazymind.common.maintenance import MaintenanceCancelled, check_cancelled
from lazymind.review.traj_to_skill.json_call import ModelJSONError, cancellable_model_calls, check_model_cancelled

from lazymind.common.skill.remote_store import SkillRemoteStore
from lazymind.common.skill.storage_key import parse_skill_key
from lazymind.model_config import inject_model_config
from lazymind.review.skill_organize.config import (
    STAGE_DRAFT,
    STAGE_PLAN,
    STAGE_RESULT,
    STAGE_SOURCE,
    STAGE_SUMMARY,
    STAGE_VALIDATION,
)
from lazymind.review.skill_organize.db import OrganizeSourceChanged, insert_skill_organize_result
from lazymind.review.skill_organize.approval import build_approval_items
from lazymind.review.skill_organize.materializer import materialize_organized_draft
from lazymind.review.skill_organize.metadata_client import load_search_metadata
from lazymind.review.skill_organize.parser import parse_skill_summaries
from lazymind.review.skill_organize.planner import build_organize_plan
from lazymind.review.skill_organize.reports import write_stage_file
from lazymind.review.skill_organize.schemas import (
    SkillFsDraft,
    SkillOrganizeRequest,
    SkillOrganizeResult,
    SourceSkill,
)
from lazymind.review.skill_organize.validator import validate_fs_draft, validate_source_skills

_MISSING = object()
ORG_STAGE_PLAN = 'organize_plan'
ORG_STAGE_DRAFT = 'organize_draft'
ORG_STAGE_APPLY = 'organize_apply'
_cancel_events: dict[tuple[str, str], Event] = {}
_cancel_guard = Lock()


class SkillOrganizeCancelled(MaintenanceCancelled):
    pass


class SkillOrganizeWorkerUnavailable(RuntimeError):
    category = 'worker_unavailable'


def arm_skill_organize_cancel(requestid: str, *, user_id: str = '') -> Event:
    with _cancel_guard:
        event = Event()
        _cancel_events[(user_id, str(requestid))] = event
        return event


def cancel_skill_organize(requestid: str, *, user_id: str = '') -> bool:
    with _cancel_guard:
        event = _cancel_events.get((user_id, str(requestid)))
    if event is None:
        return False
    event.set()
    return True


def disarm_skill_organize_cancel(requestid: str, event: Event | None = None, *, user_id: str = '') -> None:
    with _cancel_guard:
        key = (user_id, str(requestid))
        if event is None or _cancel_events.get(key) is event:
            _cancel_events.pop(key, None)


def _ensure_skill_organize_not_cancelled(requestid: str) -> None:
    check_model_cancelled()
    try:
        check_cancelled()
    except MaintenanceCancelled as exc:
        raise SkillOrganizeCancelled('Skill organize was cancelled.') from exc
    with _cancel_guard:
        event = _cancel_events.get(('', str(requestid)))
    if event is not None and event.is_set():
        raise SkillOrganizeCancelled('Skill organize was cancelled.')


def _with_evolution_or_chat_llm(model_configs: dict[str, Any] | None) -> dict[str, Any]:
    from lazymind.model_config import prefer_evolution_or_chat_llm

    configs = prefer_evolution_or_chat_llm(model_configs)
    if not configs.get('llm'):
        LOG.warning(f'[SkillOrganize] model_config roles={sorted(configs)} missing usable llm')
    return configs


def record_skill_organize_pending(request: SkillOrganizeRequest, taskid: str) -> int:
    work_dir = _resolve_artifact_dir(request.artifact_dir)
    artifact_dir = str(work_dir / taskid) if work_dir is not None else ''
    now = datetime.now()
    pending_result = {
        'kind': 'skill_organize',
        'mode': request.mode,
        'requestid': request.requestid,
        'taskid': taskid,
        'userid': request.user_id,
        'status': 'pending',
        'skills': request.skills,
        'artifact_dir': artifact_dir,
        'started_at': now.isoformat(),
        'duration_ms': 0,
        'created_at': now.isoformat(),
    }
    return insert_skill_organize_result(
        record_id=taskid,
        requestid=request.requestid,
        user_id=request.user_id,
        organize_result=pending_result,
    )


def record_skill_organize_failed(request: SkillOrganizeRequest, taskid: str, error: str | Exception) -> int:
    work_dir = _resolve_artifact_dir(request.artifact_dir)
    artifact_dir = str(work_dir / taskid) if work_dir is not None else ''
    now = datetime.now()
    cancelled = isinstance(error, MaintenanceCancelled)
    category = 'cancelled' if cancelled else getattr(error, 'category', 'internal')
    failed_result = {
        'kind': 'skill_organize',
        'mode': request.mode,
        'requestid': request.requestid,
        'taskid': taskid,
        'userid': request.user_id,
        'status': 'cancelled' if cancelled else 'failed',
        'skills': request.skills,
        'error': str(error),
        'error_code': 'skill_organize_' + category if category != 'internal' else 'skill_organize_failed',
        'error_category': category,
        'artifact_dir': artifact_dir,
        'started_at': now.isoformat(),
        'duration_ms': 0,
        'created_at': now.isoformat(),
    }
    return insert_skill_organize_result(
        record_id=taskid,
        requestid=request.requestid,
        user_id=request.user_id,
        organize_result=failed_result,
    )


def record_skill_organize_stage(
    request: SkillOrganizeRequest,
    taskid: str,
    stage: str,
    *,
    started_at: datetime | None = None,
    duration_ms: int = 0,
    extra: dict[str, Any] | None = None,
) -> int:
    work_dir = _resolve_artifact_dir(request.artifact_dir)
    artifact_dir = str(work_dir / taskid) if work_dir is not None else ''
    now = datetime.now()
    stage_result = {
        'kind': 'skill_organize',
        'mode': request.mode,
        'requestid': request.requestid,
        'taskid': taskid,
        'userid': request.user_id,
        'status': stage,
        'stage': stage,
        'skills': request.skills,
        'artifact_dir': artifact_dir,
        'started_at': (started_at or now).isoformat(),
        'duration_ms': duration_ms,
        'updated_at': now.isoformat(),
    }
    if extra:
        stage_result.update(extra)
    return insert_skill_organize_result(
        record_id=taskid,
        requestid=request.requestid,
        user_id=request.user_id,
        organize_result=stage_result,
    )


def run_skill_organize(
    request: SkillOrganizeRequest,
    taskid: str | None = None,
    *,
    remote_store: SkillRemoteStore | None = None,
    cancel_event: Event | None = None,
) -> SkillOrganizeResult:
    resolved_taskid = taskid or build_skill_organize_taskid(request.requestid)
    event_user = request.user_id
    with _cancel_guard:
        event = cancel_event if cancel_event is not None else _cancel_events.get((event_user, request.requestid))
        if event is None:
            event_user = ''
            event = _cancel_events.get((event_user, request.requestid))
    next_cancel_poll = 0.0
    poll_lock = Lock()

    def ensure_active():
        nonlocal next_cancel_poll
        check_cancelled()
        if event is not None and event.is_set():
            raise SkillOrganizeCancelled('Skill organize was cancelled.')
        if cancel_event is not None:
            from lazymind.review.skill_organize.db import is_skill_organize_cancelled
            with poll_lock:
                if perf_counter() >= next_cancel_poll:
                    next_cancel_poll = perf_counter() + 0.25
                    if is_skill_organize_cancelled(request.requestid, request.user_id):
                        event.set()
            if event.is_set():
                raise SkillOrganizeCancelled('Skill organize was cancelled.')

    with lazyllm.new_session(resolved_taskid), cancellable_model_calls(ensure_active, enforce_timeout=True):
        previous_agentic_config = _set_skill_remote_context(request)
        try:
            ensure_active()
            try:
                inject_model_config(_with_evolution_or_chat_llm(request.model_configs))
                llm = AutoModel(model='llm')
            except MaintenanceCancelled:
                raise
            except Exception as exc:
                raise ModelJSONError(f'Model initialization failed: {exc}', category='model_transport') from exc
            return _run_skill_organize(
                request,
                llm,
                taskid=resolved_taskid,
                remote_store=remote_store or SkillRemoteStore(
                    existing_skill_keys=request.skills if request.mode == 'light' else (),
                ),
            )
        except Exception as exc:
            LOG.exception(f'[SkillOrganize] failed to start task={resolved_taskid}: {exc}')
            inserted_count = record_skill_organize_failed(request, resolved_taskid, exc)
            return SkillOrganizeResult(
                success=False, requestid=request.requestid, taskid=resolved_taskid,
                inserted_count=inserted_count, error=str(exc),
            )
        finally:
            disarm_skill_organize_cancel(request.requestid, event, user_id=event_user)
            _restore_agentic_config(previous_agentic_config)


def _run_skill_organize(
    request: SkillOrganizeRequest,
    llm: AutoModel,
    *,
    taskid: str,
    remote_store: SkillRemoteStore,
) -> SkillOrganizeResult:
    work_dir = _resolve_artifact_dir(request.artifact_dir)
    artifact_dir = str(work_dir / taskid) if work_dir is not None else ''
    started_at = datetime.now()
    started_perf = perf_counter()
    current_stage = 'pending'
    try:
        _ensure_skill_organize_not_cancelled(request.requestid)
        source_skills = _load_source_skills(request, remote_store)
        metadata = load_search_metadata([source.key for source in source_skills])
        for source in source_skills:
            source.search_metadata = metadata[source.key]
        validate_source_skills(source_skills, mode=request.mode)
        write_stage_file(work_dir, taskid, STAGE_SOURCE, source_skills)

        summaries = parse_skill_summaries(source_skills)
        write_stage_file(work_dir, taskid, STAGE_SUMMARY, summaries)

        current_stage = ORG_STAGE_PLAN
        _ensure_skill_organize_not_cancelled(request.requestid)
        _record_skill_organize_stage_safely(
            request,
            taskid,
            current_stage,
            started_at,
            started_perf,
            {'source_count': len(source_skills), 'summary_count': len(summaries)},
        )
        plan = build_organize_plan(summaries, source_skills, llm, mode=request.mode)
        write_stage_file(work_dir, taskid, STAGE_PLAN, plan)

        current_stage = ORG_STAGE_DRAFT
        _ensure_skill_organize_not_cancelled(request.requestid)
        _record_skill_organize_stage_safely(
            request,
            taskid,
            current_stage,
            started_at,
            started_perf,
            {'plan_count': len(plan.plans)},
        )
        draft, partials = materialize_organized_draft(plan, source_skills, llm, mode=request.mode)
        write_stage_file(work_dir, taskid, STAGE_DRAFT, draft)

        current_stage = ORG_STAGE_APPLY
        _ensure_skill_organize_not_cancelled(request.requestid)
        _record_skill_organize_stage_safely(
            request,
            taskid,
            current_stage,
            started_at,
            started_perf,
            {
                'delete_count': len(draft.delete_keys),
                'upsert_count': len(draft.upsert_skills),
            },
        )
        fs_apply = _apply_fs_draft(draft, remote_store, source_skills, mode=request.mode)
        fs_apply['approval_items'] = build_approval_items(plan, partials)
        _ensure_skill_organize_not_cancelled(request.requestid)
        write_stage_file(work_dir, taskid, STAGE_VALIDATION, {'status': 'completed', 'fs_apply': fs_apply})

        organize_result = _build_organize_result(
            request=request,
            plan=plan.model_dump(),
            draft=draft.model_dump(),
            fs_apply=fs_apply,
            artifact_dir=artifact_dir,
            taskid=taskid,
            started_at=started_at,
            duration_ms=_duration_ms(started_perf),
        )
        inserted_count = insert_skill_organize_result(
            record_id=taskid,
            requestid=request.requestid,
            user_id=request.user_id,
            organize_result=organize_result,
        )
        if inserted_count == 0:
            raise SkillOrganizeCancelled('Skill organize is no longer active.')
        try:
            write_stage_file(work_dir, taskid, STAGE_RESULT, organize_result)
        except OSError as exc:
            LOG.warning(f'[SkillOrganize] could not write local result artifact task={taskid}: {exc}')
        LOG.info(f'[SkillOrganize] completed request={request.requestid} task={taskid} inserted_count={inserted_count}')
        return SkillOrganizeResult(
            success=True,
            requestid=request.requestid,
            taskid=taskid,
            inserted_count=inserted_count,
            artifact_dir=artifact_dir,
        )
    except Exception as exc:
        cancelled = isinstance(exc, MaintenanceCancelled)
        status = 'cancelled' if cancelled else 'failed'
        category = getattr(exc, 'category', '')
        if cancelled:
            category = 'cancelled'
        elif not category and isinstance(exc, ValueError):
            category = 'invalid_package' if current_stage == 'pending' else 'invalid_plan'
        error_code = 'skill_organize_' + category if category else 'skill_organize_failed'
        LOG.exception(f'[SkillOrganize] failed request={request.requestid} task={taskid}: {exc}')
        error_result = {
            'kind': 'skill_organize',
            'mode': request.mode,
            'requestid': request.requestid,
            'taskid': taskid,
            'userid': request.user_id,
            'status': status,
            'failed_stage': current_stage,
            'error': str(exc),
            'error_code': error_code,
            'error_category': category or 'internal',
            'skills': list(request.skills),
            'artifact_dir': artifact_dir,
            'started_at': started_at.isoformat(),
            'duration_ms': _duration_ms(started_perf),
            'created_at': datetime.now().isoformat(),
        }
        inserted_count = 0
        try:
            inserted_count = insert_skill_organize_result(
                record_id=taskid,
                requestid=request.requestid,
                user_id=request.user_id,
                organize_result=error_result,
            )
        except Exception as insert_exc:
            LOG.exception(f'[SkillOrganize] failed to insert failed run stats: {insert_exc}')
        try:
            write_stage_file(work_dir, taskid, STAGE_RESULT, error_result)
        except OSError as artifact_error:
            LOG.warning(f'[SkillOrganize] could not write local error artifact task={taskid}: {artifact_error}')
        return SkillOrganizeResult(
            success=False,
            requestid=request.requestid,
            taskid=taskid,
            inserted_count=inserted_count,
            artifact_dir=artifact_dir,
            error=str(exc),
        )


def _record_skill_organize_stage_safely(
    request: SkillOrganizeRequest,
    taskid: str,
    stage: str,
    started_at: datetime,
    started_perf: float,
    extra: dict[str, Any] | None = None,
) -> None:
    try:
        record_skill_organize_stage(
            request,
            taskid,
            stage,
            started_at=started_at,
            duration_ms=_duration_ms(started_perf),
            extra=extra,
        )
    except Exception as exc:
        LOG.exception(f'[SkillOrganize] failed to update stage={stage} task={taskid}: {exc}')


def _build_organize_result(
    *,
    request: SkillOrganizeRequest,
    plan: dict[str, Any],
    draft: dict[str, Any],
    fs_apply: dict[str, Any],
    artifact_dir: str,
    taskid: str,
    started_at: datetime,
    duration_ms: int,
) -> dict[str, Any]:
    return {
        'kind': 'skill_organize',
        'mode': request.mode,
        'requestid': request.requestid,
        'taskid': taskid,
        'userid': request.user_id,
        'status': 'completed' if fs_apply['approval_items'] else 'skipped',
        **({} if fs_apply['approval_items'] else {'error_code': 'skill_organize_no_changes'}),
        'plans': plan.get('plans', []),
        'fs_draft': {
            'delete_keys': draft.get('delete_keys', []),
            'upsert_keys': [
                item.get('target_key')
                for item in draft.get('upsert_skills', [])
                if isinstance(item, dict)
            ],
        },
        'fs_apply': fs_apply,
        'artifact_dir': artifact_dir,
        'started_at': started_at.isoformat(),
        'duration_ms': duration_ms,
        'created_at': datetime.now().isoformat(),
    }


def _list_organize_source_files(store: SkillRemoteStore, category: str, name: str) -> dict[str, str]:
    try:
        return store.list_files(category, name)
    except (FileNotFoundError, KeyError) as exc:
        raise OrganizeSourceChanged(f'Skill package {category}/{name} no longer exists.') from exc
    except (HTTPError, RuntimeError) as exc:
        http_error = exc if isinstance(exc, HTTPError) else exc.__cause__
        response = http_error.response if isinstance(http_error, HTTPError) else None
        if response is not None and response.status_code == 404:
            raise OrganizeSourceChanged(f'Skill package {category}/{name} changed during organization.') from exc
        raise


def _load_source_skills(request: SkillOrganizeRequest, store: SkillRemoteStore) -> list[SourceSkill]:
    result: list[SourceSkill] = []
    for item in request.skills:
        category, name = parse_skill_key(item)
        files = _list_organize_source_files(store, category, name)
        content = files.get('SKILL.md')
        if not isinstance(content, str) or not content.strip():
            if not store.fs.exists(store.package_dir(category, name)):
                raise OrganizeSourceChanged(f'Skill package {category}/{name} no longer exists.')
            files_preview = ', '.join(sorted(files)[:12]) or '(no files)'
            raise ValueError(
                f'Skill package {category}/{name} is missing SKILL.md at its package root '
                f'(relative_root={category}/{name}). Files seen: {files_preview}. '
                'Re-import the directory that contains SKILL.md, or use the skill subdirectory link.'
            )
        result.append(SourceSkill(
            key=f'{category}/{name}',
            category=category,
            name=name,
            content=content,
        ))
    return result


def _apply_fs_draft(
    draft: SkillFsDraft, store: SkillRemoteStore, source_skills: list[SourceSkill], *, mode: str = 'light',
) -> dict:
    """Validate a generated draft without changing official skills.

    Rename, deletion, file replacement, and search metadata stay pending until
    the user accepts the corresponding plan item.
    """
    validate_fs_draft(draft, source_skills, mode=mode)
    source_by_key = {item.key: item for item in source_skills}
    upserted_keys: list[str] = []
    deleted_keys: list[str] = []

    for item in draft.upsert_skills:
        check_model_cancelled()
        source_category, source_name = parse_skill_key(item.source_key)
        target_storage_category, target_name = parse_skill_key(item.target_key)
        source_dir = store.package_dir(source_category, source_name)
        if not store.fs.exists(source_dir):
            raise OrganizeSourceChanged(f'Skill package {item.source_key} no longer exists.')
        if item.source_key == item.target_key:
            before = _list_organize_source_files(store, source_category, source_name)
            if mode == 'light' and before.get('SKILL.md') != source_by_key[item.source_key].content:
                raise ValueError('light organization source changed during planning; retry organization')
        else:
            target_dir = store.package_dir(target_storage_category, target_name)
            if store.fs.exists(target_dir):
                raise FileExistsError(f'Skill package {item.target_key} already exists.')
        upserted_keys.append(item.target_key)

    for key in draft.delete_keys:
        check_model_cancelled()
        category, name = parse_skill_key(key)
        if key not in source_by_key:
            raise ValueError(f'cannot delete unknown source skill {key!r}')
        if not store.fs.exists(store.package_dir(category, name)):
            raise OrganizeSourceChanged(f'Skill package {key} no longer exists.')
        deleted_keys.append(key)

    return {
        'staged': True,
        'deleted_keys': deleted_keys,
        'upserted_keys': upserted_keys,
    }


def _set_skill_remote_context(request: SkillOrganizeRequest) -> object:
    previous = lazyllm.globals['agentic_config'] if 'agentic_config' in lazyllm.globals else _MISSING
    current = previous if isinstance(previous, dict) else {}
    lazyllm.globals['agentic_config'] = {
        **current,
        'user_id': request.user_id,
        'task_id': request.requestid,
        'session_id': request.requestid,
    }
    return previous


def _restore_agentic_config(previous: object) -> None:
    if previous is _MISSING:
        lazyllm.globals.pop('agentic_config', None)
    else:
        lazyllm.globals['agentic_config'] = previous


def build_skill_organize_taskid(requestid: str) -> str:
    return f'{requestid}_{datetime.now().strftime("%Y%m%d%H%M%S%f")}'


def _duration_ms(started_perf: float) -> int:
    return max(0, int((perf_counter() - started_perf) * 1000))


def _resolve_artifact_dir(artifact_dir: str | Path | None) -> Path | None:
    if artifact_dir is None or (isinstance(artifact_dir, str) and not artifact_dir.strip()):
        return None
    return Path(artifact_dir)
