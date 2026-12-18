"""Exercise recovery from signed public history when the build artifact is unavailable."""

import base64
import copy
import hashlib
import io
import json
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.error import HTTPError
from urllib.request import OpenerDirector


SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parents[1]
FIXTURE = runpy.run_path(str(SCRIPTS / 'test_update_ci_plan.py'))
PLAN = FIXTURE['ci_plan']
PAIRS = runpy.run_path(str(SCRIPTS / 'verify-update-ci-pairs.py'))
PROBE = runpy.run_path(str(SCRIPTS / 'verify-update-format.py'))
write_json = FIXTURE['write_json']
# Synthetic Ed25519 test vector with a seed of 32 identical bytes.
PUBLIC = 'iojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w='
PRIVATE = ('-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIAEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEB\n'
           '-----END PRIVATE KEY-----\n')


def validity(sequence):
    now = datetime.now(timezone.utc).replace(microsecond=0)
    return {'policySequence': sequence, 'issuedAt': now.isoformat(), 'expiresAt': (now + timedelta(days=1)).isoformat()}


def build_validator(directory, *, unsigned=False):
    filename = 'unsigned-publisher' if unsigned else 'update-publisher'
    dest = directory / (filename + '.exe' if os.name == 'nt' else filename)
    supplied = 'LAZYMIND_TEST_UNSIGNED_UPDATE_PUBLISHER' if unsigned else 'LAZYMIND_TEST_UPDATE_PUBLISHER'
    if binary := os.environ.get(supplied):
        shutil.copy2(binary, dest)
    else:
        tags = ['-tags', 'lazymind_unsigned_test'] if unsigned else []
        subprocess.run(['go', 'build', *tags, '-o', str(dest), './cmd/update-publisher'],
                       cwd=ROOT / 'local/local-runtime-manager', check=True)
    return dest


class PublicBaselineTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temporary = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temporary.cleanup)
        cls.validator = build_validator(Path(temporary.name))

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.a, self.b = (FIXTURE['release_record'](v) for v in ('0.5.224', '0.5.225'))
        self.remote = {}
        for record in (self.a, self.b):
            record['config']['publicKeys'] = {'fixture': PUBLIC}
            for kind in ('package', 'feed', 'components'):
                descriptor = record['release'][kind]
                raw = (record['release']['releaseId'] + '/' + kind).encode()
                descriptor.update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
                self.remote[descriptor['url']] = raw
        self.a_id, self.b_id = (record['release']['releaseId'] for record in (self.a, self.b))
        write_json(self.root / 'prior-build' / self.a_id / 'release.json', self.a)
        write_json(self.root / 'current' / self.b_id / 'release.json', self.b)
        feed = self.b['release']['feed']
        (self.root / 'current' / self.b_id / 'feed.json').write_bytes(self.remote[feed['url']])
        write_json(self.root / 'initial-plan.json', {**validity(1), 'releaseIds': [self.a_id], 'edges': [], 'revoked': []})
        (self.root / 'key.pem').write_text(PRIVATE)
        subprocess.run([str(self.validator), 'sign', '--records', 'prior-build', '--plan', 'initial-plan.json',
                        '--key-id', 'fixture', '--key-file', 'key.pem', '--output', 'policy.json', '--config-output', 'public.json'],
                       cwd=self.root, check=True)
        self.policy_url = self.b['config']['policyURL']
        self.remote[self.policy_url] = (self.root / 'policy.json').read_bytes()
        shutil.rmtree(self.root / 'prior-build')
        self.report = {'sourceReleaseId': self.a_id, 'targetReleaseId': self.b_id, 'dataProfile': self.b['formatProfile'],
                       'passed': True, 'readOnly': True, 'sourceClasses': [self.a['componentDescriptor']],
                       'targetComponentsSHA256': self.b['release']['components']['sha256'], 'fixtureSHA256': 'b' * 64}

    def fetch(self, url, **_):
        return io.BytesIO(self.remote[url])

    def discover(self):
        PLAN.prepare(self.root / 'current', None, None, self.validator, self.root / 'discovery',
                     verify_source_only=True, fetch=self.fetch)
        return json.loads((self.root / 'discovery/pairs.json').read_text())

    def test_missing_run_artifact_selects_the_signed_latest_and_pins_its_envelope(self):
        pairs = self.discover()
        self.assertEqual(len(pairs), 1)
        self.assertIs(pairs[0]['baseline'], True)
        self.assertEqual(pairs[0]['sourceRelease'], self.a['release'])
        self.assertEqual((self.root / 'discovery/expected-policy-sha256').read_text().strip(),
                         hashlib.sha256(self.remote[self.policy_url]).hexdigest())

    def test_confirmed_404_allows_a_new_channel_but_never_a_network_error(self):
        def missing(url):
            self.assertEqual(url, self.policy_url)
            raise HTTPError(url, 404, 'not found', {}, None)
        PLAN.prepare(self.root / 'current', None, None, self.validator, self.root / 'first', fetch=missing)
        plan = json.loads((self.root / 'first/plan.json').read_text())
        self.assertEqual((plan['policySequence'], plan['releaseIds'], plan['edges']), (1, [self.b_id], []))
        self.assertEqual((self.root / 'first/expected-policy-sha256').read_text().strip(), 'absent')
        def unavailable(url):
            raise HTTPError(url, 503, 'unavailable', {}, None)
        with self.assertRaises((HTTPError, PLAN.PlanError)):
            PLAN.prepare(self.root / 'current', None, None, self.validator, self.root / 'unavailable', fetch=unavailable)
        self.assertFalse((self.root / 'unavailable/plan.json').exists())

    def test_native_verification_cli_distinguishes_absent_policy_from_unavailable_policy(self):
        for status in (404, 503):
            with self.subTest(status=status):
                output = self.root / f'verify-source-{status}'
                argv = ['prepare-update-ci-plan.py', '--verify-source-only', '--current', str(self.root / 'current'),
                        '--validator', str(self.validator), '--output-dir', str(output)]
                error = HTTPError(self.policy_url, status, 'fixture HTTP response', {}, None)
                with patch.object(sys, 'argv', argv), patch.object(OpenerDirector, 'open', side_effect=error) as fetch:
                    if status == 404:
                        PLAN.main()
                        self.assertEqual(json.loads((output / 'pairs.json').read_text()), [])
                        self.assertEqual((output / 'expected-policy-sha256').read_text().strip(), 'absent')
                    else:
                        with self.assertRaises(SystemExit) as stopped:
                            PLAN.main()
                        self.assertNotEqual(stopped.exception.code, 0)
                        self.assertFalse((output / 'pairs.json').exists())
                        self.assertFalse((output / 'expected-policy-sha256').exists())
                    fetch.assert_called_once_with(self.policy_url, timeout=60)

    def test_reconstruction_downloads_signed_files_and_requires_native_baseline_success(self):
        # Give the native job the plan it would receive after successful signature verification.
        discovery = self.root / 'discovery'
        pair = {'sourceReleaseId': self.a_id, 'targetReleaseId': self.b_id, 'sourceRelease': self.a['release'],
                'dataProfile': self.b['formatProfile'], 'baseline': True}
        write_json(discovery / 'pairs.json', [pair])
        (discovery / 'expected-policy-sha256').write_text(hashlib.sha256(self.remote[self.policy_url]).hexdigest() + '\n')
        evidence = self.root / 'verification'
        def native(command, *, check):
            self.assertTrue(check)
            args = lambda flag: Path(command[command.index(flag) + 1])
            self.assertIn('--published-source', command, 'the baseline GitHub artifact expired')
            published = json.loads(args('--published-source').read_text())
            self.assertEqual(published, self.a['release'])
            with tempfile.TemporaryDirectory() as directory, patch.object(OpenerDirector, 'open', side_effect=self.fetch):
                package, catalog = PROBE['download_source'](published, self.b, Path(directory))
                self.assertEqual(package.read_bytes(), self.remote[published['package']['url']])
                self.assertEqual(catalog.read_bytes(), self.remote[published['components']['url']])
            # Native execution itself is exercised by the separate host-specific index probe.
            write_json(args('--source-record-output'), self.a)
            write_json(args('--output'), self.report)
        with patch.object(subprocess, 'run', side_effect=native):
            PAIRS['verify_pairs'](discovery, self.root / 'current', evidence, 'macos', False)
        def prepare(output):
            PLAN.prepare(self.root / 'current', evidence / 'records', evidence / 'evidence', self.validator,
                         self.root / output, fetch=self.fetch)
        prepare('accepted')
        edges = json.loads((self.root / 'accepted/plan.json').read_text())['edges']
        self.assertEqual([(edge['sourceReleaseId'], edge['targetReleaseId']) for edge in edges], [(self.a_id, self.b_id)])
        report = next((evidence / 'evidence').rglob('*.json'))
        write_json(report, {'sourceReleaseId': self.a_id, 'targetReleaseId': self.b_id, 'passed': False, 'reason': 'index_incompatible'})
        with self.assertRaises(PLAN.PlanError):
            prepare('failed')
        self.assertFalse((self.root / 'failed/plan.json').exists())

    def test_all_sources_are_verified_without_requesting_pair_archives(self):
        versions = ['0.5.9', '0.5.100', '0.5.10-rc.2', '0.5.10', '0.5.8', '0.5.10-rc.10', '0.5.99']
        pairs = []
        for version in versions:
            release = FIXTURE['release_record'](version)['release']
            pairs.append({'sourceRelease': release, 'sourceReleaseId': release['releaseId'],
                          'targetReleaseId': self.b_id, 'baseline': version == '0.5.100'})
        discovery = self.root / 'discovery'
        write_json(discovery / 'pairs.json', pairs)
        (discovery / 'expected-policy-sha256').write_text('a' * 64)
        requests = {}

        def native(command, *, check):
            source = Path(command[command.index('--published-source') + 1])
            version = json.loads(source.read_bytes())['version']
            requests[version] = '--delta-output' in command
            write_json(Path(command[command.index('--output') + 1]), {'passed': True})

        with patch.object(subprocess, 'run', side_effect=native):
            PAIRS['verify_pairs'](discovery, self.root / 'current', self.root / 'verification', 'macos', False)
        self.assertEqual(set(requests), set(versions))
        self.assertFalse(any(requests.values()), requests)

    def test_mac_forward_evidence_still_binds_both_packages_without_a_pair_archive(self):
        source = FIXTURE['release_record']('0.5.1')
        target = FIXTURE['release_record']('0.5.2')
        target['formatProfile'] = 'format-v2-' + '8' * 64
        current = self.root / 'target'
        write_json(current / 'release.json', target)
        old, new = source['release'], target['release']
        identity = dict(sourceReleaseId=old['releaseId'], targetReleaseId=new['releaseId'],
                        sourceDataProfile=source['formatProfile'], dataProfile=target['formatProfile'])
        pins = dict(sourcePackageSHA256=old['package']['sha256'], targetPackageSHA256=new['package']['sha256'])
        for fault in ('valid', 'failed', *identity, *pins):
            report = dict(**identity, passed=fault != 'failed', packagePair=pins.copy())
            if fault in pins:
                report['packagePair'][fault] = '0' * 64
            elif fault in identity:
                report[fault] = 'different'
            def generate(args):
                write_json(args.source_record_output, source)
                write_json(args.output, report)
            def verify():
                scratch = self.root / fault / "work"
                scratch.mkdir(parents=True)
                PAIRS['verify_macos_index']({**PROBE, 'generate_evidence': generate}, self.root / fault, current,
                                           old, scratch, False, None)
            with self.subTest(fault=fault):
                if fault == 'valid':
                    verify()
                else:
                    with self.assertRaises(ValueError):
                        verify()

    def test_historical_windows_download_checks_manifest_and_catalog_bounds_separately(self):
        record = FIXTURE['release_record']('0.5.1', 'windows')
        release = record['release']
        record['config']['mode'] = 'windows-policy'
        release['installedManifest'] = dict(release['components'], url=FIXTURE['BASE'] + 'installed-manifest.json')
        files = [{'path': 'LazyMind.exe', 'sha256': 'a' * 64, 'size': 42}]
        body = {key: release[key] for key in ('releaseId', 'version', 'platform', 'arch')}
        body.update(schemaVersion=1, kind='windows-installed-manifest', files=files)
        envelope = json.dumps({'payload': base64.b64encode(json.dumps(body).encode()).decode()}).encode()
        for field, size, ok in [('installedManifest', 4 << 20, True), ('installedManifest', (4 << 20) + 1, False),
                                ('components', (1 << 20) + 1, False)]:
            data = {key: b'x' * (size if key == field else 3) for key in ('package', 'components', 'installedManifest')}
            if field == 'installedManifest':
                data[field] = envelope.ljust(size, b' ')
            for key, raw in data.items():
                artifact = release[key]
                artifact.update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
                self.remote[artifact['url']] = raw
            with self.subTest(field=field, size=size), tempfile.TemporaryDirectory() as tmp, patch.object(OpenerDirector, 'open', side_effect=self.fetch):
                directory = Path(tmp)
                if ok:
                    PROBE['download_source'](release, record, directory)
                    self.assertEqual(PROBE['windows_manifest_inventory'](directory, release), files)
                    with self.assertRaisesRegex(ValueError, 'size limit'):
                        PROBE['load_json'](directory / 'installed-manifest.json')
                else:
                    with self.assertRaisesRegex(ValueError, 'size limit'):
                        PROBE['download_source'](release, record, directory)

    def test_public_recovery_requires_a_verified_signature(self):
        envelope = json.loads(self.remote[self.policy_url])
        envelope['signature'] = 'AA=='  # Other well-formed record fields must not bypass the signature check.
        self.remote[self.policy_url] = json.dumps(envelope).encode()
        with self.assertRaisesRegex(PLAN.PlanError, 'verification failed'):
            self.discover()
        self.assertFalse((self.root / 'discovery/pairs.json').exists())

    def test_shared_adhoc_tracks_verify_their_own_history_with_the_real_signer(self):
        validator = build_validator(self.root, unsigned=True)
        configs, policies = {}, {}
        for track in ('branch', 'tag'):
            directory = self.root / track
            base = FIXTURE['BASE'] + f'updates/unsigned-test/in-place/{track}/'
            for original, dest in ((self.a, 'first'), (self.b, 'next')):
                record = copy.deepcopy(original)
                record['config'].update(mode='unsigned-test', audience='personal', channel='personal-test',
                                        policyURL=base + 'policy.json', signingIdentity='adhoc',
                                        trustDomain='inplace-' + track + '-fixture')
                record['release']['signingIdentity'] = 'adhoc'
                for kind in ('package', 'feed', 'components'):
                    descriptor = record['release'][kind]
                    descriptor['url'] = base + 'releases/' + descriptor['url'].split('/releases/', 1)[1]
                write_json(directory / dest / record['release']['releaseId'] / 'release.json', record)
            envelope = directory / 'signed.json'
            subprocess.run([str(validator), 'sign', '--records', str(directory / 'first'), '--plan',
                            str(self.root / 'initial-plan.json'), '--key-id', 'fixture', '--key-file',
                            str(self.root / 'key.pem'), '--output', str(envelope),
                            '--config-output', str(directory / 'public.json')], check=True)
            configs[track] = record['config']['policyURL']
            policies[track] = envelope.read_bytes()
        for track, other in (('tag', 'branch'), ('branch', 'tag')):
            directory = self.root / track
            for origin in (track, other):
                def fetch(url):
                    self.assertEqual(url, configs[track])
                    return io.BytesIO(policies[origin])
                output = directory / ('check-' + origin)
                args = (directory / 'next', None, None, validator, output)
                if origin == track:
                    PLAN.prepare(*args, verify_source_only=True, unsigned_test=True, fetch=fetch)
                    baseline, = json.loads((output / 'pairs.json').read_text())
                    self.assertTrue(baseline['baseline'])
                    self.assertEqual((baseline['sourceReleaseId'], baseline['targetReleaseId']), (self.a_id, self.b_id))
                else:
                    with self.assertRaisesRegex(PLAN.PlanError, 'verification failed'):
                        PLAN.prepare(*args, verify_source_only=True, unsigned_test=True, fetch=fetch)
                    self.assertFalse(output.exists())

    def test_failed_unsigned_source_record_cannot_replace_the_configured_trust_key(self):
        validator = build_validator(self.root, unsigned=True)
        source, current = 'failed-source', 'trusted-target'
        prefix = 'updates/unsigned-test/demo/in-place/round-41/'
        url = FIXTURE['BASE'] + prefix + 'policy.json'
        for record, directory in [(self.a, source), (self.b, current)]:
            record['config'].update(mode='unsigned-test', audience='personal', channel='personal-test', policyURL=url,
                                    signingIdentity='adhoc', trustDomain='inplace-41-' + 'a' * 64)
            record['release']['signingIdentity'] = 'adhoc'
            for kind in ('package', 'feed', 'components'):
                artifact = record['release'][kind]
                artifact['url'] = artifact['url'].replace('/updates/releases/', '/' + prefix + 'releases/')
            if directory == current:
                record['config']['publicKeys'] = {'fixture': 'gTl3Dqh9F19Wo1Rmw0x+zMuNipG07jeiXfYPW4/Js5Q='}
            write_json(self.root / directory / record['release']['releaseId'] / 'release.json', record)
        subprocess.run([str(validator), 'sign', '--records', source, '--plan', 'initial-plan.json',
                        '--key-id', 'fixture', '--key-file', 'key.pem', '--output', 'foreign-envelope.json',
                        '--config-output', 'foreign-config.json'], cwd=self.root, check=True)
        # This policy is genuinely signed and verifies with the failed build's key.
        subprocess.run([str(validator), 'verify', '--historical', '--config', 'foreign-config.json',
                        '--envelope', 'foreign-envelope.json'], cwd=self.root, check=True, stdout=subprocess.DEVNULL)
        self.remote[url] = (self.root / 'foreign-envelope.json').read_bytes()
        with self.assertRaisesRegex(PLAN.PlanError, 'verification failed'):
            PLAN.prepare(self.root / current, self.root / source, None, validator, self.root / 'untrusted',
                         verify_source_only=True, unsigned_test=True, fetch=self.fetch)
        self.assertFalse((self.root / 'untrusted/pairs.json').exists())

    def test_recovered_public_package_must_match_the_signed_hash(self):
        package = self.a['release']['package']
        self.remote[package['url']] = b'x' * package['size']
        with tempfile.TemporaryDirectory() as directory, patch.object(OpenerDirector, 'open', side_effect=self.fetch):
            with self.assertRaisesRegex(ValueError, 'SHA-256'):
                PROBE['download_source'](self.a['release'], self.b, Path(directory))

if __name__ == '__main__':
    unittest.main()
