"""Host-level regression cases for the offline delta builder."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import zipfile


SCRIPT = Path(__file__).with_name('desktop-update-delta.py')


def run_builder(request):
    return subprocess.run([sys.executable, str(SCRIPT)], input=json.dumps(request),
                          text=True, capture_output=True)


class DesktopDeltaBuild(unittest.TestCase):
    def test_windows_sealed_empty_directories(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            app = root / 'app'
            resources = app / 'resources'
            resources.mkdir(parents=True)
            leaf = app / 'optional' / 'empty'
            leaf.mkdir(parents=True)
            manifest = resources / 'installed-manifest.json'
            manifest.write_bytes(b'already checked by the release stager')
            manifest_hash = hashlib.sha256(manifest.read_bytes()).hexdigest()
            # The build step captures empty leaves. Parents are implied.
            proof = dict(releaseId='r2', packageSHA256='a'*64, installedManifestSHA256=manifest_hash,
                         emptyDirectories=['optional/empty'])
            proof_file = root / 'sealed.json'
            proof_file.write_text(json.dumps(proof))
            release = dict(releaseId='r2', platform='windows', package={'sha256':'a'*64},
                           installedManifest={'sha256':manifest_hash})
            request = dict(app=str(app), directory=str(root), files=[], sources=[],
                           release=release, packagingProof=str(proof_file))
            good = run_builder(request)
            self.assertEqual(good.returncode, 0, good.stderr)
            self.assertEqual(json.loads((root/'delta-build.json').read_text())['emptyDirectories'], ['optional/empty'])
            extra = resources / 'added-after-pack'
            extra.mkdir()
            for change in ('added', 'removed'):
                if change == 'removed':
                    extra.rmdir()
                    leaf.rmdir()
                with self.subTest(change=change):
                    failed = run_builder(request)
                    self.assertNotEqual(failed.returncode, 0)
                    self.assertIn('Package tree differs', failed.stderr)

    @unittest.skipUnless(sys.platform == 'darwin', 'requires the native release ZIP writer')
    def test_ditto_protocol_one_unicode_metadata_and_bundle_mode(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for index in (1, 2):
                rid, version = f'r{index}', f'1.0.{index}'
                directory = root/rid
                app = directory/'LazyMind.app'
                resources = app/'Contents/Resources'
                resources.mkdir(parents=True)
                app.chmod(0o700 if index == 1 else 0o755)
                native = dict(releaseId=rid, version=version, arch='arm64', platform='darwin',
                              signingIdentity='fixture', mode='official', protocol=1)
                (resources/'app-update.yml').write_text(json.dumps({'lazymind':native}))
                changed = resources/'中文.txt'
                changed.write_text(version)
                subprocess.run(['/usr/bin/xattr', '-w', 'com.lazymind.delta.test', version, changed], check=True)
                package = directory/'package.zip'
                subprocess.run(['/usr/bin/ditto', '-c', '-k', '--keepParent', app, package], check=True)
                release = dict(releaseId=rid, version=version, platform='darwin', arch='arm64',
                               signingIdentity='fixture', updaterProtocol=1,
                               package={'size':package.stat().st_size, 'sha256':hashlib.sha256(package.read_bytes()).hexdigest()})
                if index == 1:
                    source = dict(directory=str(directory), release=release, mode='official')
            result = run_builder(dict(app=str(app), directory=str(directory), release=release, sources=[source]))
            self.assertEqual(result.returncode, 0, result.stderr)
            with zipfile.ZipFile(directory/'deltas/r1.zip') as delta:
                metadata = json.loads(delta.read('delta.json'))
                self.assertEqual(metadata['rootMode'], 0o755)
                self.assertEqual(delta.read('files/Contents/Resources/中文.txt').decode(), version)
                sidecars = metadata['appleDouble']['files']
                sidecar, = [name for name in sidecars if name.endswith('/._中文.txt')]
                self.assertEqual(hashlib.sha256(delta.read('metadata/'+sidecar)).hexdigest(), sidecars[sidecar])
