"""Exercise compatibility outcomes and integrity checks for historical sources."""

from contextlib import closing, nullcontext, redirect_stderr, redirect_stdout
from http.client import BadStatusLine
import hashlib
import io
import json
from pathlib import Path
import plistlib
import runpy
import sqlite3
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from urllib.request import OpenerDirector
import zipfile


PROBE = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
BASE = 'https://modelscope.cn/datasets/fixture/repository/resolve/master/updates'


def stage(root, version, cluster=False, core_format=None):
    root.mkdir()
    rid = f'darwin-arm64-{version}'
    release = dict(releaseId=rid, version=version, platform='darwin', arch='arm64', signingIdentity='ABCDEFGHIJ',
                   updaterProtocol=2, minUpdaterProtocol=2, minimumSystemVersion='13.0.0')
    config = {key: release[key] for key in ('releaseId', 'version', 'platform', 'arch', 'signingIdentity', 'updaterProtocol')}
    config.update(mode='official', audience='official', channel='stable', trustDomain='fixture',
                  policyURL=BASE + '/stable.json', allowedOrigins=['https://modelscope.cn'],
                  publicKeys={'fixture': 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='})
    if version == '0.5.222':
        config['publicKeys']['older'] = 'AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE='
    revision = hashlib.sha256(version.encode()).hexdigest()
    rag = dict(id='rag', tag=revision, revision=revision, pythonAbi='cp311', baseFingerprint='b' * 64,
               platform='darwin', arch='arm64', packages={'milvus-lite': '3.0'})
    bundle = root / f'rag-{version}.zip'
    with zipfile.ZipFile(bundle, 'w') as archive:
        archive.writestr('bundle-manifest.json', json.dumps(rag))
        archive.writestr('site-packages/libfixture.dylib', bytes.fromhex('feedfacf') + version.encode())
    rag.update(filename=bundle.name, sizeBytes=bundle.stat().st_size, sha256=hashlib.sha256(bundle.read_bytes()).hexdigest(),
               url=f'{BASE}/components/{bundle.name}', unpackedBytes=4096)
    entries = {'rag': rag}
    if cluster:
        entries['cluster'] = {**rag, 'id': 'cluster'}
    catalog = json.dumps(dict(schemaVersion=1, platform='darwin', arch='arm64', components=entries)).encode()
    identity = {key: config[key] for key in ('releaseId', 'version', 'platform', 'arch', 'signingIdentity', 'mode')}
    manifest = json.dumps({'version': version}).encode()
    families = {name: 'a' * 64 for name in
                ('auth', 'auth-state', 'channel', 'core', 'core-state', 'lazyllm', 'scan', 'scan-state', 'segments')}
    if core_format is not None:
        families['core'] = core_format
    recipe = json.dumps({'version': 2, 'families': families, 'segments': [], 'lazyllmVariants': None},
                        separators=(',', ':')).encode()
    with zipfile.ZipFile(root / 'package.zip', 'w') as archive:
        archive.writestr('LazyMind.app/Contents/Info.plist', plistlib.dumps({'CFBundleIdentifier': 'ai.lazymind.desktop'}))
        resources = 'LazyMind.app/Contents/Resources/'
        for name, contents in {
            'app-update.yml': json.dumps({'lazymind': {**identity, 'protocol': 2}}),
            'runtime/config/update-format-v2.json': recipe, 'runtime/config/python-components.json': catalog,
            'runtime/manifest.json': manifest, 'runtime/deps/python/algorithm/bin/python': version,
            'runtime/bin/lazymind-update-helper': json.dumps({'status': 'enabled', 'config': config}),
        }.items():
            archive.writestr(resources + name, contents)
    for field, filename, content in [('package', 'package.zip', (root / 'package.zip').read_bytes()), ('components', 'components.json', catalog),
                                     ('feed', 'feed.json', b'{}')]:
        (root / filename).write_bytes(content)
        release[field] = dict(url=f'{BASE}/releases/{rid}/{filename}', size=len(content), sha256=hashlib.sha256(content).hexdigest())
    release['package']['unpackedBytes'] = 16384
    record = dict(config=config, release=release, manifestSHA256=hashlib.sha256(manifest).hexdigest(),
                  formatProfile='format-v2-' + hashlib.sha256(recipe).hexdigest(), componentDescriptor=rag)
    (root / 'release.json').write_text(json.dumps(record))
    return release


class HistoricalEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.object(sys, 'platform', 'darwin'))
        self.enterContext(patch.object(PROBE['platform'], 'machine', return_value='arm64'))

    def pair(self, *, cluster=False, target_core_format=None):
        args = SimpleNamespace(source=self.root / 'source', target=self.root / 'target', output=self.root / 'report.json',
                               published_source=self.root / 'published.json', source_record_output=self.root / 'source-record.json',
                               unsigned_test=False, source_components_dir=None, target_components_dir=None)
        args.published_source.write_text(json.dumps(stage(args.source, '0.5.222', cluster=cluster)))
        stage(args.target, '0.5.224', core_format=target_core_format)
        return args

    def historical_cli(self, args):
        return ['verify-update-format.py', '--published-source', str(args.published_source), '--target', str(args.target),
                '--source-record-output', str(args.source_record_output), '--output', str(args.output)]

    def test_verified_published_source_writes_its_record_and_an_old_to_new_report(self):
        self.verify_published_pair(self.pair())

    def test_new_core_schema_allows_the_native_index_compatibility_probe(self):
        self.verify_published_pair(self.pair(target_core_format='b' * 64))

    def test_forward_report_requires_the_isolated_core_migration_and_original_index(self):
        shape_hash = runpy.run_path(str(Path(__file__).with_name('generate-update-format.py')))['shape_hash']
        original_schema = """
            CREATE TABLE default_datasets (id INTEGER PRIMARY KEY, dataset_id TEXT NOT NULL,
                dataset_name TEXT NOT NULL, create_user_id TEXT NOT NULL, create_user_name TEXT NOT NULL,
                created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
            CREATE TABLE schema_migrations (version INTEGER, dirty INTEGER);
            INSERT INTO schema_migrations VALUES (1, 0);
            CREATE TABLE schema_migration_history (version INTEGER, name TEXT);
            INSERT INTO schema_migration_history VALUES (1, 'initial');
        """
        added_migrations = """
            ALTER TABLE default_datasets ADD COLUMN a INTEGER NOT NULL DEFAULT 1;
            ALTER TABLE default_datasets ADD COLUMN b INTEGER NOT NULL DEFAULT 2;
            UPDATE schema_migrations SET version = 3;
            INSERT INTO schema_migration_history VALUES (2, 'add_a'), (3, 'add_b');
        """
        cases = [(platform, 'passed') for platform in ('windows', 'darwin')] + [
            ('windows', outcome) for outcome in ('migration failed', 'data lost', 'other family changed',
                                                 'index unreadable', 'index modified', 'reuse Core proof', 'changed Core input')
        ]
        for platform, outcome in cases:
            with self.subTest(platform=platform, outcome=outcome), tempfile.TemporaryDirectory(dir=self.root) as temp:
                root = Path(temp)
                source, target = [], []
                for version, core_digest, records in [('A', 'a', source), ('C', 'c', target)]:
                    resources = root / version
                    config = resources / 'runtime' / 'config'
                    config.mkdir(parents=True)
                    migrations = config.parent / 'app' / 'backend' / 'core' / 'migrations'
                    migrations.mkdir(parents=True)
                    (migrations / '1_initial.up.sql').write_text(original_schema, encoding='utf-8')
                    if version == 'C':
                        (migrations / '2_add_columns.up.sql').write_text(added_migrations, encoding='utf-8')
                    with sqlite3.connect(':memory:') as fixture:
                        fixture.executescript(original_schema)
                        if version == 'C':
                            fixture.executescript(added_migrations)
                        schema_sha = shape_hash(fixture, core=True)[0]
                    auth_digest = 'e' if outcome == 'other family changed' and version == 'C' else 'b'
                    recipe = {'version': 2, 'families': {'core': schema_sha, 'auth': auth_digest * 64},
                              'segments': [], 'lazyllmVariants': None}
                    (config / 'update-format-v2.json').write_text(json.dumps(recipe))
                    release = {'releaseId': version, 'platform': platform,
                               'package': {'sha256': core_digest * 64}, 'components': {'sha256': 'd' * 64}}
                    mode = 'windows-policy' if platform == 'windows' else 'official'
                    record = {'release': release, 'config': {'mode': mode, 'releaseId': version},
                              'formatProfile': PROBE['format_profile'](config.parent)}
                    records.extend((record, resources))
                source, old_resources = source
                target, new_resources = target
                target_catalog = root / 'target-catalog.json'
                old_catalog = root / 'old-catalog.json'
                entry = {'tag': 'fixture', 'pythonAbi': 'cp311', 'baseFingerprint': 'b' * 64, 'packages': {'test': '1'}}
                components = {'rag': entry}
                args = SimpleNamespace(source=None, target=root / 'current', output=root / 'evidence.json',
                                       published_source=root / 'published.json', source_record_output=root / 'source.json',
                                       unsigned_test=False, source_components_dir=None, target_components_dir=None,
                                       core_forward=True, core_proof_cache={})
                args.published_source.write_text(json.dumps(source['release']))
                native = Mock(side_effect=lambda _, release, *a, **kw: nullcontext(
                    old_resources if release == source['release'] else new_resources))
                steps = []
                index_steps = []
                changed_input = False

                def core_fixture_command(command, *, cwd, **unused):
                    producer, database = map(Path, command)
                    self.assertEqual(producer, root / 'producer.exe')
                    steps.append((Path(cwd), database))
                    self.assertNotEqual(database.parent, Path(cwd))
                    with closing(sqlite3.connect(database)) as fixture, fixture:
                        if Path(cwd).is_relative_to(old_resources):
                            fixture.executescript(original_schema)
                        elif outcome != 'migration failed' and not changed_input:
                            fixture.executescript(added_migrations)
                            if outcome == 'data lost':
                                fixture.execute('DELETE FROM default_datasets')
                    return subprocess.CompletedProcess(command, 0, '', '')

                def index_worker(python, action, fixture, *unused):
                    index_steps.append((python, action, fixture))
                    if action == 'create-index':
                        fixture.mkdir()
                        (fixture / 'index').write_text('historical fixture')
                    else:
                        self.assertEqual((fixture / 'index').read_text(), 'historical fixture')
                        if outcome == 'index modified':
                            (fixture / 'index').write_text('changed during upgrade')
                    return outcome != 'index unreadable' or action == 'create-index'

                state = PROBE['generate_evidence'].__globals__
                with patch.dict(state, release_inputs=lambda *a: (target, 'target.exe', target_catalog, components),
                                load_script=Mock(), download_source=lambda *a, **kw: ('old.exe', old_catalog),
                                release_catalog=lambda *a: (components, entry), materialized_app=native,
                                inspect_runtime=lambda resources, *a, **kw: (source, resources / 'runtime', 'old-python'),
                                verify_runtime=lambda resources, *a: (resources / 'runtime', 'new-python'),
                                check_pair=lambda *a: None, extract_overlay=Mock(), index_worker=index_worker,
                                build_core_fixture_producer=lambda _: root / 'producer.exe'), \
                        patch.object(subprocess, 'run', side_effect=core_fixture_command):
                    produces_report = outcome in ('passed', 'index unreadable', 'index modified',
                                                  'reuse Core proof', 'changed Core input')
                    if produces_report:
                        PROBE['generate_evidence'](args)
                        if outcome in ('reuse Core proof', 'changed Core input'):
                            source['release'] = {**source['release'], 'releaseId': 'B',
                                                 'package': {'sha256': 'e' * 64}}
                            source['config']['releaseId'] = 'B'
                            args.published_source.write_text(json.dumps(source['release']))
                            second = SimpleNamespace(**{**vars(args), 'source_record_output': root / 'second-source.json',
                                                        'output': root / 'second-evidence.json'})
                            if outcome == 'changed Core input':
                                changed_input = True
                                migration = old_resources / 'runtime/app/backend/core/migrations/1_initial.up.sql'
                                migration.write_text(original_schema + '\n-- new published SQL bytes\n', encoding='utf-8')
                                with self.assertRaisesRegex(ValueError, 'Core fixture.*fingerprint'):
                                    PROBE['generate_evidence'](second)
                                self.assertFalse(second.output.exists())
                                self.assertFalse(second.source_record_output.exists())
                            else:
                                PROBE['generate_evidence'](second)
                                args = second
                    else:
                        error = {'other family changed': 'Only Core', 'migration failed': 'Core fixture.*fingerprint',
                                 'data lost': 'Core fixture.*original row'}[outcome]
                        with self.assertRaisesRegex(ValueError, error):
                            PROBE['generate_evidence'](args)
                directories = [r / 'runtime' / 'app' / 'backend' / 'core' for r in (old_resources, new_resources)]
                expected_steps = (directories[:1] if outcome == 'other family changed'
                                  else directories * (2 if outcome == 'changed Core input' else 1))
                self.assertEqual([step[0] for step in steps], expected_steps)
                for i in range(len(steps) // 2):
                    self.assertEqual(steps[2 * i][1], steps[2 * i + 1][1])
                self.assertEqual(args.output.exists(), produces_report)
                self.assertEqual(args.source_record_output.exists(), produces_report)
                if produces_report:
                    report = json.loads(args.output.read_text())
                    pairs = 2 if outcome == 'reuse Core proof' else 1
                    expected_index = [('old-python', 'create-index'), ('new-python', 'read-index')] * pairs
                    if outcome == 'changed Core input':
                        expected_index.append(('old-python', 'create-index'))
                    self.assertEqual([(python, action) for python, action, _ in index_steps], expected_index)
                    for i in range(pairs):
                        self.assertEqual(index_steps[2 * i][2], index_steps[2 * i + 1][2])
                    self.assertEqual(report['passed'], outcome in ('passed', 'reuse Core proof', 'changed Core input'))
                    if report['passed']:
                        self.assertEqual(report['coreMigration'], {
                            'sourcePackageSHA256': 'a' * 64 if outcome == 'changed Core input' else source['release']['package']['sha256'],
                            'targetPackageSHA256': target['release']['package']['sha256'],
                        })
                    else:
                        self.assertEqual(report['reason'], 'index_incompatible')
                        self.assertNotIn('coreMigration', report)

    def verify_published_pair(self, args):
        source = json.loads((args.source / 'release.json').read_text())
        target = json.loads((args.target / 'release.json').read_text())
        (args.source / 'release.json').unlink()
        assets = {source['release'][field]['url']: (args.source / name).read_bytes()
                  for field, name in [('package', 'package.zip'), ('components', 'components.json'), ('feed', 'feed.json')]}
        for record, root in [(source, args.source), (target, args.target)]:
            rag = record['componentDescriptor']
            assets[rag['url']] = (root / rag['filename']).read_bytes()
        requested, workers = [], []
        measured_fixture = None

        def fetch(request, *unused, **kwargs):
            url = request if isinstance(request, str) else request.full_url
            requested.append(url)
            return io.BytesIO(assets[url])

        def native(command, **kwargs):
            nonlocal measured_fixture
            executable = Path(command[0]).name
            stdout, stderr = '', ''
            if executable == 'ditto':
                with zipfile.ZipFile(command[-2]) as archive:
                    archive.extractall(command[-1])
            elif executable == 'codesign':
                stderr = 'TeamIdentifier=ABCDEFGHIJ\nAuthority=Developer ID Application: Fixture'
            elif executable == 'lazymind-update-helper' and command[1:] == ['config']:
                stdout = Path(command[0]).read_text()
            elif executable == 'python' and '--worker' in command:
                action = command[command.index('--worker') + 1]
                fixture = Path(command[command.index('--fixture') + 1])
                overlay = Path(command[command.index('--overlay') + 1])
                version = Path(command[0]).read_text()
                self.assertEqual((overlay / 'libfixture.dylib').read_bytes()[4:].decode(), version)
                workers.append((action, version, fixture))
                if action == 'create-index':
                    fixture.mkdir()
                    (fixture / 'index').write_text(version)
                    measured_fixture = PROBE['fixture_fingerprint'](fixture)
                elif action == 'read-index':
                    self.assertEqual((fixture / 'index').read_text(), '0.5.222')
                else:
                    self.fail(f'Unexpected worker command {action}')
                stdout = '{"id":2}'
            else:
                self.fail(f'Unexpected native command {command}')
            return subprocess.CompletedProcess(command, 0, stdout, stderr)

        with patch.object(sys, 'argv', self.historical_cli(args)), patch.object(OpenerDirector, 'open', side_effect=fetch), \
                patch.object(subprocess, 'run', side_effect=native):
            PROBE['main']()
        self.assertTrue({source['release'][kind]['url'] for kind in ('package', 'components')} <= set(requested))
        self.assertEqual([(cmd, version) for cmd, version, _ in workers], [('create-index', '0.5.222'), ('read-index', '0.5.224')])
        self.assertEqual(workers[0][2], workers[1][2])
        self.assertEqual(json.loads(args.source_record_output.read_text()), source)
        report = json.loads(args.output.read_text())
        self.assertIs(report['passed'], True)
        self.assertIs(report['readOnly'], True)
        self.assertEqual((report['sourceReleaseId'], report['targetReleaseId']), ('darwin-arm64-0.5.222', 'darwin-arm64-0.5.224'))
        self.assertEqual(report['dataProfile'], target['formatProfile'])
        if source['formatProfile'] != target['formatProfile']:
            self.assertEqual(report['sourceDataProfile'], source['formatProfile'])
        self.assertEqual(report['fixtureSHA256'], measured_fixture)
        self.assertEqual(report['targetComponentsSHA256'], target['release']['components']['sha256'])
        self.assertEqual(report['sourceClasses'], [{key: source['componentDescriptor'][key]
                                                   for key in ('tag', 'baseFingerprint', 'pythonAbi', 'packages')}])

    def test_removed_component_is_reported_for_the_historical_pair_only(self):
        args = self.pair(cluster=True)
        with patch.object(args, 'published_source', None):
            with self.assertRaisesRegex(ValueError, 'removed'):
                PROBE['generate_evidence'](args)
        self.assertFalse(args.output.exists())
        PROBE['generate_evidence'](args)
        self.assertEqual(json.loads(args.output.read_text()), {
            'sourceReleaseId': 'darwin-arm64-0.5.222', 'targetReleaseId': 'darwin-arm64-0.5.224',
            'passed': False, 'reason': 'component_removed',
        })

    def test_native_timeout_stops_verification_without_a_report(self):
        args = self.pair()
        materialize = Mock(side_effect=subprocess.TimeoutExpired('codesign', 90))
        with patch.dict(PROBE['generate_evidence'].__globals__, materialized_app=materialize):
            with self.assertRaises(subprocess.TimeoutExpired):
                PROBE['generate_evidence'](args)
        materialize.assert_called_once()
        self.assertFalse(args.output.exists())

    def test_malformed_http_response_fails_at_download_without_leaking_response_text(self):
        args = self.pair()
        log = io.StringIO()
        with patch.object(sys, 'argv', self.historical_cli(args)), \
                patch.object(OpenerDirector, 'open', side_effect=BadStatusLine('sensitive-response')), \
                redirect_stdout(log), redirect_stderr(log), self.assertRaises(SystemExit) as stopped:
            runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')), run_name='__main__')
        self.assertEqual(stopped.exception.code, 1)
        self.assertIn('failed source.download: BadStatusLine', log.getvalue())
        self.assertNotIn('sensitive-response', log.getvalue())
        self.assertFalse(args.output.exists())

    def test_damaged_historical_download_never_reaches_the_native_probe(self):
        args = self.pair()
        source = json.loads(args.published_source.read_text())
        argv = self.historical_cli(args)
        for field, wrong_size in [('package', False), ('components', False), ('package', True)]:
            with self.subTest(field=field, wrong_size=wrong_size):
                damaged_url = source[field]['url']
                requested = []

                def fetch(request, *unused, **kwargs):
                    url = request if isinstance(request, str) else request.full_url
                    requested.append(url)
                    content = (args.source / url.rsplit('/', 1)[1]).read_bytes()
                    if url == damaged_url:
                        content = content + b'!' if wrong_size else b'!' + content[1:]
                    return io.BytesIO(content)

                with patch.object(sys, 'argv', argv), patch.object(OpenerDirector, 'open', side_effect=fetch), \
                        patch.object(subprocess, 'run', side_effect=AssertionError('Executed an unverified package')), \
                        patch('time.sleep'), self.assertLogs('desktop-update-publication') as log:
                    with self.assertRaises(ValueError):
                        PROBE['main']()
                self.assertEqual(requested.count(damaged_url), 3)
                name = damaged_url.rsplit('/', 1)[1]
                mismatch = 'size mismatch' if wrong_size else 'SHA-256 hash mismatch'
                self.assertIn(f'Read of {name} failed (attempt 3/3): Artifact {mismatch}', log.output[-1])
                self.assertFalse(args.output.exists())
                self.assertFalse(args.source_record_output.exists())

    def test_short_historical_download_is_retried_without_reusing_partial_bytes(self):
        args = self.pair()
        source = json.loads(args.published_source.read_text())
        target = json.loads((args.target / 'release.json').read_text())
        destination = self.root / 'download'
        destination.mkdir()
        requested = []

        def fetch(url, **kwargs):
            name = url.rsplit('/', 1)[1]
            requested.append(name)
            raw = (args.source / name).read_bytes()
            if name == 'package.zip' and requested.count(name) == 1:
                raw = raw[:-1]
            return io.BytesIO(raw)

        with patch.object(OpenerDirector, 'open', side_effect=fetch), patch('time.sleep'), \
                self.assertLogs('desktop-update-publication') as log:
            package, _ = PROBE['download_source'](source, target, destination)
        self.assertEqual(requested, ['components.json', 'package.zip', 'package.zip'])
        self.assertEqual(package.read_bytes(), (args.source / package.name).read_bytes())
        self.assertIn('Retrying read of package.zip after attempt 1/3: Artifact size mismatch', log.output[0])


if __name__ == '__main__':
    unittest.main()
