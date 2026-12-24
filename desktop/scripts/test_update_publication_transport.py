import hashlib
import importlib.util
import io
import json
import os
from email.message import Message
from pathlib import Path
import tempfile
import threading
from types import SimpleNamespace
import unittest
from urllib.error import HTTPError
from urllib.request import Request
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('publisher_transport', Path(__file__).with_name('publish-desktop-update.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class RedirectTests(unittest.TestCase):
    def test_redirects_keep_exact_https_origin_pins(self):
        handler = module.PinnedRedirects(['https://modelscope.cn/', 'https://cdn.example.invalid'])
        request = Request('https://modelscope.cn/datasets/fixture/updates/resolve/master/package.zip')
        allowed = handler.redirect_request(request, None, 302, '', {}, 'https://cdn.example.invalid/file?signature=fixture')
        self.assertEqual(allowed.full_url, 'https://cdn.example.invalid/file?signature=fixture')
        for target in ('http://modelscope.cn/file', 'https://evil.invalid/file',
                       'https://modelscope.cn.evil.invalid/file', 'https://user:secret@modelscope.cn/file'):
            with self.assertRaises(ValueError):
                handler.redirect_request(request, None, 302, '', {}, target)


class PublicationTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        self.repo = 'fixture/updates'
        self.base = f'https://modelscope.cn/datasets/{self.repo}/resolve/master/'
        self.policy_path = 'desktop/policy.json'
        self.previous = b'previous signed policy fixture'
        self.next = b'next signed policy fixture'
        self.remote = {}
        self.events = []
        self.after_upload = None

        release_id = 'macos-v2'
        release = {'releaseId': release_id, 'platform': 'darwin'}
        self.artifacts = {}
        artifact_dir = self.directory / 'build' / release_id
        artifact_dir.mkdir(parents=True)
        for kind, filename, content in (
            ('package', 'package.zip', b'installer bytes'),
            ('feed', 'feed.json', b'{"feed":true}'),
            ('components', 'components.json', b'{"components":[]}'),
        ):
            path = f'desktop/releases/{release_id}/{filename}'
            (artifact_dir / filename).write_bytes(content)
            self.artifacts[path] = content
            release[kind] = {
                'url': self.base + path,
                'size': len(content),
                'sha256': hashlib.sha256(content).hexdigest(),
            }
        self.policies = {
            self.previous: {'policySequence': 1, 'releases': []},
            self.next: {'policySequence': 2, 'releases': [release]},
        }
        self.config_file = self.directory / 'config.json'
        self.config_file.write_text(json.dumps({'policyURL': self.base + self.policy_path}), encoding='utf-8')
        self.policy_file = self.directory / 'policy.json'
        self.policy_file.write_bytes(self.next)

    def fetch(self, url):
        self.assertTrue(url.startswith(self.base))
        path = url.removeprefix(self.base)
        if path not in self.remote:
            raise HTTPError(url, 404, 'fixture file missing', {}, None)
        content = self.remote[path]
        self.events.append(('read', path, content))
        return io.BytesIO(content)

    def upload_file(self, *, repo_id, repo_type, path_or_fileobj, path_in_repo, revision, commit_message):
        self.assertEqual((repo_id, repo_type, revision), (self.repo, 'dataset', 'master'))
        content = Path(path_or_fileobj).read_bytes()
        self.events.append(('upload', path_in_repo, content))
        self.remote[path_in_repo] = content
        if self.after_upload is not None:
            self.after_upload()

    def publish(self, expected_policy_sha256, *, release_metadata=False):
        expected = {} if expected_policy_sha256 is None else {'expected_policy_sha256': expected_policy_sha256}
        module.publish(self.directory, self.policy_file, self.config_file, self.repo,
                       api=SimpleNamespace(upload_file=self.upload_file), fetch=self.fetch,
                       validate=self.policies.__getitem__, release_metadata=release_metadata, **expected)

    def test_matching_remote_state_uploads_exact_artifacts_before_policy(self):
        for previous, expected in (
            (None, 'absent'),
            (self.previous, hashlib.sha256(self.previous).hexdigest()),
            (self.previous, None),
        ):
            with self.subTest(previous=previous, expected=expected):
                self.events.clear()
                self.remote.clear()
                if previous is not None:
                    self.remote[self.policy_path] = previous
                self.publish(expected)
                uploads = [event for event in self.events if event[0] == 'upload']
                self.assertEqual(uploads[-1], ('upload', self.policy_path, self.next))
                self.assertCountEqual(uploads[:-1], [('upload', path, data) for path, data in self.artifacts.items()])
                policy_index = self.events.index(uploads[-1])
                for path, data in self.artifacts.items():
                    self.assertIn(('read', path, data), self.events[:policy_index])
                self.assertIn(('read', self.policy_path, self.next), self.events[policy_index + 1:])

    def test_unexpected_remote_head_is_rejected_before_any_upload(self):
        for before, expected in (
            ({self.policy_path: self.previous}, 'absent'),
            ({self.policy_path: self.previous}, hashlib.sha256(b'a different verified policy').hexdigest()),
            ({}, hashlib.sha256(self.previous).hexdigest()),
        ):
            with self.subTest(before=before, expected=expected):
                self.events.clear()
                self.remote = before.copy()
                with self.assertRaises(ValueError):
                    self.publish(expected)
                self.assertFalse(any(event[0] == 'upload' for event in self.events))
                self.assertEqual(self.remote, before)

    def test_publish_only_to_the_policy_selected_for_this_build(self):
        for selected in ('branches', 'tags'):
            other = 'tags' if selected == 'branches' else 'branches'
            selected_path = f'updates/{selected}/policy.json'
            other_path = f'updates/{other}/policy.json'
            for embedded_path in (selected_path, other_path, f'updates/{selected}/another-policy.json'):
                for initial in (True, False):
                    with self.subTest(selected=selected, embedded=embedded_path, initial=initial):
                        self.events.clear()
                        # Both channels can be absent or have identical prior policy digests.
                        self.remote = {} if initial else dict.fromkeys((selected_path, other_path, embedded_path), self.previous)
                        before = self.remote.copy()
                        expected_hash = 'absent' if initial else hashlib.sha256(self.previous).hexdigest()
                        self.config_file.write_text(json.dumps({'policyURL': self.base + embedded_path}))
                        with patch.dict(os.environ, LAZYMIND_EXPECTED_UPDATE_POLICY_URL=self.base + selected_path):
                            if embedded_path == selected_path:
                                self.publish(expected_hash)
                                self.assertEqual(self.remote[selected_path], self.next)
                                self.assertEqual(self.remote.get(other_path), before.get(other_path))
                            else:
                                with self.assertRaises(ValueError):
                                    self.publish(expected_hash)
                                self.assertEqual(self.remote, before)
                                self.assertFalse(any(event[0] == 'upload' for event in self.events))

    def test_remote_policy_change_after_artifact_upload_blocks_policy_write(self):
        self.remote[self.policy_path] = self.previous
        later_policy = b'policy from a concurrent publisher'

        def concurrent_publish():
            self.remote[self.policy_path] = later_policy

        self.after_upload = concurrent_publish
        with self.assertRaises(ValueError):
            self.publish(hashlib.sha256(self.previous).hexdigest())
        uploaded = [path for action, path, _ in self.events if action == 'upload']
        self.assertTrue(uploaded, 'The remote policy must change during publication')
        self.assertNotIn(self.policy_path, uploaded)
        self.assertEqual(self.remote[self.policy_path], later_policy)


class RangeReadbackTests(unittest.TestCase):
    part = 4 << 20
    body = b''.join(bytes([i]) * (4 << 20) for i in range(6)) + b'last'

    def setUp(self):
        self.seen = []
        self.whole = 0
        self.overlap = threading.Event()
        self.limit = threading.Event()
        self.finished = []
        self.lock = threading.Lock()
        self.active = self.peak = 0
        self.fault = ''

    def serve(self, request, **kwargs):
        # Simulate the long transfer failing while independent shorter reads work.
        if not isinstance(request, Request) or not request.has_header('Range'):
            self.whole += 1
            raise AssertionError('unexpected unbounded package download')
        self.assertEqual(request.get_header('Accept-encoding'), 'identity')
        start, end = map(int, request.get_header('Range').removeprefix('bytes=').split('-'))
        with self.lock:
            self.seen.append((start, end))
        if start == self.part and self.fault == 'late 404':
            raise HTTPError(request.full_url, 404, 'missing segment', {}, None)
        if start == self.part and self.fault == 'timeout':
            raise TimeoutError()
        full = self.fault in ('ignore', 'bad full') or (start == self.part and self.fault == 'late 200')
        data = self.body if full else self.body[start:end + 1]
        if self.fault == 'bad full':
            data = b'!' + data[1:]
        headers = Message()
        if not full:
            headers['Content-Range'] = f'bytes {start}-{end}/{len(self.body)}'
        if start == self.part:
            if self.fault == 'wrong offset':
                headers.replace_header('Content-Range', f'bytes 0-{self.part - 1}/{len(self.body)}')
            if self.fault == 'wrong total':
                headers.replace_header('Content-Range', f'bytes {start}-{end}/{len(self.body) + 1}')
            if self.fault == 'truncated':
                data = data[:-1]
            if self.fault == 'extra':
                data += b'!'
            if self.fault == 'corrupt':
                data = b'!' + data[1:]

        class Response(io.BytesIO):
            def close(stream):
                if not stream.closed:
                    with self.lock:
                        self.active -= 1
                        if stream.tell() == len(data):
                            self.finished.append(start)
                super().close()

        with self.lock:
            self.active += 1
            self.peak = max(self.peak, self.active)
            if self.active > 1:
                self.overlap.set()
            if self.active > 4:
                self.limit.set()
        if start and not self.fault:
            self.assertTrue(self.overlap.wait(3), 'later ranges were fetched serially')
            self.limit.wait(0.15)  # Hold responses open so excess workers would be observable.
        response = Response(data)
        response.status = 200 if full else 206
        response.headers = headers
        return response

    def check_ranges(self):
        self.assertEqual(self.whole, 0)
        self.assertCountEqual(self.seen, [(n, min(n + self.part, len(self.body)) - 1)
                                          for n in range(0, len(self.body), self.part)])
        self.assertTrue(2 <= self.peak <= 4)

    def publication(self, windows=False, existing=False):
        f = PublicationTests()
        self.addCleanup(f.doCleanups)
        f.setUp()
        release = f.policies[f.next]['releases'][0]
        folder = f.directory / 'build' / release['releaseId']
        if windows:
            release['platform'] = 'windows'
            f.config_file.write_text(json.dumps({'policyURL': f.base + f.policy_path,
                                                 'mode': 'windows-policy', 'platform': 'windows'}))
            (folder / 'package.zip').rename(folder / 'package.exe')
            release['package']['url'] = release['package']['url'].replace('.zip', '.exe')
            (folder / 'installed-manifest.json').write_bytes(b'm')
            release['installedManifest'] = dict(url=release['package']['url'].replace('package.exe', 'installed-manifest.json'),
                                                size=1, sha256=hashlib.sha256(b'm').hexdigest())
        pkg = release['package']
        pkg.update(size=len(self.body), sha256=hashlib.sha256(self.body).hexdigest())
        (folder / Path(pkg['url']).name).write_bytes(self.body)
        path = pkg['url'].removeprefix(f.base)
        if existing:
            f.remote[path] = self.body
        fetch = f.fetch

        def remote(request):
            url = request.full_url if isinstance(request, Request) else request
            if url == pkg['url']:
                if path in f.remote:
                    return self.serve(request)
                self.assertIsInstance(request, Request, 'missing package must also be probed with Range')
                self.assertEqual(request.get_header('Range'), f'bytes=0-{self.part - 1}')
                f.events.append(('probe', path, None))
            return fetch(url)

        f.fetch = remote
        return f, path

    def test_new_macos_upload_uses_bounded_parallel_reads(self):
        f, path = self.publication()
        f.publish('absent')
        self.check_ranges()
        self.assertEqual(f.remote[path], self.body)
        self.assertEqual(f.remote[f.policy_path], f.next)

    def test_new_windows_release_metadata_uses_ranges_even_at_threshold(self):
        self.body = self.body[:16 << 20]
        f, path = self.publication(windows=True)
        upload = f.upload_file

        def checked_upload(**kwargs):
            if kwargs['path_in_repo'] == f.policy_path:
                self.assertCountEqual(self.finished, range(0, len(self.body), self.part))
            upload(**kwargs)

        f.upload_file = checked_upload
        f.publish('absent', release_metadata=True)
        self.check_ranges()
        self.assertEqual([action for action, name, _ in f.events if name == path], ['probe', 'upload'])
        self.assertEqual(f.remote[f.policy_path], f.next)

    def test_late_404_never_authorizes_overwrite(self):
        self.fault = 'late 404'
        f, _ = self.publication(windows=True, existing=True)
        with patch.object(module.time, 'sleep'), self.assertRaises((ValueError, OSError)):
            f.publish('absent', release_metadata=True)
        self.assertIn((self.part, 2 * self.part - 1), self.seen)
        self.assertFalse(any(action == 'upload' for action, _, _ in f.events))

    def test_existing_windows_package_is_verified_without_overwrite(self):
        f, path = self.publication(windows=True, existing=True)
        f.publish('absent')
        self.check_ranges()
        self.assertFalse(any(action == 'upload' and name == path for action, name, _ in f.events))
        self.assertEqual(f.remote[f.policy_path], f.next)

    def test_first_response_can_be_a_verified_full_download(self):
        self.fault = 'ignore'
        f, _ = self.publication()
        f.publish('absent')
        self.assertEqual(self.seen, [(0, self.part - 1)])
        self.assertEqual(f.remote[f.policy_path], f.next)
        self.fault = 'bad full'
        f, _ = self.publication()
        with self.assertRaises(ValueError):
            f.publish('absent')
        self.assertNotIn(f.policy_path, f.remote)

    def test_bad_segment_blocks_policy(self):
        for fault in ('wrong offset', 'wrong total', 'late 200', 'truncated', 'extra', 'corrupt', 'timeout'):
            with self.subTest(fault=fault):
                self.fault = fault
                self.seen.clear()
                f, _ = self.publication()
                with patch.object(module.time, 'sleep'), self.assertRaises((ValueError, OSError)):
                    f.publish('absent')
                self.assertIn((self.part, 2 * self.part - 1), self.seen)
                self.assertLessEqual(self.seen.count((self.part, 2 * self.part - 1)), 3 if fault == 'timeout' else 1)
                self.assertEqual(self.seen.count((0, self.part - 1)), 1)
                self.assertNotIn(f.policy_path, f.remote)
                self.assertEqual(self.whole, 0)

    def test_component_zip_is_downloaded_and_checked_before_use(self):
        spec = importlib.util.spec_from_file_location('component', Path(__file__).with_name('verify-python-components.py'))
        component = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(component)
        entry = dict(url='https://modelscope.cn/datasets/fixture/component.zip',
                     sizeBytes=len(self.body), sha256=hashlib.sha256(self.body).hexdigest())
        with tempfile.TemporaryDirectory() as directory, patch.object(component, 'build_opener',
                return_value=SimpleNamespace(open=self.serve)):
            archive = component.acquire_bundle(entry, Path(directory), None)
            self.check_ranges()
            self.assertEqual(archive.read_bytes(), self.body)
            self.fault = 'corrupt'
            with self.assertRaises((ValueError, RuntimeError)):
                component.acquire_bundle(entry, Path(directory), None)
            self.assertFalse(archive.exists())


if __name__ == '__main__':
    unittest.main()
