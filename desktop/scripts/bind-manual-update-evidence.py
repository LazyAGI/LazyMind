"""Bind the dispatcher's macOS plan to native reports from each target's build run."""
import hashlib
import json
import os
import runpy
from pathlib import Path
import sys
import tempfile
from urllib.request import build_opener


def checked_fields(pairs):
    seen = set()
    canonical = ('releaseIds', 'edges', 'sourceReleaseId', 'targetReleaseId', 'formatEvidence',
                 'repairAcceptances', 'repairFormatEvidence', 'sourceDataProfile', 'dataProfile')
    for field, _ in pairs:
        if field.casefold() in seen or any(field.casefold() == key.casefold() and field != key for key in canonical):
            raise ValueError('Ambiguous manual plan field')
        seen.add(field.casefold())
    return dict(pairs)


def bind_evidence(plan, builds, verification, validator=None):
    if validator is not None:
        planner = runpy.run_path(str(Path(__file__).with_name('prepare-update-ci-plan.py')))
        records = planner['read_records'](builds)
        expected = os.environ['LAZYMIND_EXPECTED_UPDATE_CONFIG_JSON']
        planner['validate_publication_identity'](records, expected)
        config = next(iter(records.values()))[0]['config']
        publisher = planner['publisher']
        opener = build_opener(publisher.PinnedRedirects(config['allowedOrigins']))
        signed = publisher.read_remote_policy(lambda url: opener.open(url, timeout=60), config['policyURL'])
        if signed is None:
            raise ValueError('Bootstrap the tag channel through the normal installer workflow')
        with tempfile.TemporaryDirectory() as directory:
            envelope, identity = Path(directory) / 'policy.json', Path(directory) / 'config.json'
            envelope.write_bytes(signed)
            identity.write_text(json.dumps(config))
            previous = planner['verified_policy'](validator, envelope, identity)
        (validator.parent / 'manual-policy-sha256').write_text(hashlib.sha256(signed).hexdigest())
        published = {release['releaseId']: release for release in previous['releases']}
        if any(published.get(rid) != record['release'] for rid, (record, _) in records.items()):
            raise ValueError('Manual policy renewal requires previously published releases')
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
        validator = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 and sys.argv[1] == '--published-only' else None
        plan = bind_evidence(json.load(sys.stdin, object_pairs_hook=checked_fields), Path('publication'), Path('verification'), validator)
    except (OSError, ValueError, TypeError, KeyError):
        raise SystemExit('Could not bind the manual plan to macOS build records and native evidence') from None
    json.dump(plan, sys.stdout)
