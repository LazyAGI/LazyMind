"""Exercise single-platform A/B publication against a local ModelScope transport.

The production planner, Ed25519 publisher, client decision and public readback
are real. Native index reports are fixture inputs, not an installer smoke test.
"""

import base64
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import zipfile
import zlib
from urllib.error import HTTPError

HERE = Path(__file__).resolve().parent
CONTRACT = runpy.run_path(str(HERE / 'test_update_public_baseline.py'))
MAKE = CONTRACT['FIXTURE']['release_record']
BASE = CONTRACT['FIXTURE']['BASE']
PROFILE = CONTRACT['FIXTURE']['PROFILE']
PLAN = CONTRACT['PLAN']
WRITE = CONTRACT['write_json']
RUNTIME = HERE.parents[1] / 'local/local-runtime-manager'


class PerPlatformPublication(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.validator = CONTRACT['build_validator'](Path(temp.name))
        cls.client = Path(temp.name) / ('client.exe' if os.name == 'nt' else 'client')
        subprocess.run(['go', 'test', '-c', '-o', str(cls.client), './cmd/update-helper'], cwd=RUNTIME, check=True)

    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.remote, self.events = {}, []
        (self.root / 'fixture.pem').write_text(CONTRACT['PRIVATE'])

    def fetch(self, url):
        self.events.append(('read', url))
        if url not in self.remote:
            raise HTTPError(url, 404, 'missing fixture', {}, None)
        return io.BytesIO(self.remote[url])

    def upload_file(self, *, repo_id, repo_type, revision, path_in_repo, path_or_fileobj, **_):
        self.assertEqual((repo_id, repo_type, revision), ('fixture/updates', 'dataset', 'master'))
        url = BASE + path_in_repo
        self.events.append(('upload', url))
        self.remote[url] = Path(path_or_fileobj).read_bytes()

    def build(self, version, platform, policy_url, *, profile=PROFILE):
        record = MAKE(version, platform)
        record['formatProfile'] = profile
        record['config'].update(policyURL=policy_url, publicKeys={'fixture': CONTRACT['PUBLIC']})
        release = record['release']
        folder = self.root / 'builds' / release['releaseId']
        folder.mkdir(parents=True)
        kinds = ['package', 'components', 'feed']
        if platform == 'windows':
            record['config']['mode'] = 'windows-policy'
            release['installedManifest'] = {
                'url': release['package']['url'].removesuffix('package.exe') + 'installed-manifest.json',
            }
            kinds.append('installedManifest')
        for kind in kinds:
            artifact = release[kind]
            filename = artifact['url'].split('/')[-1]
            raw = (release['releaseId'] + '/' + kind).encode()
            if platform == 'windows' and kind == 'feed':
                inventory = dict(version=1, targetReleaseId=release['releaseId'],
                                 targetPackageSHA256=release['package']['sha256'], emptyDirectories=[])
                raw = json.dumps({'version': version, 'windowsInventory': inventory}).encode()
            (folder / filename).write_bytes(raw)
            artifact.update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
        WRITE(folder / 'release.json', record)
        return record

    def sign(self, plan, out):
        args = [str(self.validator), 'sign', '--records', str(plan / 'records'), '--plan', str(plan / 'plan.json'),
                '--key-id', 'fixture', '--key-file', str(self.root / 'fixture.pem'), '--output', str(out / 'policy.json'),
                '--config-output', str(out / 'config.json')]
        if (plan / 'previous-envelope.json').is_file():
            args.extend(['--previous-envelope', str(plan / 'previous-envelope.json')])
        subprocess.run(args, check=True, capture_output=True)

    def prepare(self, name, target, source=None):
        work = self.root / name
        current = work / 'current'
        target_id = target['release']['releaseId']
        shutil.copytree(self.root / 'builds' / target_id, current / target_id)
        history = evidence = None
        if target['config']['policyURL'] in self.remote:
            # An existing signed policy can contain only the other platform.
            # The native discovery boundary must distinguish that from this platform's upgrade.
            PLAN.prepare(current, None, None, self.validator, work / 'discover', verify_source_only=True, fetch=self.fetch)
            pairs = json.loads((work / 'discover/pairs.json').read_bytes())
            self.assertEqual([(p['sourceReleaseId'], p['targetReleaseId'], p['baseline']) for p in pairs],
                             [(source['release']['releaseId'], target_id, True)] if source else [])
        if source:
            src = source['release']
            history, evidence = work / 'native-records', work / 'native-reports'
            WRITE(history / src['releaseId'] / 'release.json', source)
            report = {
                'sourceReleaseId': src['releaseId'], 'targetReleaseId': target_id, 'passed': True, 'readOnly': True,
                'dataProfile': target['formatProfile'], 'fixtureSHA256': 'f' * 64, 'sourceClasses': [source['componentDescriptor']],
                'targetComponentsSHA256': target['release']['components']['sha256']}
            if source['formatProfile'] != target['formatProfile']:
                report['sourceDataProfile'] = source['formatProfile']
            WRITE(evidence / (src['releaseId'] + '.json'), report)
        PLAN.prepare(current, history, evidence, self.validator, work / 'plan', fetch=self.fetch)
        self.sign(work / 'plan', work)
        return work

    def publish(self, work, *, release_metadata=False):
        PLAN.publisher.publish(work / 'current', work / 'policy.json', work / 'config.json', 'fixture/updates',
                               validator=self.validator, api=self, fetch=self.fetch, release_metadata=release_metadata,
                               expected_policy_sha256=(work / 'plan/expected-policy-sha256').read_text().strip())
        url = json.loads((work / 'config.json').read_bytes())['policyURL']
        self.assertEqual(self.remote[url], (work / 'policy.json').read_bytes())
        last_upload = max(i for i, event in enumerate(self.events) if event[0] == 'upload')
        self.assertEqual(self.events[last_upload], ('upload', url))
        self.assertIn(('read', url), self.events[last_upload + 1:])
        for i, event in enumerate(self.events[:last_upload]):
            if event[0] == 'upload' and not event[1].endswith('/policy.json'):
                self.assertIn(('read', event[1]), self.events[i+1:last_upload])

    def client_decision(self, installed, profile):
        config = installed['config']
        env = dict(os.environ, LAZYMIND_UPDATE_UNIT_CHILD='1', LAZYMIND_UPDATE_UNIT_ARGS='["check"]',
                   LAZYMIND_UPDATE_UNIT_CONFIG=base64.b64encode(json.dumps(config).encode()).decode(),
                   LAZYMIND_UPDATE_UNIT_ROOT=str(self.root / ('account-' + config['platform'])))
        request = {'envelope': json.loads(self.remote[config['policyURL']]),
                   'state': {'systemVersion': '99.0.0', 'dataProfile': profile, 'components': {}}}
        result = subprocess.run([str(self.client), '-test.run=^TestUpdateHelperSubprocess$'], input=json.dumps(request),
                                env=env, text=True, capture_output=True, check=True)
        return json.loads(result.stdout)

    def client_check(self, installed, target):
        decision = self.client_decision(installed, installed['formatProfile'])
        self.assertEqual((decision['status'], decision['next']['releaseId']), ('direct', target['release']['releaseId']))

    def test_first_and_next_release_need_only_their_platform(self):
        for family in ('windows', 'darwin'):
            with self.subTest(platform=family):
                url = BASE + f'updates/{family}/policy.json'
                a, b = [self.build(v, family, url) for v in ('1.0.0', '1.1.0')]
                self.publish(self.prepare(family + '-A', a))
                self.publish(self.prepare(family + '-B', b, a))
                self.client_check(a, b)

    def cdc_build(self, version, platform, *, guarded=False):
        record = self.build(version, platform, BASE + f'updates/{platform}/policy.json')
        record['componentDescriptor']['id'] = 'rag'
        release = record['release']
        folder = self.root / 'builds' / release['releaseId']
        def pin(raw):
            return dict(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
        bodies = {'core': b'first' if version == '1.0.1' else b'stable', 'app': version.encode()}
        feed = {}
        if platform == 'windows':
            bodies['resources/installed-manifest.json'] = (folder / 'installed-manifest.json').read_bytes()
            feed = json.loads((folder / 'feed.json').read_bytes())
            feed['windowsUninstaller'] = pin(b'uninstaller')
        else:
            recipe = dict(**pin(b'prepared'), files=[dict(path=k, size=len(v)) for k, v in bodies.items()])
            data = gzip.compress(json.dumps(recipe).encode())
            (folder / 'cdc-mac-install.json.gz').write_bytes(data)
            feed['macInstall'] = pin(data)
        # The new and unchanged chunks share one pack. Reusing entire packs alone is insufficient.
        pack, files, chunks = b'', [], {}
        for name, raw in bodies.items():
            key = pin(raw)['sha256']
            block = zlib.compress(raw)
            chunks[key] = dict(offset=len(pack), length=len(block), size=len(raw))
            files.append(dict(path=name, chunks=[key], **pin(raw)))
            pack += block
        (folder / 'packs').mkdir()
        pack_id = pin(pack)['sha256']
        (folder / 'packs' / (pack_id + '.pack')).write_bytes(pack)
        for span in chunks.values():
            span.update(pack=pack_id, packSize=len(pack))
        index = dict(version=1, targetReleaseId=release['releaseId'], targetPackageSHA256=release['package']['sha256'],
                     platform=platform, arch=release['arch'], files=files, chunks=chunks)
        data = gzip.compress(json.dumps(index).encode())
        (folder / 'cdc-manifest.json.gz').write_bytes(data)
        feed['cdc'] = dict(version=1, **pin(data))
        if guarded:
            feed['windowsCDC'] = {'index': feed.pop('cdc'), 'pythonSHA256': 'a' * 64}
        WRITE(folder / 'feed.json', feed)
        release['feed'].update(pin((folder / 'feed.json').read_bytes()))
        WRITE(folder / 'release.json', record)
        return record, index

    def plan_cdc(self, name, target, history):
        work = self.root / name
        rid = target['release']['releaseId']
        build = self.root / 'builds' / rid
        # The source discovery job and the signing job download separate copies.
        shutil.copytree(build, work / 'discovery' / rid)
        PLAN.prepare(work / 'discovery', None, None, self.validator, work / 'discover',
                     verify_source_only=True, fetch=self.fetch, repo='fixture/updates')
        shutil.copytree(build, work / 'current' / rid)
        for prior in history:
            WRITE(work / 'history' / prior['release']['releaseId'] / 'release.json', prior)
        PLAN.prepare(work / 'current', work / 'history' if history else None, None, self.validator,
                     work / 'plan', fetch=self.fetch, repo='fixture/updates', release_metadata=True, core_forward=True)
        self.sign(work / 'plan', work)
        return work

    def test_windows_guarded_history_preserves_direct_routes_and_signed_blocks(self):
        history = []
        for version in ('1.0.2', '1.0.10', '1.0.100'):
            current, fresh = self.cdc_build(version, 'windows', guarded=bool(history))
            work = self.plan_cdc('guarded-' + version, current, history)
            self.publish(work, release_metadata=True)
            release = current['release']
            for prior in history:
                self.client_check(prior, current)
            url = release['feed']['url']
            feed = json.loads(self.remote[url])
            raw = self.remote[url.replace('feed.json', 'cdc-manifest.json.gz')]
            if history:
                self.assertNotIn('cdc', feed)
                self.assertEqual(feed['windowsCDC']['index']['sha256'], hashlib.sha256(raw).hexdigest())
                self.assertEqual(feed['windowsCDC']['pythonSHA256'], 'a' * 64)
            index = json.loads(gzip.decompress(raw))
            if history:
                shared = fresh['chunks'].keys() & old['chunks'].keys()
                self.assertTrue(shared)
                self.assertTrue(fresh['chunks'].keys() - old['chunks'].keys())
                self.assertTrue(any(fresh['chunks'][k] != old['chunks'][k] for k in shared))
                for key in shared:
                    self.assertEqual(index['chunks'][key], old['chunks'][key])
            old = index
            record = work / 'plan/records' / release['releaseId'] / 'release.json'
            history.append(json.loads(record.read_bytes()))

    def test_signed_cdc_history_reuses_only_matching_chunks_without_build_flags(self):
        for platform in ('windows', 'darwin'):
            with self.subTest(platform=platform):
                history = []
                for version in ('1.0.1', '1.0.10'):
                    source, old = self.cdc_build(version, platform)
                    work = self.plan_cdc(platform + '-' + version, source, history)
                    self.publish(work, release_metadata=True)
                    record = work / 'plan/records' / source['release']['releaseId'] / 'release.json'
                    history.append(json.loads(record.read_bytes()))
                target, fresh = self.cdc_build('1.0.100', platform)
                source_feed = history[-1]['release']['feed']['url']
                for name, url in [('feed', source_feed), ('index', source_feed.replace('feed.json', 'cdc-manifest.json.gz'))]:
                    original = self.remote[url]
                    if name == 'feed':
                        changed = original.replace(b': ', b':\t', 1)
                        self.assertEqual(json.loads(changed), json.loads(original))
                    else:
                        changed = original[:4] + bytes([original[4] ^ 1]) + original[5:]  # gzip mtime
                        self.assertEqual(gzip.decompress(changed), gzip.decompress(original))
                    self.assertNotEqual(changed, original)
                    self.assertEqual(len(changed), len(original))
                    with self.subTest(damaged=name), patch.dict(self.remote, {url: changed}):
                        stage = platform + '-damaged-' + name
                        with self.assertRaises(ValueError):
                            self.plan_cdc(stage, target, history)
                        self.assertFalse((self.root / stage / 'plan/plan.json').exists())
                work = self.plan_cdc(platform + '-next', target, history)
                self.events.clear()
                self.publish(work, release_metadata=True)
                url = target['release']['feed']['url']
                feed = json.loads(self.remote[url])
                raw = self.remote[url.replace('feed.json', 'cdc-manifest.json.gz')]
                self.assertEqual(hashlib.sha256(raw).hexdigest(), feed['cdc']['sha256'])
                index = json.loads(gzip.decompress(raw))
                self.assertEqual(index['files'], fresh['files'])
                self.assertEqual(index['targetPackageSHA256'], target['release']['package']['sha256'])
                reused = old['chunks'].keys() & fresh['chunks'].keys()
                self.assertTrue(reused)
                for key in reused:
                    self.assertEqual(index['chunks'][key], old['chunks'][key])
                uploaded = [self.remote[u] for action, u in self.events if action == 'upload' and u.endswith('.pack')]
                added = fresh['chunks'].keys() - old['chunks'].keys()
                self.assertEqual(sum(map(len, uploaded)), sum(fresh['chunks'][k]['length'] for k in added))
                self.assertTrue(added)
                for prior in history:
                    self.client_check(prior, target)

    def test_same_signing_key_cannot_mix_update_histories(self):
        for family in ('windows', 'darwin'):
            installed = {}
            for track, minor in [('branch', 1), ('tag', 2)]:
                url = BASE + f'updates/{family}/in-place/{track}/policy.json'
                a, b = [self.build(f'1.{minor}.{n}', family, url) for n in (0, 1)]
                for record in (a, b):
                    record['config']['trustDomain'] = f'{track}-fixture'
                    for item in record['release'].values():
                        if isinstance(item, dict) and 'url' in item:
                            item['url'] = item['url'].replace(BASE + 'updates/', url.removesuffix('policy.json'))
                    WRITE(self.root / 'builds' / record['release']['releaseId'] / 'release.json', record)
                expected = {k: v for k, v in a['config'].items() if k not in ('platform', 'arch', 'version', 'releaseId')}
                with patch.dict(os.environ, LAZYMIND_EXPECTED_UPDATE_CONFIG_JSON=json.dumps(expected)):
                    self.publish(self.prepare(family + track + '-A', a))
                    self.publish(self.prepare(family + track + '-B', b, a))
                for field, value in [('trustDomain', 'other'), ('policyURL', BASE + 'other/policy.json'),
                                     ('publicKeys', {'fixture': base64.b64encode(b'x' * 32).decode()})]:
                    altered = {**b, 'config': {**b['config'], field: value}}
                    with self.assertRaisesRegex(PLAN.PlanError, 'Build identity differs'):
                        PLAN.validate_publication_identity({'target': (altered, None, None)}, json.dumps(expected))
                self.client_check(a, b)
                installed[track] = a
            for track, other in [('branch', 'tag'), ('tag', 'branch')]:
                current = installed[track]
                url = current['config']['policyURL']
                original = self.remote[url]
                self.remote[url] = self.remote[installed[other]['config']['policyURL']]
                with self.assertRaises(subprocess.CalledProcessError) as refused:
                    self.client_decision(current, current['formatProfile'])
                self.assertEqual(json.loads(refused.exception.stdout)['reason'], 'policy_identity')
                self.remote[url] = original

    def test_direct_update_keeps_distinct_signed_source_and_target_formats(self):
        for platform in ('windows', 'darwin'):
            with self.subTest(platform=platform):
                url = BASE + f'updates/{platform}/policy.json'
                source = self.build('1.0.0', platform, url)
                target = self.build('1.1.0', platform, url, profile='format-v2-' + '9' * 64)
                self.publish(self.prepare(platform + '-source', source))
                prior_envelope = self.remote[url]
                work = self.prepare(platform + '-target', target, source)
                self.publish(work)
                decision = self.client_decision(source, source['formatProfile'])
                self.assertEqual((decision['status'], decision['next']['releaseId']),
                                 ('direct', target['release']['releaseId']))
                self.assertEqual(decision['edge']['sourceDataProfiles'], [source['formatProfile']])
                self.assertEqual(decision['edge']['targetDataProfile'], target['formatProfile'])
                different_source = self.client_decision(source, target['formatProfile'])
                self.assertNotIn(different_source['status'], ('direct', 'bridge'))

                # Replacing only the local source record must fail both checks, even
                # when the substitution makes this look like a same-format update.
                report_path = work / 'native-reports' / (source['release']['releaseId'] + '.json')
                original_report = json.loads(report_path.read_bytes())
                for label, replacement in [('other', 'format-v2-' + '2' * 64), ('target', target['formatProfile']),
                                           ('missing-evidence', source['formatProfile'])]:
                    with self.subTest(replacement=label):
                        report = original_report.copy()
                        if label == 'missing-evidence':
                            del report['sourceDataProfile']
                        WRITE(report_path, report)
                        changed = {**source, 'formatProfile': replacement}
                        for records in (work / 'native-records', work / 'plan' / 'records'):
                            WRITE(records / source['release']['releaseId'] / 'release.json', changed)
                        with self.assertRaises(PLAN.PlanError):
                            PLAN.prepare(work / 'current', work / 'native-records', work / 'native-reports',
                                         self.validator, work / ('invalid-plan-' + label), fetch=lambda _: io.BytesIO(prior_envelope))
                        output = work / ('invalid-signature-' + label)
                        output.mkdir()
                        with self.assertRaises(subprocess.CalledProcessError):
                            self.sign(work / 'plan', output)
                        self.assertFalse((output / 'policy.json').exists())

    def test_metadata_forward_publication_needs_no_database_migration_report(self):
        for platform in ('windows', 'darwin'):
            with self.subTest(platform=platform):
                url = BASE + f'updates/{platform}/policy.json'
                old = 'format-v2-cda9ed767532e675d6967317e9a543365e8faf968d462e54d03f3a638d5d19fa'
                if platform == 'windows':
                    old = 'format-v2-e5f1ba46c439f67bda43648758f5e860cb9df417a634f789da7f7176c71fa5fc'
                new = 'format-v2-' + hashlib.sha256(b'{"version":2,"migration":"service"}').hexdigest()
                src = self.build('0.5.99', platform, url, profile=old)
                dst = self.build('0.5.106', platform, url, profile=new)
                for record in (src, dst):
                    record['componentDescriptor']['id'] = 'rag'
                    WRITE(self.root / 'builds' / record['release']['releaseId'] / 'release.json', record)
                self.publish(self.prepare(platform + '-first', src))
                work = self.root / platform
                sid, tid = src['release']['releaseId'], dst['release']['releaseId']
                shutil.copytree(self.root / 'builds' / tid, work / 'current' / tid)
                source_record = work / 'records' / sid / 'release.json'
                WRITE(source_record, src)
                reports = None
                if platform == 'darwin':
                    reports = work / 'reports'
                    WRITE(reports / 'index.json', dict(sourceReleaseId=sid, targetReleaseId=tid,
                          passed=True, readOnly=True, fixtureSHA256='f' * 64, dataProfile=new, sourceDataProfile=old,
                          sourceClasses=[{k: src['componentDescriptor'][k] for k in PLAN.RAG_CLASS_FIELDS}],
                          targetComponentsSHA256=dst['release']['components']['sha256'],
                          packagePair=dict(sourcePackageSHA256=src['release']['package']['sha256'],
                                           targetPackageSHA256=dst['release']['package']['sha256'])))
                def plan(name):
                    PLAN.prepare(work / 'current', work / 'records', reports, self.validator, work / name,
                                 fetch=self.fetch, release_metadata=True, core_forward=True)
                bad = {**src, 'formatProfile': 'format-v2-' + '7' * 64}
                WRITE(source_record, bad)
                with self.assertRaises(PLAN.PlanError):
                    plan('unknown-format')
                WRITE(source_record, src)
                plan('plan')
                selected = work / 'plan/records' / sid / 'release.json'
                WRITE(selected, bad)
                with self.assertRaises(subprocess.CalledProcessError):
                    self.sign(work / 'plan', work)
                self.assertFalse((work / 'policy.json').exists())
                WRITE(selected, src)
                self.sign(work / 'plan', work)
                self.publish(work)
                decision = self.client_decision(src, old)
                self.assertEqual((decision['status'], decision['next']['releaseId']), ('direct', tid))
                self.assertEqual(decision['edge']['migrationProfile'], 'forward-v2')
                self.assertEqual(decision['edge']['sourceDataProfiles'], [old])
                self.assertEqual(decision['edge']['targetDataProfile'], new)
                self.assertNotIn(self.client_decision(src, new)['status'], ('direct', 'bridge'))

    def test_verified_pair_archive_is_rejected_even_with_passing_compatibility_evidence(self):
        sidecar = runpy.run_path(str(HERE / 'desktop_delta_feed.py'))
        url = BASE + 'updates/darwin/policy.json'
        old, target = [self.build(v, 'darwin', url) for v in ('1.0.0', '1.4.0')]
        self.publish(self.prepare('old', old))
        source, release = old['release'], target['release']
        sid, rid = source['releaseId'], release['releaseId']
        directory = self.root / 'builds' / rid
        package = directory / 'package.zip'
        package.write_bytes(b'full-package' * 2048)
        release['package'].update(size=package.stat().st_size, sha256=hashlib.sha256(package.read_bytes()).hexdigest())
        feed = directory / 'feed.json'
        feed.write_bytes(json.dumps({'version': release['version']}).encode())
        release['feed'].update(size=feed.stat().st_size, sha256=hashlib.sha256(feed.read_bytes()).hexdigest())
        WRITE(directory / 'release.json', target)
        stage = self.root / 'native'
        archive = stage / 'delta' / rid / 'deltas' / (sid + '.zip')
        archive.parent.mkdir(parents=True)
        with zipfile.ZipFile(archive, 'w') as output:
            output.writestr('delta.json', json.dumps(dict(schemaVersion=1, platform='darwin', arch=release['arch'],
                sourceReleaseId=sid, targetReleaseId=rid, sourcePackageSHA256=source['package']['sha256'],
                targetPackageSHA256=release['package']['sha256'])))
        WRITE(stage / 'records/macos' / sid / 'release.json', old)
        WRITE(stage / 'evidence/macos' / (sid + '.json'), dict(passed=True, sourceReleaseId=sid, targetReleaseId=rid))
        current = self.root / 'current'
        shutil.copytree(directory, current / rid)
        with self.assertRaisesRegex(ValueError, 'retired|unsupported|pair|delta'):
            sidecar['finalize'](current, stage, 'macos')
        self.assertFalse((stage / 'delta' / rid / 'feed.json').exists())
        self.assertFalse((current / rid / 'deltas').exists())

    def test_windows_publication_retains_the_original_sealed_directories(self):
        delta = runpy.run_path(str(HERE / 'desktop_delta_feed.py'))
        record = self.build('1.0.0', 'windows', BASE + 'updates/windows/policy.json')
        release = record['release']
        rid = release['releaseId']
        current = self.root / 'builds'
        folder = current / rid
        stage = self.root / 'verification'
        proof = dict(releaseId=rid, packageSHA256=release['package']['sha256'],
                     installedManifestSHA256=release['installedManifest']['sha256'], emptyDirectories=['sealed'])
        index = delta['windows_inventory'](release, proof)
        feed = delta['feed_bytes']({'version': release['version'], 'windowsInventory': index})
        (folder / 'feed.json').write_bytes(feed)
        release['feed'].update(size=len(feed), sha256=hashlib.sha256(feed).hexdigest())
        WRITE(folder / 'release.json', record)
        WRITE(folder / 'delta-build.json', {**proof, 'emptyDirectories': ['changed']})
        with self.assertRaisesRegex(ValueError, 'inventory|metadata|build proof'):
            delta['finalize'](current, stage, 'windows')
        WRITE(folder / 'delta-build.json', proof)
        updated = delta['finalize'](current, stage, 'windows')
        altered = delta['feed_bytes']({'version': release['version'], 'windowsInventory': {**index, 'emptyDirectories': ['changed']}})
        (stage / 'delta' / rid).mkdir(parents=True, exist_ok=True)
        (stage / 'delta' / rid / 'feed.json').write_bytes(altered)
        updated['release']['feed'].update(size=len(altered), sha256=hashlib.sha256(altered).hexdigest())
        WRITE(stage / 'windows-target.json', updated)
        with self.assertRaisesRegex(ValueError, 'inventory|metadata|build proof'):
            delta['overlay'](current, stage, 'windows')
        self.assertEqual((folder / 'feed.json').read_bytes(), feed)

    def test_shared_pointer_rejects_a_new_legacy_windows_release(self):
        url = BASE + 'updates/shared/policy.json'
        mac = self.build('1.0.0', 'darwin', url)
        self.publish(self.prepare('mac-first', mac))
        legacy = self.build('1.0.0', 'windows', url)
        legacy['config']['mode'] = 'official'
        del legacy['release']['installedManifest']
        rid = legacy['release']['releaseId']
        WRITE(self.root / 'builds' / rid / 'release.json', legacy)
        before = dict(self.remote)
        with self.assertRaisesRegex(PLAN.PlanError, 'Windows publication requires windows-policy'):
            self.prepare('legacy-windows', legacy)
        self.assertEqual(self.remote, before)

    def test_macos_publication_preserves_revocation_and_rejects_a_stale_concurrent_plan(self):
        url = BASE + 'updates/policy.json'
        a, b, c, revoked = [self.build(ver, 'darwin', url) for ver in ('1.0.0', '1.1.0', '1.2.0', '0.9.0')]
        seed = self.root / 'seed'
        for row in (a, revoked):
            WRITE(seed / 'records' / row['release']['releaseId'] / 'release.json', row)
        revoked_id = revoked['release']['releaseId']
        WRITE(seed / 'plan.json', {**CONTRACT['validity'](1), 'releaseIds': [r['release']['releaseId'] for r in (a, revoked)],
                                   'edges': [], 'revoked': [revoked_id]})
        self.sign(seed, seed)
        PLAN.publisher.publish(self.root / 'builds', seed / 'policy.json', seed / 'config.json', 'fixture/updates',
                               validator=self.validator, api=self, fetch=self.fetch, expected_policy_sha256='absent')
        first = self.prepare('mac-next', b, a)
        stale = self.prepare('mac-stale', c, a)
        self.publish(first)
        before = dict(self.remote)
        with self.assertRaises(ValueError):
            self.publish(stale)
        self.assertEqual(self.remote, before)
        self.client_check(a, b)
        verified = PLAN.verified_policy(self.validator, first / 'policy.json', first / 'config.json')
        self.assertIn(revoked_id, verified['revoked'])
        self.assertEqual({(e['sourceReleaseId'], e['targetReleaseId']) for e in verified['edges']},
                         {(a['release']['releaseId'], b['release']['releaseId'])})


if __name__ == '__main__':
    unittest.main()
