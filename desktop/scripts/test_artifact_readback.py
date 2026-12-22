"""Failure paths at the boundary between HTTP streaming and publication."""
import hashlib
import importlib.util
import io
from pathlib import Path
import runpy
import tempfile
import threading
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from urllib.error import HTTPError

transport = runpy.run_path(str(Path(__file__).with_name('test_update_publication_transport.py')))
spec = importlib.util.spec_from_file_location('component', Path(__file__).with_name('verify-python-components.py'))
component = importlib.util.module_from_spec(spec)
spec.loader.exec_module(component)


class InterruptedReadTests(unittest.TestCase):
    def setUp(self):
        self.http = transport['RangeReadbackTests']()
        self.http.setUp()
        self.addCleanup(self.http.doCleanups)

    def test_timeout_then_missing_does_not_overwrite_existing_package(self):
        for mode in ('', 'ignore'):
            with self.subTest(mode=mode):
                self.http.fault = mode
                f, path = self.http.publication(windows=True, existing=True)
                fetch = f.fetch
                attempts = []

                def interrupt(request):
                    if getattr(request, 'full_url', '') == f.base + path:
                        attempts.append(request)
                        if len(attempts) > 1:
                            raise HTTPError(request.full_url, 404, 'missing', {}, None)
                        stream = fetch(request)
                        stream.read1 = Mock(side_effect=[b'x', TimeoutError()])
                        return stream
                    return fetch(request)

                f.fetch = interrupt
                with patch('time.sleep'), self.assertRaises((ValueError, OSError)):
                    f.publish('absent', release_metadata=True)
                self.assertTrue(attempts)
                self.assertFalse(any(action == 'upload' for action, _, _ in f.events))

    def test_slow_primary_is_abandoned_during_first_or_parallel_reads(self):
        data = self.http.body
        entry = dict(url='https://ms.invalid/rag.zip', fallbackUrl='https://mirror.invalid/rag.zip',
                     filename='rag.zip', sizeBytes=len(data), sha256=hashlib.sha256(data).hexdigest())
        for first in (True, False):
            with self.subTest(first=first):
                ticks = []
                lock = threading.Lock()

                def fetch(request, **kwargs):
                    if request.full_url == entry['fallbackUrl']:
                        self.assertTrue(15 <= len(ticks) <= 40, len(ticks))
                        stream = io.BytesIO(data)
                        stream.status = 200
                        return stream
                    self.http.fault = 'slow'
                    response = self.http.serve(request)
                    if first or not request.get_header('Range').startswith('bytes=0-'):
                        def slow(limit):
                            with lock:
                                ticks.append(1)
                            return response.read(min(limit, 8192))
                        response.read1 = slow
                    return response

                with tempfile.TemporaryDirectory() as temp, patch.object(component, 'time',
                        SimpleNamespace(monotonic=lambda: len(ticks))), patch.object(component, 'build_opener',
                        return_value=SimpleNamespace(open=fetch)):
                    result = component.acquire_bundle(entry, Path(temp), None)
                    self.assertTrue(ticks)
                    self.assertEqual(result.read_bytes(), data)
