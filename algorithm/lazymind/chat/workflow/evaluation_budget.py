"""One wall-clock budget for evidence preparation and evaluator model calls."""
from contextlib import contextmanager
from contextvars import ContextVar
from time import monotonic


class EvaluationTimeout(TimeoutError):
    pass


_deadline = ContextVar('workflow_evaluation_deadline', default=None)


@contextmanager
def evaluation_budget(seconds: float):
    token = _deadline.set(monotonic() + seconds)
    try:
        yield
    finally:
        _deadline.reset(token)


def remaining_seconds(limit: float) -> float:
    deadline = _deadline.get()
    remaining = min(limit, deadline - monotonic()) if deadline is not None else limit
    if remaining <= 0:
        raise EvaluationTimeout('Workflow evaluation exceeded its evidence/model budget')
    return remaining


def model_call_options() -> dict:
    from lazyllm.module.llms.onlinemodule.base.model_request import ModelCallControl

    # The transport deadline covers retries and fallback providers, not just
    # each socket read. A corrective response shares the original budget.
    timeout = remaining_seconds(180)
    return {'timeout': timeout, 'call_control': ModelCallControl(deadline=monotonic() + timeout)}
