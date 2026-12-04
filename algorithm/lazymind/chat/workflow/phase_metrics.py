"""Content-free timings for Workflow authoring and evaluator boundaries."""
import json
import logging
from contextlib import contextmanager
from time import perf_counter

LOG = logging.getLogger('uvicorn.error.workflow_metrics')


@contextmanager
def workflow_phase(phase: str, **identities):
    started = perf_counter()
    fields = dict(identities)
    succeeded = False
    try:
        yield fields
        succeeded = True
    finally:
        LOG.info('workflow_phase_metrics %s', json.dumps({
            **fields, 'phase': phase, 'elapsed_ms': round((perf_counter() - started) * 1000),
            'succeeded': succeeded,
        }, ensure_ascii=False))
