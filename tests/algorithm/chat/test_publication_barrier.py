import threading
from concurrent.futures import ThreadPoolExecutor

import pytest

from lazymind.chat.workflow.publication_barrier import PublicationBarrier


def test_read_waits_for_commit_not_emit_and_flushes_pending_batch():
    fence = PublicationBarrier(threading.Event())
    fence.emitted('pages', 1)
    flushed = threading.Event()
    with ThreadPoolExecutor() as pool:
        read = pool.submit(fence.wait, flushed.set)
        assert flushed.wait(1)
        assert not read.done()
        fence.committed('pages', 1)
        read.result(timeout=1)
    fence.wait(lambda: pytest.fail('nothing pending'))


@pytest.mark.parametrize('end', ['cancel', 'close', 'timeout'])
def test_unconfirmed_publication_never_returns_success(end):
    cancelled = threading.Event()
    fence = PublicationBarrier(cancelled)
    fence.emitted('pages', 1)
    if end == 'cancel':
        cancelled.set()
    elif end == 'close':
        fence.close()
    with pytest.raises((RuntimeError, TimeoutError)):
        fence.wait(lambda: None, timeout=.01)
