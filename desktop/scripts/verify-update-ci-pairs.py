"""Run native source-to-target probes for one platform's verified CI plan."""

import argparse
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


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ['plan', 'current', 'output']:
        parser.add_argument('--' + name, required=True, type=Path)
    parser.add_argument('--platform', required=True, choices=['macos', 'windows'])
    parser.add_argument('--target-components-dir', type=Path)
    parser.add_argument('--unsigned-test', action='store_true')
    verify_pairs(**vars(parser.parse_args()))
