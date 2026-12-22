"""Exercise the native smoke's delivery evidence without starting an installer."""
import gzip
import hashlib
import json
from pathlib import Path
import runpy
import tempfile
import time
import unittest

smoke = runpy.run_path(str(Path(__file__).with_name('smoke-published-upgrade.py')))


def artifact(raw):
    return {'size': len(raw), 'sha256': hashlib.sha256(raw).hexdigest()}


class PublishedDelivery(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.cache = Path(temp.name).resolve()
        self.full = artifact(b'complete B installer')
        self.source = {'releaseId': 'A', 'package': artifact(b'complete A installer')}
        self.target = {'releaseId': 'B', 'platform': 'windows', 'package': dict(self.full, unpackedBytes=4096)}
        self.mac = artifact(b'reconstructed B')
        self.target['arch'] = 'amd64'
        self.feed = {}

    def stage_index(self, **changes):
        index = dict(version=1, targetReleaseId='B', targetPackageSHA256=self.full['sha256'],
                     platform=self.target['platform'], arch=self.target['arch'])
        index.update(changes)
        raw = gzip.compress(json.dumps(index).encode())
        self.feed['cdc'] = dict(version=1, **artifact(raw))
        return self.write(raw, '.cdc-manifest.json.gz')

    def write(self, raw, suffix):
        path = self.cache / (artifact(raw)['sha256'] + suffix)
        path.write_bytes(raw)
        return path

    def verify(self, path, *, capability=None):
        if capability is None:
            capability = {'windowsCDC': 1, 'windowsGuardedFull': 1}
        candidates = smoke['verified_downloads'](self.cache, self.feed,
                                                 self.source, self.target, capability)
        tx = dict(sourceReleaseId='A', targetReleaseId='B', packageSHA256=self.full['sha256'],
                  packageSize=self.full['size'], packagePath=str(path))
        return smoke['committed_delivery'](candidates, self.source, self.target, tx)

    def test_windows_committing_path_must_be_cdc_or_an_authorized_complete_package(self):
        patch = self.write(b'patch', '.delta.zip')
        guarded = self.write(b'complete B installer', '.guarded.exe')
        legacy = self.write(b'complete B installer', '.exe')
        self.assertEqual(self.verify(guarded)['deliveryKind'], 'guarded-full')
        self.assertEqual(self.verify(legacy, capability={})['deliveryKind'], 'full')
        manifest = self.stage_index()
        self.assertEqual(self.verify(manifest)['deliveryKind'], 'windows-cdc')
        self.assertEqual(self.verify(guarded)['downloadSha256'], self.full['sha256'])
        for path in (legacy, patch, self.cache.parent / guarded.name):
            with self.subTest(path=path), self.assertRaises(RuntimeError):
                self.verify(path)
        with self.assertRaises(RuntimeError):
            self.verify(manifest, capability={'windowsGuardedFull': 1})
        with self.assertRaises(RuntimeError):
            self.verify(self.stage_index(targetReleaseId='other'))
        with self.assertRaises(RuntimeError):
            self.verify(self.stage_index(targetPackageSHA256='0' * 64))
        self.feed = {'fileDelta': {'version': 1, 'sources': {}}}
        with self.assertRaises(RuntimeError):
            self.verify(guarded)

    def test_same_signed_windows_target_serves_two_updater_generations(self):
        manifest = self.stage_index()
        self.feed['windowsCDC'] = {'index': self.feed.pop('cdc')}
        guarded = self.write(b'complete B installer', '.guarded.exe')
        self.assertEqual(self.verify(guarded)['deliveryKind'], 'guarded-full')
        with self.assertRaises(RuntimeError):
            self.verify(manifest)
        current = dict(windowsCDC=1, windowsGuardedFull=1, windowsCDCGuard=1)
        self.assertEqual(self.verify(manifest, capability=current)['deliveryKind'], 'windows-cdc')
        with self.assertRaises(RuntimeError):
            self.verify(guarded, capability=current)
        self.feed['cdc'] = self.feed['windowsCDC']['index']
        with self.assertRaises(RuntimeError):
            self.verify(manifest, capability=current)

    def test_mac_cdc_requires_authenticated_manifest_recipe_and_prepared_zip(self):
        self.target.update(platform='darwin', arch='arm64')
        prepared = self.write(b'reconstructed B', '.mac.zip')
        manifest = self.stage_index()
        recipe = gzip.compress(json.dumps(self.mac).encode())
        self.feed['macInstall'] = artifact(recipe)
        with self.assertRaises(RuntimeError):
            self.verify(prepared)
        layout = self.write(recipe, '.cdc-mac-install.json.gz')
        report = self.verify(prepared)
        self.assertEqual((report['deliveryKind'], report['deliverySha256']), ('mac-cdc', self.mac['sha256']))
        for path in (manifest, layout, prepared):
            with self.subTest(path=path):
                original = path.read_bytes()
                path.write_bytes(b'!' * len(original))
                with self.assertRaisesRegex(RuntimeError, 'SHA-256'):
                    self.verify(prepared)
                path.write_bytes(original)

    def test_legacy_feed_and_pinned_feed_substitution(self):
        file = self.cache / 'feed.json'
        self.assertIsNone(smoke['pinned_feed'](file, self.target))
        for raw in (b'legacy YAML', json.dumps({'version': 'B'}).encode()):
            file.write_bytes(raw)
            self.target['feed'] = artifact(raw)
            smoke['pinned_feed'](file, self.target)
            file.write_bytes(b'x' * len(raw))
            with self.assertRaisesRegex(RuntimeError, 'SHA-256 mismatch'):
                smoke['pinned_feed'](file, self.target)

    def test_remembers_installing_record_after_commit_removes_it(self):
        file = self.cache / 'active.json'
        tx = {'phase': 'installing', 'transactionId': '1' * 32, 'packagePath': 'actual'}
        with smoke['capture_handoffs'](file) as seen:
            file.write_text(json.dumps(tx))
            deadline = time.monotonic() + 3
            while tx['transactionId'] not in seen:
                self.assertLess(time.monotonic(), deadline)
                time.sleep(.01)
            file.unlink()
        self.assertEqual(seen[tx['transactionId']], tx)

    def test_counts_only_B_startup_checks_and_requires_a_visible_ready_window(self):
        config = {'version': '1.2.0', 'releaseId': 'B'}
        metrics = {'appVersion': '1.2.0', 'appPid': 42, 'updateTransactionId': 'tx', 'startedAt': '2025-01-01T00:00:00Z', 'outcome': 'success',
                   'milestones': {'rendererReadyMs': 4200}}
        latest = self.cache / 'startup-metrics-latest.json'
        latest.write_text(json.dumps(metrics))
        start = 1735689600
        def read():
            return smoke['windows_startup_measurements'](self.cache, config, start - 30, start + 3, 'tx',
                    {'installing': start - 20, 'firstTargetActor': {'pid': 42, 'startId': '12345'}})
        self.assertIsNone(read())
        metrics['milestones']['mainWindowVisibleMs'] = 4300
        latest.write_text(json.dumps(metrics))
        self.assertIsNone(read()['startupFullVerificationsObserved'])
        rows = [{'action': 'verify-installed-manifest', 'releaseId': rid, 'time': '2025-01-01T00:00:0' + sec + 'Z'}
                for rid, sec in [('A', '1'), ('B', '2'), ('B', '5')]]
        (self.cache / 'desktop-update-recovery.log').write_text('\n'.join(map(json.dumps, rows)))
        result = read()
        self.assertEqual(result['startupFullVerificationsObserved'], 1)
        self.assertEqual(result['timingsMs']['targetProcessToMainWindowVisible'], 4300)
        self.assertEqual(result['timingsMs']['installingObservedToTargetProcess'], 20000)
        for change in [{'startedAt': '2025-01-01T00:00:09Z'}, {'appPid': 43}, {'updateTransactionId': 'other'}]:
            latest.write_text(json.dumps({**metrics, **change}))
            self.assertIsNone(read())


if __name__ == '__main__':
    unittest.main()
