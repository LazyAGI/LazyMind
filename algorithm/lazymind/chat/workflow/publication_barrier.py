"""Read-after-write ordering between tool threads and the fenced artifact sink."""
import threading
import time


class PublicationBarrier:
    def __init__(self, cancelled):
        self._condition = threading.Condition()
        self._pending = set()
        self._closed = False
        self._cancelled = cancelled

    def emitted(self, slot, seq):
        with self._condition:
            self._pending.add((slot, seq))

    def committed(self, slot, seq):
        with self._condition:
            self._pending.discard((slot, seq))
            self._condition.notify_all()

    def wait(self, flush, timeout=120):
        deadline = time.monotonic() + timeout
        with self._condition:
            if not self._pending:
                return
            # End the current publication batch so the independent verifier can
            # finish it while this tool waits for the authoritative sink.
            flush()
            while self._pending:
                if self._closed or self._cancelled.is_set():
                    raise RuntimeError('Artifact publication interrupted before read')
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError('Artifact publication was not confirmed before read')
                self._condition.wait(min(remaining, .1))

    def close(self):
        with self._condition:
            self._closed = True
            self._condition.notify_all()
