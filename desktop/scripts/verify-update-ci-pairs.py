"""Run native source-to-target probes for one platform's verified CI plan."""

import argparse
import base64
import json
import runpy
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

def verify_pairs(plan, current, output, platform, unsigned_test, target_components_dir=None):
    reports = output / 'evidence' / platform
    reports.mkdir(parents=True)
    probe = Path(__file__).with_name('verify-update-format.py')
    pairs = json.loads((plan / 'pairs.json').read_text(encoding='utf-8'))
    delta_builder = runpy.run_path(str(Path(__file__).with_name('desktop-update-delta.py')))
    delta_sources = delta_builder['recent_delta_source_ids'](pair['sourceRelease'] for pair in pairs)
    with tempfile.TemporaryDirectory() as scratch:
        for pair in pairs:
            source = pair['sourceReleaseId']
            target = pair['targetReleaseId']
            source_record = output / 'records' / platform / source / 'release.json'
            source_record.parent.mkdir(parents=True)
            command = [sys.executable, str(probe), '--target', str(current / target),
                       '--output', str(reports / (source + '.json'))]
            if unsigned_test:
                command.extend(['--unsigned-test', '--target-components-dir', str(current / 'python-components')])
            elif target_components_dir is not None:
                command.extend(['--target-components-dir', str(target_components_dir)])
            published = Path(scratch) / 'source.json'
            published.write_text(json.dumps(pair['sourceRelease']), encoding='utf-8')
            command.extend(['--published-source', str(published), '--source-record-output', str(source_record)])
            if source in delta_sources:
                command.extend(['--delta-output', str(output / 'delta' / target / 'deltas')])
            print(f'Verifying {source} -> {target}', flush=True)
            subprocess.run(command, check=True)
            if pair['baseline'] and json.loads((reports / (source + '.json')).read_text(encoding='utf-8')).get('passed') is not True:
                raise ValueError('The latest published source must pass native compatibility verification')
    shutil.copyfile(plan / 'expected-policy-sha256', output / (platform + '-policy-sha256'))
    targets = list(current.glob('*/release.json'))
    if len(targets) != 1:
        raise ValueError('Expected exactly one current native release for the installed upgrade smoke')
    finalize = runpy.run_path(str(Path(__file__).with_name('desktop_delta_feed.py')))['finalize']
    target_record = finalize(current, output, platform)
    (output / (platform + '-target.json')).write_text(json.dumps(target_record), encoding='utf-8')
    baseline_pairs = [pair for pair in pairs if pair['baseline']]
    if len(baseline_pairs) > 1 or (pairs and not baseline_pairs):
        raise ValueError('Expected exactly one verified baseline for this platform')
    (output / (platform + '-baseline.json')).write_text(json.dumps(baseline_pairs), encoding='utf-8')


def prepare_windows_trial_pairs(plan, current, output, app):
    tools = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
    publisher = tools['load_script']('publish-desktop-update.py')
    delta = tools['load_script']('desktop-update-delta.py')
    target_dir, = (record.parent for record in current.glob('*/release.json'))
    target, _, _, target_components = tools['release_inputs'](target_dir, False)
    config, release = target['config'], target['release']
    if config['mode'] != 'windows-policy' or config['policyURL'] != publisher.WINDOWS_TRIAL_BRANCH_POLICY_URL:
        raise ValueError('Build metadata is supported only for the Windows trial publication')
    resources = app.resolve(strict=True) / 'resources'
    target_files = {item['path']: item['sha256'] for item in tools['windows_manifest_inventory'](resources, release)}
    recipe = 'resources/runtime/config/update-format-v2.json'
    runtime = 'resources/runtime/python-runtime.zip'
    if tools['format_profile'](resources / 'runtime') != target['formatProfile'] or not target_files.get(recipe):
        raise ValueError('Trial build data format differs from the sealed application')

    pairs = tools['load_json'](plan / 'pairs.json')
    edges = []
    recent = set()
    if pairs:
        # This is the same envelope verified before pairs.json was emitted.
        envelope = tools['load_json'](plan / 'previous-envelope.json')
        previous = json.loads(base64.b64decode(envelope['payload'], validate=True))
        edges = previous['edges'] or []
        target_version = delta.semver(release['version'])
        # Count the published versions before applying source eligibility.
        # A revoked or incompatible release does not move the window back.
        recent = delta.recent_delta_source_ids(
            old for old in previous['releases']
            if old['platform'] == release['platform'] and old['arch'] == release['arch']
            and delta.semver(old['version']) < target_version
        )
    output.mkdir(parents=True)
    with tempfile.TemporaryDirectory(prefix='lm-windows-trial-metadata-') as temp:
        for pair in pairs:
            old = pair['sourceRelease']
            sid = old['releaseId']
            scratch = Path(temp) / sid
            scratch.mkdir()
            _, catalog = tools['download_source'](old, target, scratch, include_feed=sid in recent,
                                                 include_package=False)
            files = {item['path']: item['sha256'] for item in tools['windows_manifest_inventory'](scratch, old)}
            old_components, component = tools['release_catalog'](catalog, old)
            profile = target['formatProfile']
            known_profile = any(
                (edge['sourceReleaseId'] == sid and profile in edge['sourceDataProfiles'])
                or (edge['targetReleaseId'] == sid and profile == edge['targetDataProfile'])
                for edge in edges
            )
            matching_format = files.get(recipe) == target_files[recipe] or known_profile
            if not matching_format or not set(old_components) <= set(target_components):
                if pair['baseline']:
                    raise ValueError('Cannot verify the latest Windows trial source against the new data format and components')
                continue
            source_identity = {key: old[key] for key in ('releaseId', 'version', 'platform', 'arch',
                                                          'signingIdentity', 'updaterProtocol')}
            source_config = {**config, **source_identity}
            record = output / 'records' / 'windows' / sid / 'release.json'
            record.parent.mkdir(parents=True)
            tools['write_json'](record, {'config': source_config, 'release': old, 'formatProfile': profile,
                                        'manifestSHA256': files['resources/runtime/manifest.json'],
                                        'componentDescriptor': component})
            if sid in recent and files.get(runtime) == target_files[runtime]:
                archives = output / 'delta' / release['releaseId'] / 'deltas'
                tools['build_windows_pair_delta'](archives, scratch, old, release, resources, target_dir)
                archive = archives / (sid + '.zip')
                if archive.is_file() and archive.stat().st_size >= release['package']['size']:
                    archive.unlink()

    shutil.copyfile(plan / 'expected-policy-sha256', output / 'windows-policy-sha256')
    target_record = tools['load_script']('desktop_delta_feed.py').finalize(current, output, 'windows', windows_trial_metadata=True)
    tools['write_json'](output / 'windows-target.json', target_record)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ['plan', 'current', 'output']:
        parser.add_argument('--' + name, required=True, type=Path)
    parser.add_argument('--platform', required=True, choices=['macos', 'windows'])
    parser.add_argument('--target-components-dir', type=Path)
    parser.add_argument('--unsigned-test', action='store_true')
    parser.add_argument('--windows-trial-app', type=Path)
    arguments = vars(parser.parse_args())
    app = arguments.pop('windows_trial_app')
    if app is None:
        verify_pairs(**arguments)
    elif arguments['platform'] == 'windows' and not arguments['unsigned_test'] and arguments['target_components_dir'] is None:
        prepare_windows_trial_pairs(arguments['plan'], arguments['current'], arguments['output'], app)
    else:
        parser.error('Expected only a sealed Windows trial build for metadata verification')
