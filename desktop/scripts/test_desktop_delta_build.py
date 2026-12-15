"""Host-level regression cases for the offline delta builder."""
import base64
import hashlib
import io
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import zipfile

SCRIPT = Path(__file__).with_name('desktop-update-delta.py')


def run_builder(request):
    return subprocess.run([sys.executable, str(SCRIPT)], input=json.dumps(request),
                          text=True, capture_output=True)


class DesktopDeltaBuild(unittest.TestCase):
    def test_windows_trial_uses_signed_metadata_without_downloading_old_installer(self):
        for window in [
            (1, None, {'r1'}),
            (6, None, {'r2', 'r3', 'r4', 'r5', 'r6'}),
            (6, 'r4', {'r2', 'r3', 'r5', 'r6'}),
        ]:
            with self.subTest(source_count=window[0], revoked=window[1]):
                self.check_windows_trial_metadata(*window)

    def test_windows_core_change_keeps_direct_sources_and_the_delta_window_without_old_installs(self):
        for case in ('core', 'crlf', 'python_runtime', 'rag_catalog', 'unknown', 'removed_component'):
            with self.subTest(case=case):
                sources = {'r5', 'r6', 'r7'} if case == 'python_runtime' else {'r3', 'r4', 'r5', 'r6', 'r7'}
                self.check_windows_trial_metadata(7, None, sources, case=case)

    def check_windows_trial_metadata(self, source_count, revoked, expected_deltas, *, case=None):
        probes = runpy.run_path(str(SCRIPT.with_name('verify-update-format.py')))
        verify_pairs = runpy.run_path(str(SCRIPT.with_name('verify-update-ci-pairs.py')))
        overlay = probes['load_script']('desktop_delta_feed.py').overlay
        policy_url = probes['load_script']('publish-desktop-update.py').WINDOWS_TRIAL_BRANCH_POLICY_URL
        base_url = policy_url.rsplit('/', 1)[0]
        # These Core fingerprints came from the shipped 5b039ad84 and 3ee9911dd recipes.
        source_profile = 'format-v2-cda9ed767532e675d6967317e9a543365e8faf968d462e54d03f3a638d5d19fa'
        spec = json.loads((SCRIPT.parents[2] / 'local/local-runtime-manager/update-format-v2.json').read_bytes())
        def recipe_bytes(core):
            spec['families']['core'] = core
            return (json.dumps(spec, sort_keys=True, indent=2) + '\n').encode()
        recipe = recipe_bytes('9e7c37fb7536fcd52a48b6e9f4e516f72f4b25396e7c2a138a3290a628772934')
        old_recipe = recipe_bytes('401746bd5db0693d80f0363b521d35efab4eee39f963cd72b919c9fd68cf4aab')
        self.assertEqual(hashlib.sha256(old_recipe.replace(b'\n', b'\r\n')).hexdigest(),
                         '62311f48ccd5c8e42c4c61eea03cd34065c3c654c044c3e11defdc3d0a0ca8fa')
        files = {'resources/runtime/config/update-format-v2.json': recipe,
                 'resources/runtime/python-runtime.zip': b'the same Python runtime',
                 'resources/runtime/manifest.json': b'the runtime manifest'}
        target_id = f'r{source_count + 1}'
        components = {'rag': {'id': 'rag', 'tag': target_id}}
        changed = {'r2', 'r3', 'r4', 'r6', 'r7'} if case else set()

        def digest(body):
            return hashlib.sha256(body).hexdigest()

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            plan, current, output, app = (root / name for name in ('plan', 'current', 'verification', 'app'))
            target_dir = current / target_id
            target_dir.mkdir(parents=True)
            plan.mkdir()
            remote = {}

            def release(rid, version):
                identity = dict(releaseId=rid, version=version, platform='windows', arch='amd64')
                release_files = {**files, 'LazyMind.exe': rid.encode()}
                rag_class = rid
                if rid in changed:
                    path = 'resources/runtime/config/update-format-v2.json'
                    release_files[path] = old_recipe.replace(b'\n', b'\r\n') if case == 'crlf' else old_recipe
                    if case == 'unknown' and rid == 'r2':
                        release_files[path] = b'unknown format'
                    if case == 'python_runtime' and rid in ('r3', 'r4'):
                        release_files['resources/runtime/python-runtime.zip'] = b'older Python runtime'
                    if case == 'rag_catalog':
                        rag_class = 'older-rag'
                catalog = {'rag': {'id': 'rag', 'tag': rag_class}}
                if case == 'removed_component' and rid == 'r7':
                    catalog['cluster'] = {'id': 'cluster'}
                inventory = [{'path': name, 'sha256': digest(data)} for name, data in release_files.items()]
                payload = json.dumps(dict(**identity, schemaVersion=1, kind='windows-installed-manifest', files=inventory)).encode()
                manifest = json.dumps({'payload': base64.b64encode(payload).decode()}).encode()
                package_hash = digest(rid.encode() * 32768)
                proof = dict(version=1, targetReleaseId=rid, targetPackageSHA256=package_hash, emptyDirectories=[], sources={})
                artifacts = {'installedManifest': ('installed-manifest.json', manifest),
                             'feed': ('feed.json', json.dumps({'fileDelta': proof}).encode()),
                             'components': ('components.json', json.dumps(dict(schemaVersion=1, platform='windows',
                                                                                arch='amd64', components=catalog)).encode())}
                descriptors = {'package': dict(url=f'{base_url}/releases/{rid}/package.exe', size=65536,
                                               sha256=package_hash, unpackedBytes=65536)}
                for key, (name, body) in artifacts.items():
                    url = f'{base_url}/releases/{rid}/{name}'
                    descriptors[key] = dict(url=url, size=len(body), sha256=digest(body))
                    if rid != target_id:
                        remote[url] = body
                    else:
                        (target_dir / name).write_bytes(body)
                return {**identity, **descriptors, 'signingIdentity': 'fixture', 'updaterProtocol': 2}

            historical = [release(f'r{i}', f'0.5.{83 + i}') for i in range(1, source_count + 1)]
            new = release(target_id, f'0.5.{84 + source_count}')
            for name, data in {**files, 'LazyMind.exe': target_id.encode(), 'resources/installed-manifest.json':
                               (target_dir / 'installed-manifest.json').read_bytes()}.items():
                destination = app / name
                destination.parent.mkdir(parents=True, exist_ok=True)
                destination.write_bytes(data)
            target = dict(release=new, formatProfile=probes['format_profile'](app / 'resources/runtime'),
                          config=dict(mode='windows-policy', policyURL=policy_url, allowedOrigins=['https://modelscope.cn'],
                                      platform='windows', arch='amd64', signingIdentity='fixture', updaterProtocol=2))
            (target_dir / 'release.json').write_text(json.dumps(target))
            (target_dir / 'delta-build.json').write_text(json.dumps(dict(
                releaseId=target_id, packageSHA256=new['package']['sha256'],
                installedManifestSHA256=new['installedManifest']['sha256'], emptyDirectories=[])))
            pairs = [dict(sourceRelease=old, baseline=old == historical[-1])
                     for old in historical if old['releaseId'] != revoked]
            (plan / 'pairs.json').write_text(json.dumps(pairs))
            previous = {'edges': None if source_count == 1 else [], 'releases': historical,
                        'revoked': [revoked] if revoked else []}
            (plan / 'previous-envelope.json').write_text(json.dumps({'payload': base64.b64encode(json.dumps(previous).encode()).decode()}))
            (plan / 'expected-policy-sha256').write_text('a' * 64 + '\n')

            class MetadataOnlyOpener:
                def open(self, url, **_):
                    return io.BytesIO(remote[url])

            def native_evidence(args):
                self.fail('Windows metadata must not install a historical package or run a migration')

            # The plan was signature-verified upstream. Keep the fetch, digest,
            # delta and overlay code real, and supply the native target from disk.
            probe_io = probes['download_source'].__globals__
            with patch.dict(probe_io, build_opener=lambda _: MetadataOnlyOpener()), \
                    patch.object(runpy, 'run_path', return_value={
                        **probes, 'release_inputs': lambda *_: (target, None, None, components),
                        'generate_evidence': native_evidence,
                    }):
                prepare = verify_pairs['prepare_windows_trial_pairs']
                if case == 'removed_component':
                    with self.assertRaisesRegex(ValueError, 'component'):
                        prepare(plan, current, output, app, core_forward=True, defer_format_change=True)
                    self.assertFalse((output / 'windows-target.json').exists())
                    return
                prepare(plan, current, output, app, core_forward=True, defer_format_change=True)
                if case == 'unknown':
                    self.assertFalse((output / 'windows-target.json').exists())
                    return
            self.assertTrue((output / 'windows-target.json').is_file(), 'eligible source was deferred')
            self.assertFalse((output / 'evidence').exists())
            self.assertEqual((output / 'windows-policy-sha256').read_text(), 'a' * 64 + '\n')
            overlay(current, output, 'windows')
            delta_sources = json.loads((target_dir / 'feed.json').read_bytes())['fileDelta']['sources']
            self.assertEqual(set(delta_sources), expected_deltas)
            for old in historical:
                sid = old['releaseId']
                record = output / 'records' / 'windows' / sid / 'release.json'
                self.assertEqual(record.exists(), sid != revoked)
                if sid in changed:
                    stored = json.loads(record.read_bytes())
                    self.assertEqual(stored['formatProfile'], source_profile)
                    self.assertNotEqual(source_profile, target['formatProfile'])
                    self.assertEqual(stored['componentDescriptor']['tag'], 'older-rag' if case == 'rag_catalog' else sid)
                if sid in expected_deltas:
                    self.assertEqual(delta_sources[sid]['sourcePackageSHA256'], old['package']['sha256'])
                    with zipfile.ZipFile(target_dir / 'deltas' / f'{sid}.zip') as archive:
                        self.assertEqual(archive.read('files/LazyMind.exe'), target_id.encode())

    def test_generated_formats_allow_new_core_but_keep_other_data_protected(self):
        generate = runpy.run_path(str(SCRIPT.with_name('generate-update-format.py')))
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            history = root / 'windows-formats.json'
            recipe = root / 'update-format-v2.json'
            for core, auth in [('1', 'a'), ('2', 'a'), ('3', 'b')]:
                spec = dict(version=2, families={'core': core * 64, 'auth': auth * 64}, segments=[], lazyllmVariants=[])
                recipe.write_text(json.dumps(spec, sort_keys=True, indent=2) + '\n')
                generate['record_windows_format'](recipe, history)
            known = json.loads(history.read_bytes())
            self.assertEqual(len(known), 3)
            def other(core, auth):
                spec = dict(version=2, families={'auth': auth * 64, 'core': core * 64}, segments=[], lazyllmVariants=[])
                profile = 'format-v2-' + hashlib.sha256(json.dumps(spec, separators=(',', ':')).encode()).hexdigest()
                return known[profile]['nonCoreSHA256']
            self.assertEqual(other('1', 'a'), other('2', 'a'))
            self.assertNotEqual(other('2', 'a'), other('3', 'b'))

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
