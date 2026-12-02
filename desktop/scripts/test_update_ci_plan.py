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

    def seed_windows_v3(self):
        self.root /= 'windows-v3'
        base = ('https://modelscope.cn/datasets/sunjh2222/lazymind-updates/resolve/master/'
                'updates/windows-policy-validation/v3/')
        self.a, self.b, self.c = (release_record(f'0.5.{v}', 'windows') for v in (405, 406, 408))
        for rec, dirname in ((self.a, 'history'), (self.b, 'history'), (self.c, 'current')):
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
        self.policy['releases'] = [self.a['release'], self.b['release']]
        self.policy['edges'][0].update(sourceReleaseId=self.a['release']['releaseId'],
                                      targetReleaseId=self.b['release']['releaseId'])
        self.report(self.b)

    def test_windows_v3_plans_only_the_requested_latest_source_and_passes_signed_history_to_signer(self):
        self.seed_windows_v3()
        options = {'windows_v3_source_version': '0.5.406', 'repo': 'sunjh2222/lazymind-updates'}
        b, c = (record['release'] for record in (self.b, self.c))
        pairs = self.prepare(verify_source_only=True, use_history=False, output_name='discovery', **options)
        self.assertEqual(pairs, [{'sourceReleaseId': b['releaseId'], 'targetReleaseId': c['releaseId'],
                                 'sourceRelease': b, 'dataProfile': PROFILE, 'baseline': True}])
        plan = self.prepare(**options)
        self.assertEqual(plan['policySequence'], 4)
        self.assertCountEqual(plan['releaseIds'], [b['releaseId'], c['releaseId']])
        self.assertEqual([(e['sourceReleaseId'], e['targetReleaseId']) for e in plan['edges']],
                         [(b['releaseId'], c['releaseId'])])
        self.assertEqual((self.root / 'plan/previous-envelope.json').read_bytes(), b'signed history')

    def test_windows_file_manifest_size_is_independent_of_policy_metadata(self):
        self.seed_windows_v3()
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

    def test_windows_v3_rejects_unverified_or_unexpected_source(self):
        self.seed_windows_v3()
        for version, error in [('0.5.0406', 'stable version'), ('0.5.405', 'latest signed Windows v3')]:
            with self.subTest(version=version), self.assertRaisesRegex(ci_plan.PlanError, error):
                self.prepare(verify_source_only=True, windows_v3_source_version=version)

        def missing(url):
            raise HTTPError(url, 404, 'missing published policy', {}, None)

        with self.assertRaisesRegex(ci_plan.PlanError, 'No published policy'):
            self.prepare(verify_source_only=True, use_history=False, windows_v3_source_version='0.5.406', fetch=missing)
        self.assertFalse((self.root / 'plan/plan.json').exists())

    def test_windows_v3_omitted_predecessor_uses_only_the_signed_latest(self):
        self.seed_windows_v3()
        options = {'windows_v3_source_version': '', 'repo': 'sunjh2222/lazymind-updates'}
        latest = self.b['release']['releaseId']
        target = self.c['release']['releaseId']
        pairs = self.prepare(verify_source_only=True, use_history=False, output_name='discovery', **options)
        self.assertEqual([(p['sourceReleaseId'], p['targetReleaseId'], p['baseline']) for p in pairs],
                         [(latest, target, True)])
        plan = self.prepare(**options)
        self.assertEqual([(edge['sourceReleaseId'], edge['targetReleaseId']) for edge in plan['edges']],
                         [(latest, target)])

        def missing(url):
            raise HTTPError(url, 404, 'missing published policy', {}, None)

        with self.assertRaisesRegex(ci_plan.PlanError, 'No published policy'):
            self.prepare(verify_source_only=True, use_history=False, output_name='missing', fetch=missing, **options)

    def test_windows_v3_rejects_foreign_target_and_different_reconstructed_source_trust(self):
        with self.assertRaisesRegex(ci_plan.PlanError, 'pinned Windows v3'):
            self.prepare(verify_source_only=True, windows_v3_source_version='0.5.406')
        self.seed_windows_v3()
        options = {'windows_v3_source_version': '0.5.406'}
        config = self.c['config']
        target = self.root / 'current' / config['releaseId'] / 'release.json'
        for field, wrong_value in [('policyURL', config['policyURL'].replace('/v3/', '/v2/')), ('publicKeys', {})]:
            with self.subTest(target_field=field):
                write_json(target, {**self.c, 'config': {**config, field: wrong_value}})
                with self.assertRaisesRegex(ci_plan.PlanError, 'pinned Windows v3'):
                    self.prepare(verify_source_only=True, **options)
        write_json(target, self.c)
        for field, wrong_value in [('allowedOrigins', ['https://modelscope.cn']), ('publicKeys', {})]:
            with self.subTest(field=field):
                changed = {**self.b, 'config': {**self.b['config'], field: wrong_value}}
                write_json(self.root / 'history' / self.b['release']['releaseId'] / 'release.json', changed)
                with self.assertRaisesRegex(ci_plan.PlanError, 'previous Windows v3.*trust'):
                    self.prepare(**options)


if __name__ == '__main__':
    unittest.main()
