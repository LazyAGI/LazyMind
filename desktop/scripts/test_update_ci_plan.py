"""Exercise CI publication planning after the external policy verifier authenticates history."""

import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from urllib.error import HTTPError


spec = importlib.util.spec_from_file_location('ci_plan', Path(__file__).with_name('prepare-update-ci-plan.py'))
ci_plan = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ci_plan)

BASE = 'https://modelscope.cn/datasets/fixture/updates/resolve/master/'
PROFILE = 'format-v2-' + 'a' * 64


def release_record(version, platform='darwin', *, arch=None):
    arch = arch or ('arm64' if platform == 'darwin' else 'amd64')
    rid = f'{platform}-{arch}-{version}'
    identity = {'version': version, 'releaseId': rid, 'platform': platform, 'arch': arch,
                'signingIdentity': 'ABCDEFGHIJ' if platform == 'darwin' else 'LazyMind', 'updaterProtocol': 2}
    config = {**identity, 'trustDomain': 'fixture', 'channel': 'stable', 'audience': 'official', 'mode': 'official',
              'policyURL': BASE + 'updates/policy.json', 'allowedOrigins': ['https://modelscope.cn']}
    release = {**identity, 'minimumSystemVersion': '13.0.0', 'minUpdaterProtocol': 2}
    for kind, name in [('package', 'package.zip' if platform == 'darwin' else 'package.exe'),
                       ('feed', 'feed.json'), ('components', 'components.json')]:
        url = f'{BASE}updates/releases/{rid}/{name}'
        release[kind] = {'url': url, 'size': 100, 'sha256': hashlib.sha256(url.encode()).hexdigest()}
    release['package']['unpackedBytes'] = 200
    rag = {'tag': hashlib.sha256(rid.encode()).hexdigest(), 'pythonAbi': 'cp311',
           'baseFingerprint': 'b' * 64, 'packages': {'milvus-lite': '3.0'}}
    return {'config': config, 'release': release, 'formatProfile': PROFILE, 'componentDescriptor': rag}


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value), encoding='utf-8')


class HistoricalReleasePlanTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.a, self.b, self.c = (release_record(f'0.5.{patch_version}') for patch_version in (222, 223, 224))
        for record, directory in [(self.a, 'history'), (self.b, 'history'), (self.c, 'current')]:
            write_json(self.root / directory / record['config']['releaseId'] / 'release.json', record)
        a, b = self.a['release'], self.b['release']
        self.policy = {'policySequence': 3, 'schemaVersion': 2, 'releases': [a, b], 'revoked': [],
                       'edges': [{'sourceReleaseId': a['releaseId'], 'targetReleaseId': b['releaseId'],
                                  'sourceDataProfiles': [PROFILE], 'targetDataProfile': PROFILE,
                                  'priority': 0, 'migrationProfile': 'format-v2', 'componentTransitions': {
                                      'rag': {'sourceClasses': [self.a['componentDescriptor']],
                                              'targetComponentsSHA256': b['components']['sha256']}}}]}
        self.report(self.b)

    def report(self, source, *, incompatible=None, **overrides):
        rid = source['config']['releaseId']
        value = {'sourceReleaseId': rid, 'targetReleaseId': self.c['config']['releaseId']}
        if incompatible:
            value.update(passed=False, reason=incompatible)
        else:
            value.update(passed=True, readOnly=True, dataProfile=PROFILE, fixtureSHA256='f' * 64,
                         sourceClasses=[source['componentDescriptor']],
                         targetComponentsSHA256=self.c['release']['components']['sha256'])
        write_json(self.root / 'evidence' / f'{rid}.json', {**value, **overrides})

    def prepare(self, *, verify_source_only=False, output_name='plan', use_history=True, **options):
        def verified_policy(_validator, _envelope, _config, *, source_only=False):
            return self.b['release'] if source_only else self.policy

        output = self.root / output_name
        evidence = None if verify_source_only else self.root / 'evidence'
        history = self.root / 'history' if use_history else None
        options.setdefault('fetch', lambda _: io.BytesIO(b'signed history'))
        with patch.object(ci_plan, 'verified_policy', verified_policy):
            ci_plan.prepare(self.root / 'current', history, evidence, Path('external-policy-verifier'),
                            output, verify_source_only=verify_source_only, **options)
        filename = 'pairs.json' if verify_source_only else 'plan.json'
        return json.loads((output / filename).read_text(encoding='utf-8'))

    def test_source_discovery_supplies_signed_artifacts_with_only_the_baseline_build(self):
        a, b, c = (record['release'] for record in (self.a, self.b, self.c))
        (self.root / 'history' / a['releaseId'] / 'release.json').unlink()
        revoked = release_record('0.5.221')['release']
        self.policy['releases'].extend([
            revoked, release_record('0.5.222', 'windows')['release'],
            release_record('0.5.222', arch='amd64')['release'],
            {**release_record('0.5.220')['release'], 'signingIdentity': 'OTHERTEAM1'},
            {**release_record('0.5.219')['release'], 'updaterProtocol': 1, 'minUpdaterProtocol': 1},
        ])
        self.policy['revoked'].append(revoked['releaseId'])

        pairs = self.prepare(verify_source_only=True)
        self.assertCountEqual([pair['sourceReleaseId'] for pair in pairs], [a['releaseId'], b['releaseId']])
        for pair in pairs:
            baseline = pair['sourceReleaseId'] == b['releaseId']
            self.assertEqual(pair['sourceRelease'], b if baseline else a)
            self.assertIs(pair['baseline'], baseline)
            self.assertEqual(pair['targetReleaseId'], c['releaseId'])

    def test_compatible_history_gets_one_direct_edge_per_verified_source(self):
        revoked = release_record('0.5.221')['release']
        self.policy['releases'].extend([revoked, release_record('0.5.222', 'windows')['release']])
        self.policy['revoked'].append(revoked['releaseId'])
        self.report(self.a)
        plan = self.prepare()
        target_id = self.c['config']['releaseId']
        sources = [self.a['config']['releaseId'], self.b['config']['releaseId']]
        self.assertCountEqual([(e['sourceReleaseId'], e['targetReleaseId']) for e in plan['edges']],
                              [(source_id, target_id) for source_id in sources])
        for edge in plan['edges']:
            report = json.loads(Path(edge['formatEvidence']).read_text(encoding='utf-8'))
            self.assertEqual((report['sourceReleaseId'], report['targetReleaseId']), (edge['sourceReleaseId'], target_id))
            self.assertEqual(edge['componentTransitions']['rag']['sourceClasses'], report['sourceClasses'])
        self.assertCountEqual(plan['releaseIds'], [*sources, target_id])

    def test_source_run_must_contain_the_latest_release_from_verified_history(self):
        baseline = self.root / 'history' / self.b['release']['releaseId'] / 'release.json'
        baseline.unlink()  # A is present, but the published baseline is now B.
        with self.assertRaisesRegex(ci_plan.PlanError, 'Source release record does not match published policy'):
            self.prepare(verify_source_only=True)
        substituted = release_record(self.b['config']['version'])
        substituted['release']['package']['sha256'] = 'f' * 64
        write_json(baseline, substituted)
        with self.assertRaisesRegex(ci_plan.PlanError, 'Source release record does not match published policy'):
            self.prepare(verify_source_only=True)

    def assert_plan_rejected(self):
        with self.assertRaises(ci_plan.PlanError):
            self.prepare()
        self.assertFalse((self.root / 'plan/plan.json').exists())

    def test_missing_older_source_evidence_stops_publication(self):
        self.assert_plan_rejected()

    def test_report_must_match_both_the_source_class_and_target_catalog(self):
        mismatches = {'targetComponentsSHA256': self.b['release']['components']['sha256'],
                      'sourceClasses': [self.b['componentDescriptor']]}
        for field, wrong_value in mismatches.items():
            with self.subTest(field=field):
                self.report(self.a, **{field: wrong_value})
                self.assert_plan_rejected()

    def test_download_failure_cannot_establish_incompatibility(self):
        self.report(self.a, incompatible='download_failed')
        self.assert_plan_rejected()

    def test_explicitly_incompatible_older_source_keeps_the_bridge(self):
        self.report(self.a, incompatible='component_removed')
        edges = self.prepare()['edges']
        self.assertEqual([(edge['sourceReleaseId'], edge['targetReleaseId']) for edge in edges],
                         [(self.b['config']['releaseId'], self.c['config']['releaseId'])])

    def test_publication_stops_when_latest_source_is_incompatible(self):
        self.report(self.a)
        self.report(self.b, incompatible='component_removed')
        self.assert_plan_rejected()

    def seed_windows_policy(self, versions=('0.5.405', '0.5.406', '0.5.408'), lane='updates/windows-policy-validation/v3/'):
        self.root /= 'windows-policy'
        base = 'https://modelscope.cn/datasets/sunjh2222/lazymind-updates/resolve/master/' + lane
        records = [release_record(v, 'windows') for v in versions]
        self.a, self.b, self.c = records[0], records[-2], records[-1]
        for rec in records:
            dirname = 'current' if rec is self.c else 'history'
            config, release = rec['config'], rec['release']
            config.update(trustDomain='windows-policy-validation-v3', mode='windows-policy',
                          signingIdentity='WINDOWS_POLICY_VALIDATION', policyURL=base + 'policy.json',
                          publicKeys={'windows-qa-1': 'ao5zM7JmdJR8sVdBQJ/V0eOqlOpZVO+KpLXVBusKXU8='},
                          allowedOrigins=['https://modelscope.cn', 'https://cdn-lfs-cn-1.modelscope.cn'])
            release.update(signingIdentity=config['signingIdentity'], minimumSystemVersion='10.0.19045')
            release['installedManifest'] = {'url': BASE + 'updates/releases/' + release['releaseId'] + '/installed-manifest.json',
                                            'size': 100, 'sha256': 'c' * 64}
            for kind in ('package', 'feed', 'components', 'installedManifest'):
                release[kind]['url'] = release[kind]['url'].replace(BASE + 'updates/', base)
            write_json(self.root / dirname / release['releaseId'] / 'release.json', rec)
        self.policy['releases'] = [r['release'] for r in records[:-1]]
        self.policy['edges'][0].update(sourceReleaseId=self.a['release']['releaseId'],
                                      targetReleaseId=self.b['release']['releaseId'])
        self.report(self.b)
        return records

    def test_windows_trial_checks_61_and_later_and_preserves_previous_policy(self):
        versions = ('0.0.57', '0.0.58', '0.0.61', '0.0.62', '0.0.100', '0.0.101')
        records = self.seed_windows_policy(versions, 'updates/windows-test/trial-1/in-place/branch/')
        expected = [r['release']['releaseId'] for r in records[2:-1]]
        for rec in records[:2]:
            (self.root / 'history' / rec['release']['releaseId'] / 'release.json').unlink()
        for rec in records[2:-1]:
            self.report(rec)
        pairs = self.prepare(verify_source_only=True)
        self.assertEqual([p['sourceReleaseId'] for p in pairs], expected)
        self.assertEqual([p['sourceReleaseId'] for p in pairs if p['baseline']], [expected[-1]])
        plan = self.prepare(output_name='sign')
        self.assertCountEqual([edge['sourceReleaseId'] for edge in plan['edges']], expected)
        self.assertEqual(plan['revoked'], [])
        self.assertEqual((self.root / 'sign/previous-envelope.json').read_bytes(), b'signed history')

    def test_windows_trial_uses_verified_release_records_without_index_reports(self):
        lane = 'updates/windows-test/trial-1/in-place/branch/'
        source, target = self.seed_windows_policy(('0.5.84', '0.5.85'), lane)
        self.policy['edges'] = []

        def publish(output):
            def verified_policy(_validator, _envelope, _config, *, source_only=False):
                return source['release'] if source_only else self.policy

            with patch.object(ci_plan, 'verified_policy', verified_policy):
                ci_plan.prepare(self.root / 'current', self.root / 'history', None, Path('external-policy-verifier'),
                                output, fetch=lambda _: io.BytesIO(b'signed history'))
            return json.loads((output / 'plan.json').read_text(encoding='utf-8'))

        output = self.root / 'metadata-plan'
        plan = publish(output)
        self.assertEqual(plan['releaseIds'], [target['release']['releaseId'], source['release']['releaseId']])
        self.assertEqual(plan['policySequence'], self.policy['policySequence'] + 1)
        self.assertEqual(plan['windowsTrialMinimumSourceVersion'], ci_plan.WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION)
        self.assertEqual((output / 'previous-envelope.json').read_bytes(), b'signed history')
        self.assertEqual(len(plan['edges']), 1)
        edge = plan['edges'][0]
        self.assertEqual(edge['sourceReleaseId'], source['release']['releaseId'])
        self.assertEqual(edge['targetReleaseId'], target['release']['releaseId'])
        self.assertNotIn('formatEvidence', edge)
        self.assertEqual(edge['componentTransitions']['rag']['sourceClasses'], [source['componentDescriptor']])
        self.assertEqual(edge['componentTransitions']['rag']['targetComponentsSHA256'],
                         target['release']['components']['sha256'])

        path = self.root / 'history' / source['release']['releaseId'] / 'release.json'
        tampered = json.loads(path.read_text(encoding='utf-8'))
        tampered['release']['package']['sha256'] = 'f' * 64
        write_json(path, tampered)
        with self.assertRaisesRegex(ci_plan.PlanError, 'Source release record does not match published policy'):
            publish(self.root / 'tampered')

    def test_windows_unknown_formats_cannot_bypass_package_and_index_binding(self):
        lane = 'updates/windows-test/trial-1/in-place/branch/'
        a, same, b, c = self.seed_windows_policy(('0.5.405', '0.5.406', '0.5.407', '0.5.408'), lane)
        c['formatProfile'] = same['formatProfile'] = 'format-v2-' + 'b' * 64
        for record, folder in ((same, 'history'), (c, 'current')):
            write_json(self.root / folder / record['release']['releaseId'] / 'release.json', record)
        packages = {'sourcePackageSHA256': b['release']['package']['sha256'],
                    'targetPackageSHA256': c['release']['package']['sha256']}
        report = dict(sourceDataProfile=b['formatProfile'], dataProfile=c['formatProfile'])
        baseline = (b['release']['releaseId'], c['release']['releaseId'])
        older = (a['release']['releaseId'], c['release']['releaseId'])
        older_packages = {**packages, 'sourcePackageSHA256': a['release']['package']['sha256'],
                          'proofSourcePackageSHA256': b['release']['package']['sha256']}
        self.report(a, **report, packagePair=older_packages)

        for name, proof in [('index-only', {}), ('different-package', {
                'packagePair': {**packages, 'sourcePackageSHA256': '0' * 64}})]:
            with self.subTest(name=name):
                self.report(b, **report, **proof)
                with self.assertRaisesRegex(ci_plan.PlanError, 'package pair'):
                    self.prepare(output_name=name, release_metadata=True, core_forward=True)
                self.assertFalse((self.root / name / 'plan.json').exists())

        self.report(b, **report, packagePair=packages)
        older_report = self.root / 'evidence' / f'{older[0]}.json'
        older_report.unlink()
        with self.assertRaisesRegex(ci_plan.PlanError, 'package pair'):
            self.prepare(output_name='missing-older-proof', release_metadata=True, core_forward=True)

        self.report(a, **report, packagePair=older_packages)
        plan = self.prepare(release_metadata=True, core_forward=True)
        self.assertTrue(plan['releaseMetadata'])
        self.assertEqual(plan['windowsTrialMinimumSourceVersion'], ci_plan.WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION)
        edges = {(edge['sourceReleaseId'], edge['targetReleaseId']): edge for edge in plan['edges']}
        self.assertIn('formatEvidence', edges[baseline])
        self.assertIn('formatEvidence', edges[older])
        self.assertNotIn('formatEvidence', edges[(same['release']['releaseId'], c['release']['releaseId'])])

    def test_same_profile_index_report_still_requires_both_package_hashes(self):
        with self.assertRaisesRegex(ci_plan.PlanError, 'package pair'):
            self.prepare(output_name='missing-pair', release_metadata=True, core_forward=True)
        self.report(self.b, packagePair=dict(sourcePackageSHA256=self.b['release']['package']['sha256'],
                                            targetPackageSHA256=self.c['release']['package']['sha256']))
        plan = self.prepare(release_metadata=True, core_forward=True)
        self.assertTrue(any('formatEvidence' in edge for edge in plan['edges']))

    def test_macos_metadata_accepts_a_bound_index_report_without_trial_migration(self):
        self.c['formatProfile'] = 'format-v2-' + 'b' * 64
        write_json(self.root / 'current' / self.c['release']['releaseId'] / 'release.json', self.c)
        proof = {'sourcePackageSHA256': self.b['release']['package']['sha256'],
                 'targetPackageSHA256': self.c['release']['package']['sha256']}
        report = dict(sourceDataProfile=self.b['formatProfile'], dataProfile=self.c['formatProfile'])
        self.report(self.b, **report)
        with self.assertRaisesRegex(ci_plan.PlanError, 'package pair'):
            self.prepare(output_name='index-only-mac', release_metadata=True, core_forward=True)
        self.report(self.b, **report, packagePair=proof)
        plan = self.prepare(release_metadata=True, core_forward=True)
        self.assertEqual(len(plan['edges']), 1)
        edge, = plan['edges']
        self.assertEqual((edge['sourceReleaseId'], edge['targetReleaseId']),
                         (self.b['release']['releaseId'], self.c['release']['releaseId']))
        self.assertIn('formatEvidence', edge)
        self.assertNotIn('windowsTrialMinimumSourceVersion', plan)

    def test_windows_trial_same_key_publishes_direct_66_to_70(self):
        versions = ('0.0.61', '0.0.62', '0.0.63', '0.0.65', '0.0.66', '0.0.67', '0.0.68', '0.0.69', '0.0.70')
        records = self.seed_windows_policy(versions, 'updates/windows-test/trial-1/in-place/branch/')
        target = self.c['release']
        target_dir = self.root / 'current' / target['releaseId']
        envelope = json.dumps({'keyId': 'windows-qa-1'}).encode()
        (target_dir / 'installed-manifest.json').write_bytes(envelope)
        target['installedManifest'].update(size=len(envelope), sha256=hashlib.sha256(envelope).hexdigest())
        write_json(target_dir / 'release.json', self.c)
        fetch_policy = lambda _: io.BytesIO(envelope)

        # The first CI job has no historical build records. It must still
        # schedule native checks for every eligible source in the signed policy.
        pairs = self.prepare(verify_source_only=True, use_history=False, fetch=fetch_policy, output_name='verify')
        self.assertEqual([pair['sourceRelease']['version'] for pair in pairs], list(versions[:-1]))
        self.assertEqual([pair['sourceRelease']['version'] for pair in pairs if pair['baseline']], ['0.0.69'])

        for source in records[:-1]:
            reason = 'index_incompatible' if source['release']['version'] == '0.0.63' else None
            self.report(source, incompatible=reason)
        plan = self.prepare(fetch=fetch_policy)
        versions_by_id = {record['release']['releaseId']: record['release']['version'] for record in records}
        direct = {(versions_by_id[edge['sourceReleaseId']], versions_by_id[edge['targetReleaseId']]) for edge in plan['edges']}
        self.assertEqual(direct, {(source, '0.0.70') for source in versions[:-1] if source != '0.0.63'})

    def test_another_windows_channel_keeps_pre_61_sources(self):
        self.seed_windows_policy(('0.0.57', '0.0.63', '0.0.64'))
        pairs = self.prepare(verify_source_only=True)
        self.assertEqual([p['sourceRelease']['version'] for p in pairs], ['0.0.57', '0.0.63'])

    def test_windows_trial_cannot_silently_discard_its_latest_baseline(self):
        self.seed_windows_policy(('0.0.57', '0.0.58', '0.0.64'), 'updates/windows-test/trial-1/in-place/branch/')
        with self.assertRaisesRegex(ci_plan.PlanError, '0.0.61'):
            self.prepare(verify_source_only=True)

    def test_windows_file_manifest_size_is_independent_of_policy_metadata(self):
        self.seed_windows_policy()
        filename = self.root / 'current' / self.c['release']['releaseId'] / 'release.json'
        for size in (4 * 1024 * 1024, 4 * 1024 * 1024 + 1):
            self.c['release']['installedManifest']['size'] = size
            write_json(filename, self.c)
            with self.subTest(size=size):
                if size == 4 * 1024 * 1024:
                    self.prepare(verify_source_only=True, use_history=False, output_name='at-limit')
                else:
                    with self.assertRaisesRegex(ci_plan.PlanError, 'signed installed manifest'):
                        self.prepare(verify_source_only=True, use_history=False, output_name='too-large')

if __name__ == '__main__':
    unittest.main()
