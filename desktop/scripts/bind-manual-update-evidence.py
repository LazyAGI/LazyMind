"""Bind the dispatcher's macOS plan to native reports from each target's build run."""
import json
from pathlib import Path
import sys


def bind_evidence(plan, builds, verification):
    targets = {}
    for path in builds.rglob('release.json'):
        run, artifact, directory, _ = path.relative_to(builds).parts
        if path.is_symlink() or artifact != f'desktop-update-macos-{run}':
            raise ValueError('Unexpected build record in macOS publication')
        record = json.loads(path.read_bytes())
        release = record['release']
        config = record['config']
        # The signer also recognizes differently cased versions of these fields.
        for fields, names in ((record, ('release', 'config')), (release, ('platform',)), (config, ('platform',))):
            if any(name.lower() in names and name not in names for name in fields):
                raise ValueError('Ambiguous macOS build record')
        rid = release['releaseId']
        if (rid != directory or rid in targets or release['platform'] != 'darwin'
                or config['platform'] != 'darwin'):
            raise ValueError('Unexpected or duplicate macOS build release')
        archive = verification / run / f'desktop-format-evidence-macos-{run}'
        targets[rid] = (release['updaterProtocol'], archive / 'evidence' / 'macos')

    def report(source, target):
        if source not in targets or target not in targets:
            raise ValueError('Missing source or target build record')
        # Source IDs must be actual release directory names. The signer then
        # checks the report contents against both releases and the component hash.
        path = targets[target][1] / (source + '.json')
        if not path.is_file() or path.is_symlink() or path.resolve() != path.absolute():
            raise ValueError('Missing native compatibility report for the target build and platform')
        return str(path.absolute())

    plan.pop('repairFormatEvidence', None)
    for edge in plan.get('edges') or []:
        edge.pop('formatEvidence', None)
        if targets[edge['targetReleaseId']][0] == 2:
            edge['formatEvidence'] = report(edge['sourceReleaseId'], edge['targetReleaseId'])
    for repair in plan.get('repairAcceptances') or []:
        source, failed, target = (repair[k] for k in ('sourceReleaseId', 'failedTargetReleaseId', 'repairReleaseId'))
        key = '/'.join([source, failed, target])
        plan.setdefault('repairFormatEvidence', {})[key] = report(source, target)
    return plan


if __name__ == '__main__':
    try:
        plan = bind_evidence(json.load(sys.stdin), Path('publication'), Path('verification'))
    except (OSError, ValueError, TypeError, KeyError):
        raise SystemExit('Could not bind the manual plan to macOS build records and native evidence') from None
    json.dump(plan, sys.stdout)
