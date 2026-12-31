#!/usr/bin/env python3
"""Prepare a v2 CI release plan against the last signed public policy."""

import argparse
from datetime import datetime, timedelta, timezone
import gzip
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import tempfile
from urllib.request import build_opener


spec = importlib.util.spec_from_file_location('publish_desktop_update', Path(__file__).with_name('publish-desktop-update.py'))
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)

TRUST_FIELDS = ('trustDomain', 'audience', 'channel', 'mode', 'updaterProtocol', 'policyURL')
SOURCE_FIELDS = ('platform', 'arch', 'signingIdentity', 'updaterProtocol')
RAG_CLASS_FIELDS = ('tag', 'pythonAbi', 'baseFingerprint', 'packages')
REPOSITORY = r'[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*'
WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION = '0.0.61'

class PlanError(ValueError):
    """An error message owned by this script rather than any external response."""


def write_bytes(path, data):
    with path.open('xb') as stream:
        stream.write(data)


def write_json(path, value):
    write_bytes(path, (json.dumps(value, indent=2) + '\n').encode('utf-8'))


def unique_json_fields(pairs):
    result, seen = {}, set()
    for key, value in pairs:
        if key.casefold() in seen:
            raise PlanError('Ambiguous publication record field')
        seen.add(key.casefold())
        result[key] = value
    return result


def read_json(path):
    if path.is_symlink() or not path.is_file():
        raise PlanError('Expected a regular file for publication input')
    with path.open('rb') as stream:
        raw = stream.read(publisher.MAX_POLICY_BYTES + 1)
    if len(raw) > publisher.MAX_POLICY_BYTES:
        raise PlanError('Publication input is too large')
    return json.loads(raw, object_pairs_hook=unique_json_fields), raw


def read_records(directory):
    records = {}
    if directory is None:
        return records
    if not directory.is_dir():
        raise PlanError('Expected a release record directory')
    for path in sorted(directory.rglob('release.json')):
        record, raw = read_json(path)
        rid = record['release']['releaseId']
        if (not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}', rid) or rid in records
                or record['config']['releaseId'] != rid):
            raise PlanError('Invalid or duplicate release identity')
        records[rid] = (record, raw, path)
    return records


def check_installed_manifest_digest(record, record_path):
    manifest = record_path.with_name('installed-manifest.json')
    if manifest.is_symlink() or not manifest.is_file():
        return
    expected = record['release']['installedManifest']
    with manifest.open('rb') as stream:
        raw = stream.read(expected['size'] + 1)
    if len(raw) != expected['size'] or hashlib.sha256(raw).hexdigest() != expected['sha256']:
        raise PlanError('Windows installed manifest differs from the build record')


def validate_record(record, expected):
    actual = record['config']
    if any(expected[field] != actual[field] for field in TRUST_FIELDS):
        raise PlanError('Release records do not share the same v2 policy identity')
    if any(actual[field] != record['release'][field] for field in ('releaseId', 'version', *SOURCE_FIELDS)):
        raise PlanError('Release identity differs from its packaged configuration')
    if (not re.fullmatch(r'format-v2-[0-9a-f]{64}', record.get('formatProfile', ''))
            or not all(record.get('componentDescriptor', {}).get(field) for field in RAG_CLASS_FIELDS)):
        raise PlanError('Each v2 release requires a data format profile and RAG component metadata')


def read_reports(directory):
    reports = {}
    if directory is None:
        return reports
    if not directory.is_dir():
        raise PlanError('Expected a format evidence directory')
    for path in sorted(directory.rglob('*.json')):
        value, _ = read_json(path)
        pair = (value['sourceReleaseId'], value['targetReleaseId'])
        if pair in reports:
            raise PlanError('Duplicate compatibility evidence for a release pair')
        reports[pair] = (path.resolve(), value)
    return reports


def verified_policy(validator, envelope, config, *, source_only=False):
    args = [str(validator), 'verify', '--historical', '--envelope', str(envelope), '--config', str(config)]
    if source_only:
        args.append('--select-source')
    result = subprocess.run(args, capture_output=True, text=True, timeout=30)
    if result.returncode:
        raise PlanError('Published policy or upgrade source verification failed')
    return json.loads(result.stdout)


def verified_edge(pair, source, target, report, baseline):
    if report is None:
        raise PlanError('Native format evidence is required for each release pair')
    path, value = report
    if value.get('passed') is False:
        reason = value.get('reason')
        if baseline:
            raise PlanError('The latest published source must pass native compatibility verification')
        if (set(value) != {'sourceReleaseId', 'targetReleaseId', 'passed', 'reason'}
                or reason not in ('component_removed', 'format_mismatch', 'index_incompatible')
                or (reason == 'format_mismatch' and source['formatProfile'] == target['formatProfile'])):
            raise PlanError('Invalid native incompatibility result for the selected release artifacts')
        return None
    classes = [{field: source['componentDescriptor'][field] for field in RAG_CLASS_FIELDS}]
    target_sha = target['release']['components']['sha256']
    if (value.get('passed') is not True or value.get('readOnly') is not True
            or value.get('sourceDataProfile', value.get('dataProfile')) != source['formatProfile']
            or value.get('dataProfile') != target['formatProfile'] or value.get('sourceClasses') != classes
            or value.get('targetComponentsSHA256') != target_sha
            or not re.fullmatch(r'[0-9a-f]{64}', value.get('fixtureSHA256', ''))):
        raise PlanError('Native evidence does not match the selected release artifacts')
    return {**pair, 'priority': 0, 'formatEvidence': str(path),
            'componentTransitions': {'rag': {'sourceClasses': classes, 'targetComponentsSHA256': target_sha}}}


def verified_index_edge(pair, source, target, report, baseline):
    proof = report[1].get('packagePair') if report is not None else None
    if (not isinstance(proof, dict) or proof.get('sourcePackageSHA256') != source['release']['package']['sha256']
            or proof.get('targetPackageSHA256') != target['release']['package']['sha256']):
        raise PlanError('Index report does not match the selected package pair')
    return verified_edge(pair, source, target, report, baseline)


def validate_publication_identity(records, expected_config):
    expected = json.loads(expected_config)
    for entry, _, _ in records.values():
        if any(entry['config'][key] != expected[key] for key in (*TRUST_FIELDS, 'publicKeys', 'signingIdentity', 'allowedOrigins')):
            raise PlanError('Build identity differs from the selected publication environment')
        files = {'package': 'package.exe' if entry['config']['platform'] == 'windows' else 'package.zip',
                 'feed': 'feed.json', 'components': 'components.json'}
        if entry['config']['mode'] == 'windows-policy':
            files['installedManifest'] = 'installed-manifest.json'
        prefix = expected['policyURL'].rsplit('/', 1)[0] + '/releases/' + entry['release']['releaseId'] + '/'
        if any(entry['release'][key]['url'] != prefix + name for key, name in files.items()):
            raise PlanError('Build artifacts are outside the selected update channel')


def historical_chunks(source, target, base, fetch):
    # Trust only the signed feed and its pinned index in the same pack namespace.
    feed = source['feed']
    root = target['feed']['url'].rsplit('/releases/', 1)[0]
    prefix = root + '/releases/' + source['releaseId'] + '/'
    publisher.destination(feed['url'], base)
    if feed['url'] != prefix + 'feed.json':
        raise PlanError('Historical CDC feed belongs to a different publication directory')

    def read(name, pin, limit=32 << 20):
        if not publisher.descriptor(pin, limit):
            raise PlanError('Invalid historical CDC metadata')

        def download():
            data = bytearray()
            with fetch(prefix + name) as stream:
                publisher.digest(stream, pin, write=data.extend)
            return data
        return publisher.verified_read(download, name)

    raw = read('feed.json', feed, publisher.MAX_POLICY_BYTES)
    document = publisher.delta_feed['read_feed'](raw) if raw.lstrip().startswith(b'{') else {}
    if 'fileDelta' in document:
        raise PlanError('Unsupported pair delta feed')
    if 'cdc' not in document and 'windowsCDC' not in document:
        return {}  # A full-only predecessor supplies no blocks.

    def metadata(name, pin):
        return publisher.decode_cdc_metadata(io.BytesIO(read(name, pin)))
    manifest, _ = publisher.cdc_manifest(document, source, metadata)
    return manifest['chunks']


def repack_new_blocks(local, artifact, spans, chunks):
    # Each span is an independent zlib stream. Keep only the new spans
    # without re-reading or recompressing the application.
    if local is None:
        raise PlanError('Missing local CDC pack')
    data = bytearray()
    with local.open('rb') as stream:
        publisher.digest(stream, artifact, write=data.extend)
    packed = bytearray()
    for offset, length, _, key in sorted(spans):
        chunks[key]['offset'] = len(packed)
        packed.extend(data[offset:offset + length])
    name = hashlib.sha256(packed).hexdigest()
    output = local.with_name(name + '.pack')
    if output.is_symlink():
        raise PlanError('Unsafe CDC pack path')
    if output.exists():
        if not output.is_file() or output.stat().st_size != len(packed) or output.read_bytes() != packed:
            raise PlanError('Conflicting CDC pack')
    else:
        write_bytes(output, packed)
    for *_, key in spans:
        chunks[key].update(pack=name, packSize=len(packed))


def reuse_cdc(record, path, source, base, fetch):
    folder = path.parent
    index_path = folder / 'cdc-manifest.json.gz'
    if not index_path.exists():
        return
    release = record['release']
    feed_path = folder / 'feed.json'
    document, raw = read_json(feed_path)
    publisher.digest(io.BytesIO(raw), release['feed'])
    checks = {}
    items, index = publisher.cdc_items(feed_path, document, release, base, checks)
    prior = historical_chunks(source, release, base, fetch)
    chunks = index['chunks']
    changed = False
    for artifact, _, local in items:
        spans = checks.get(artifact['url'])
        if not spans:
            continue
        reused = [key for *_, key in spans if key in prior]
        if not reused or all(chunks[key] == prior[key] for key in reused):
            continue
        changed = True
        for key in reused:
            if prior[key]['size'] != chunks[key]['size']:
                raise PlanError('Inconsistent historical CDC block size')
            chunks[key] = prior[key]
        if len(reused) < len(spans):
            added = [span for span in spans if span[-1] not in prior]
            repack_new_blocks(local, artifact, added, chunks)
    if not changed:
        return
    raw = json.dumps(index, separators=(',', ':'), ensure_ascii=False).encode()
    compressed = gzip.compress(raw, mtime=0)
    if len(raw) > 128 << 20 or len(compressed) > 32 << 20:
        raise PlanError('CDC index exceeds its budget')
    pin = publisher.delta_feed['cdc_index'](document, release['platform'])
    pin.update(size=len(compressed), sha256=hashlib.sha256(compressed).hexdigest())
    feed = (json.dumps(document, separators=(',', ':'), sort_keys=True) + '\n').encode()
    if len(feed) > publisher.MAX_POLICY_BYTES:
        raise PlanError('CDC feed exceeds its budget')
    release['feed'].update(size=len(feed), sha256=hashlib.sha256(feed).hexdigest())
    updated = (json.dumps(record, indent=2) + '\n').encode()
    # Change only the signing job's copy, never the discovery/build artifact.
    with tempfile.TemporaryDirectory(dir=folder) as scratch:
        stage = Path(scratch)
        write_bytes(stage / index_path.name, compressed)
        write_bytes(stage / feed_path.name, feed)
        write_bytes(stage / path.name, updated)
        for dest in (index_path, feed_path, path):
            (stage / dest.name).replace(dest)
    return updated


def prepare(current, history, evidence, validator, output, *, repo=None, verify_source_only=False,
            unsigned_test=False, validity_days=90, fetch=None, release_metadata=False, core_forward=False):
    records = read_records(current)
    if not records:
        raise PlanError('Current build must provide update release records')
    config = next(iter(records.values()))[0]['config']
    mode = config['mode']
    modes = ('unsigned-test',) if unsigned_test else ('official', 'windows-policy')
    if mode not in modes or config['updaterProtocol'] != 2:
        raise PlanError('Automatic publication requires v2 records in the selected release mode')
    policy_url = config['policyURL']
    trial_branch = mode == 'windows-policy' and policy_url == publisher.WINDOWS_TRIAL_BRANCH_POLICY_URL
    metadata_only = (release_metadata or trial_branch) and (evidence is None or core_forward) and not verify_source_only
    windows_forward = None
    if metadata_only and core_forward and mode == 'windows-policy':
        windows_forward = runpy.run_path(str(Path(__file__).with_name('desktop_delta_feed.py')))['windows_service_migration']
    if expected_config := os.environ.get('LAZYMIND_EXPECTED_UPDATE_CONFIG_JSON'):
        validate_publication_identity(records, expected_config)
    source = re.match(rf'^https://modelscope\.cn/datasets/({REPOSITORY})/resolve/master/', policy_url)
    if not source or (repo is not None and source[1] != repo):
        raise PlanError('Policy URL does not match the ModelScope publication repository')
    base = source[0]
    publisher.destination(policy_url, base)
    if 'https://modelscope.cn' not in {origin.rstrip('/') for origin in config['allowedOrigins']}:
        raise PlanError('Policy URL origin is not pinned by the build')

    builds = set()
    for record, _, _ in records.values():
        build = record['config']
        validate_record(record, config)
        platform = (build['platform'], build['arch'])
        if platform[0] == 'windows' and mode != 'windows-policy':
            raise PlanError('Windows publication requires windows-policy release records')
        if platform in builds or build['version'] != config['version']:
            raise PlanError('Expected one artifact per platform/architecture for the new version')
        builds.add(platform)
        artifacts = ['package', 'feed', 'components']
        if mode == 'windows-policy':
            manifest = record['release'].get('installedManifest')
            if (platform != ('windows', 'amd64') or build['audience'] != 'official' or build['channel'] not in ('stable', 'tag')
                    or not isinstance(manifest, dict) or type(manifest.get('size')) is not int
                    or not 0 < manifest['size'] <= publisher.MAX_INSTALLED_MANIFEST_BYTES
                    or not re.fullmatch(r'[0-9a-f]{64}', manifest.get('sha256', ''))):
                raise PlanError('Windows policy requires a signed installed manifest')
            artifacts.append('installedManifest')
        for artifact in artifacts:
            publisher.destination(record['release'][artifact]['url'], base)

    if fetch is None:
        opener = build_opener(publisher.PinnedRedirects(config['allowedOrigins']))
        fetch = lambda url: opener.open(url, timeout=60)
    previous = publisher.read_remote_policy(fetch, policy_url)
    historical_records = read_records(history)
    reports = read_reports(evidence)
    selected = dict(records)
    pairs, edges = [], []
    sequence = 1
    if previous is None:
        if historical_records or reports:
            raise PlanError('No published policy exists for the requested upgrade source')
    else:
        with tempfile.TemporaryDirectory(prefix='lm-published-policy-') as tmp:
            old_path = Path(tmp) / 'policy.json'
            write_bytes(old_path, previous)
            for target_id, (target, _, target_path) in records.items():
                config_file = Path(tmp) / 'config.json'
                config_file.write_text(json.dumps(target['config']), encoding='utf-8')
                publication = verified_policy(validator, old_path, config_file)
                sequence = publication['policySequence'] + 1
                if any(release['releaseId'] == target_id for release in publication['releases']):
                    raise PlanError('The release is already in the signed public policy')
                # A shared official pointer can already contain the other OS.
                # Revoked releases and prior signing identities still count as
                # platform history: neither allows a new first-release bypass.
                if mode == 'official' and not any(r['platform'] == target['config']['platform'] for r in publication['releases']):
                    continue
                if not historical_records and not verify_source_only:
                    raise PlanError('An existing platform requires verified historical release records')
                # The verifier also checks that the target is newer than the latest matching release.
                latest = verified_policy(validator, old_path, config_file, source_only=True)
                revoked = set(publication['revoked'] or [])
                sources = [release for release in publication['releases'] if release['releaseId'] not in revoked
                           and all(release[key] == latest[key] for key in SOURCE_FIELDS)]
                if trial_branch:
                    semver = runpy.run_path(str(Path(__file__).with_name('desktop-update-delta.py')))['semver']
                    minimum = semver(WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION)
                    if semver(latest['version']) < minimum:
                        raise PlanError('Windows trial branch requires a published baseline at or above '
                                        + WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION)
                    check_installed_manifest_digest(target, target_path)
                    sources = [r for r in sources if semver(r['version']) >= minimum]
                for source in sources:
                    source_id = source['releaseId']
                    baseline = source_id == latest['releaseId']
                    pair = {'sourceReleaseId': source_id, 'targetReleaseId': target_id, 'dataProfile': target['formatProfile']}
                    pairs.append({**pair, 'sourceRelease': source, 'baseline': baseline})
                    # With no build artifact, the native job reconstructs even the latest
                    # source from the package and catalog pinned by this verified policy.
                    if verify_source_only and (not baseline or not historical_records):
                        continue
                    loaded = historical_records.get(source_id)
                    if loaded is None and metadata_only and not baseline and not (core_forward and trial_branch):
                        # The existing signed graph retains older compatibility routes.
                        continue
                    if loaded is None or loaded[0]['release'] != source:
                        raise PlanError('Source release record does not match published policy')
                    prior = loaded[0]
                    validate_record(prior, config)
                    # A supplied native index report still has to match both packages.
                    changed = prior['formatProfile'] != target['formatProfile']
                    windows_migration = windows_forward is not None and windows_forward(
                        prior['formatProfile'], target['formatProfile'])
                    if metadata_only and ((changed and not windows_migration) or (source_id, target_id) in reports):
                        if core_forward:
                            report = reports.pop((source_id, target_id), None)
                            if report is None and not baseline and not trial_branch:
                                continue  # Older releases can keep their existing signed routes.
                            edges.append(verified_index_edge(pair, prior, target, report, baseline))
                            selected[source_id] = loaded
                            continue
                        if baseline:
                            raise PlanError('Cannot verify the latest source against the new data format')
                        continue
                    # Clients that need a bridge must also trust the new signed policy.
                    selected[source_id] = loaded
                    if verify_source_only:
                        continue
                    if metadata_only:
                        source_class = {field: prior['componentDescriptor'][field] for field in RAG_CLASS_FIELDS}
                        transition = {'sourceClasses': [source_class],
                                      'targetComponentsSHA256': target['release']['components']['sha256']}
                        edge = {**pair, 'priority': 0, 'componentTransitions': {'rag': transition}}
                    else:
                        edge = verified_edge(pair, prior, target, reports.pop((source_id, target_id), None), baseline)
                    if edge is not None:
                        edges.append(edge)
    if reports:
        raise PlanError('Unexpected compatibility evidence')

    output.mkdir(parents=True, exist_ok=True)
    if output.is_symlink() or any(output.iterdir()):
        raise PlanError('Publication plan directory must be empty')
    if not verify_source_only:
        for pair in pairs:
            if pair['baseline']:
                rid = pair['targetReleaseId']
                target, _, path = selected[rid]
                if updated := reuse_cdc(target, path, pair['sourceRelease'], base, fetch):
                    selected[rid] = (target, updated, path)
    write_json(output / 'pairs.json', pairs)
    if previous is not None:
        write_bytes(output / 'previous-envelope.json', previous)
    expected = 'absent' if previous is None else hashlib.sha256(previous).hexdigest()
    write_bytes(output / 'expected-policy-sha256', (expected + '\n').encode('ascii'))
    for rid, (_, raw, _) in selected.items():
        folder = output / 'records' / rid
        folder.mkdir(parents=True)
        write_bytes(folder / 'release.json', raw)
    if not verify_source_only:
        now = datetime.now(timezone.utc).replace(microsecond=0)
        plan = {'policySequence': sequence, 'issuedAt': now.isoformat(),
            'expiresAt': (now + timedelta(days=validity_days)).isoformat(), 'releaseIds': list(selected),
            'edges': edges, 'revoked': []}
        if release_metadata:
            plan['releaseMetadata'] = True
        if trial_branch and metadata_only and previous is not None:
            plan['windowsTrialMinimumSourceVersion'] = WINDOWS_TRIAL_MINIMUM_SOURCE_VERSION
        write_json(output / 'plan.json', plan)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--current', type=Path, required=True)
    parser.add_argument('--history', type=Path)
    parser.add_argument('--evidence', type=Path)
    parser.add_argument('--validator', type=Path, required=True)
    parser.add_argument('--output-dir', type=Path, required=True)
    parser.add_argument('--repo', help='Expected ModelScope publication repository (owner/name)')
    parser.add_argument('--verify-source-only', action='store_true')
    parser.add_argument('--release-metadata', action='store_true')
    parser.add_argument('--core-forward', action='store_true')
    parser.add_argument('--unsigned-test', action='store_true')
    parser.add_argument('--validity-days', type=int, default=90)
    args = parser.parse_args()
    if not 1 <= args.validity_days <= 365:
        parser.error('--validity-days must be between 1 and 365')
    try:
        prepare(args.current, args.history, args.evidence, args.validator.resolve(), args.output_dir, repo=args.repo,
                verify_source_only=args.verify_source_only, unsigned_test=args.unsigned_test, validity_days=args.validity_days,
                release_metadata=args.release_metadata, core_forward=args.core_forward)
    except PlanError as exc:
        raise SystemExit(f'Desktop update plan rejected: {exc}') from None
    except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError):
        # Network errors can contain temporary signed URLs.
        raise SystemExit('Desktop update plan rejected: could not load the publication inputs') from None


if __name__ == '__main__':
    main()
