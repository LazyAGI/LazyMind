#!/usr/bin/env python3
"""Publish verified desktop update files, then one signed policy. No private key is needed."""
import argparse
import hashlib
from http.client import IncompleteRead
import json
import logging
import os
from pathlib import Path
import re
import socket
import subprocess
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit, unquote
from urllib.request import HTTPRedirectHandler, Request, build_opener


MAX_POLICY_BYTES = 1024 * 1024
MAX_INSTALLED_MANIFEST_BYTES = 4 * 1024 * 1024
WINDOWS_TRIAL_BRANCH_POLICY_URL = ('https://modelscope.cn/datasets/sunjh2222/lazymind-updates/resolve/master/'
                                   'updates/windows-test/trial-1/in-place/branch/policy.json')
log = logging.getLogger('desktop-update-publication')


class VerificationError(ValueError):
    """A verification failure with a locally defined, safe-to-log message."""


class ArtifactIntegrityError(VerificationError):
    """A response body differs from the signed size or digest."""


class PinnedRedirects(HTTPRedirectHandler):
    def __init__(self, origins):
        self.origins = {origin.rstrip('/') for origin in origins}

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        parsed = urlsplit(newurl)
        if (parsed.scheme != 'https' or parsed.username or parsed.password or parsed.fragment
                or f'{parsed.scheme}://{parsed.netloc}' not in self.origins):
            raise VerificationError('Untrusted update download redirect')
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def destination(url, base):
    if not isinstance(url, str) or not url.startswith(base):
        raise ValueError('Policy/artifact URL does not match upload repository')
    parsed = urlsplit(url)
    relative = url[len(base):]
    if (parsed.query or parsed.fragment or unquote(relative) != relative or '\\' in relative
            or any(part in ('', '.', '..') for part in relative.split('/'))):
        raise ValueError('Unsafe publication path')
    return relative


def check_transfer_complete(stream):
    # HTTPResponse.read(n) can return EOF without raising on a truncated transfer.
    remaining = getattr(stream, 'length', None)
    if remaining is not None and remaining > 0:
        raise IncompleteRead(b'', remaining)


def read_remote_policy(fetch, url, *, missing_ok=True):
    try:
        with fetch(url) as stream:
            data = stream.read(MAX_POLICY_BYTES + 1)
            if len(data) > MAX_POLICY_BYTES:
                raise ValueError('Remote policy too large')
            check_transfer_complete(stream)
            return data
    except HTTPError as error:
        if missing_ok and error.code == 404:
            error.close()
            return None
        raise


def envelope_key_id(raw):
    return json.loads(raw)['keyId']


def digest(stream, expected, *, write=None):
    size, hashed = 0, hashlib.sha256()
    while chunk := stream.read(min(1024 * 1024, expected['size'] - size + 1)):
        size += len(chunk)
        if size > expected['size']:
            raise ArtifactIntegrityError(f'Artifact size mismatch: expected {expected["size"]} bytes, received at least {size}')
        hashed.update(chunk)
        if write is not None:
            write(chunk)
    check_transfer_complete(stream)
    if size != expected['size']:
        raise ArtifactIntegrityError(f'Artifact size mismatch: expected {expected["size"]} bytes, received {size}')
    if hashed.hexdigest() != expected['sha256']:
        raise ArtifactIntegrityError('Artifact SHA-256 hash mismatch')


def verified_read(read, filename, *, retry_integrity=False):
    for attempt in range(1, 4):
        try:
            return read()
        except Exception as error:
            # urllib errors can contain signed URLs. Log only trusted descriptions.
            cause = error.reason if isinstance(error, URLError) and not isinstance(error, HTTPError) else error
            if isinstance(error, HTTPError):
                reason = f'HTTP {error.code}'
                retry = error.code in (404, 408, 429, 500, 502, 503, 504)
                error.close()
            else:
                if isinstance(error, VerificationError):
                    reason = str(error)
                elif isinstance(cause, IncompleteRead):
                    reason = 'Artifact size mismatch: incomplete transfer'
                else:
                    reason = type(cause).__name__
                retry = isinstance(cause, (TimeoutError, ConnectionError, IncompleteRead)) or (
                    isinstance(cause, socket.gaierror) and cause.errno == socket.EAI_AGAIN) or (
                    retry_integrity and isinstance(error, ArtifactIntegrityError))
            if not retry or attempt == 3:
                log.error('Read of %s failed (attempt %d/3): %s', filename, attempt, reason)
                raise
        log.warning('Retrying read of %s after attempt %d/3: %s', filename, attempt, reason)
        time.sleep(2 ** (attempt - 1))


def trial_package_metadata(api, repo, policy_destination):
    root = policy_destination.rsplit('/', 1)[0] + '/releases'
    try:
        files = api.legacy.list_repo_files(repo, 'dataset', revision='master', root=root)
    except Exception as error:
        cause = error.__cause__ or error
        if (getattr(cause, 'status_code', None) in (401, 403)
                or getattr(cause, 'error_code', None) in ('E3001', 'E3002')):
            raise VerificationError('ModelScope package metadata authorization failed') from None
        log.warning('ModelScope package metadata unavailable, falling back to full readback')
        return {}
    entries = {}
    for file in files:
        if isinstance(file, dict) and isinstance(path := file.get('Path'), str) and path.endswith('/package.exe'):
            entries[path] = None if path in entries else file
    return entries


def verify_trial_package_metadata(fetch, artifact, metadata):
    if not metadata or metadata.get('IsLFS') is not True:
        return False
    size, sha256 = metadata.get('Size'), metadata.get('Sha256')
    if type(size) is not int or size <= 0 or not isinstance(sha256, str) or not re.fullmatch(r'[0-9a-f]{64}', sha256):
        return False
    if size != artifact['size']:
        raise VerificationError('Historical package metadata size mismatch')
    if sha256 != artifact['sha256']:
        raise VerificationError('Historical package metadata SHA-256 mismatch')
    request = Request(artifact['url'], headers={'Range': 'bytes=0-0'})
    try:
        with fetch(request) as stream:
            if stream.status != 206 or stream.headers.get('Content-Range') != f'bytes 0-0/{size}':
                return False
            data = stream.read(2)
            check_transfer_complete(stream)
            return len(data) == 1
    except HTTPError as error:
        if error.code in (405, 416, 501):
            error.close()
            return False
        raise


def check_legacy_windows_history(policy, previous):
    windows = {release['releaseId']: release for release in policy['releases'] if release['platform'] == 'windows'}
    if not windows:
        return
    previous = previous or {}
    prior_releases = {release['releaseId']: release for release in previous.get('releases') or ()}
    if any(release != prior_releases.get(release_id) for release_id, release in windows.items()):
        raise ValueError('Legacy Windows releases must come unchanged from the signed publication history')
    windows_ids = set(windows)
    for name, fields in (('edges', ('sourceReleaseId', 'targetReleaseId')),
                         ('repairAcceptances', ('sourceReleaseId', 'failedTargetReleaseId', 'repairReleaseId'))):
        prior_entries = previous.get(name) or ()
        for entry in policy.get(name) or ():
            if windows_ids.intersection(entry[field] for field in fields) and entry not in prior_entries:
                raise ValueError('Legacy Windows upgrade and repair entries must come from signed publication history')
    revoked = windows_ids.intersection(policy.get('revoked') or ())
    prior_revoked = windows_ids.intersection(previous.get('revoked') or ())
    if revoked != prior_revoked:
        raise ValueError('Legacy Windows revocations must come unchanged from the signed publication history')


def delta_items(feed_path, release, policy, base):
    # The signed feed hash authenticates the index; addressing is derived from
    # the signed feed directory and release IDs, never from a local filename in it.
    if release.get('updaterProtocol') != 2:
        return []
    feed = release['feed']
    if feed['size'] > 1024 * 1024:
        return []  # Legacy opaque feed, outside the optional delta index budget.
    raw = feed_path.read_bytes()
    if len(raw) > 1024 * 1024 or len(raw) != feed['size'] or hashlib.sha256(raw).hexdigest() != feed['sha256']:
        raise ValueError('Invalid delta feed bytes')
    if not raw.lstrip().startswith(b'{'):
        return []  # Older feeds can be YAML.
    document = json.loads(raw)
    index = document.get('fileDelta')
    result = []
    if release['platform'] == 'darwin' and (metadata := document.get('releaseMetadata')):
        descriptor = metadata['macInventory']
        if (type(descriptor.get('size')) is not int or not 0 < descriptor['size'] <= 16 << 20
                or not re.fullmatch(r'[0-9a-f]{64}', descriptor.get('sha256', ''))):
            raise ValueError('Invalid macOS package inventory descriptor')
        local = feed_path.with_name('package-inventory.json.gz')
        if local.is_symlink() or not local.is_file():
            raise ValueError('Missing macOS package inventory')
        artifact = {**descriptor, 'url': feed['url'].rsplit('/', 1)[0] + '/' + local.name}
        with local.open('rb') as stream:
            digest(stream, artifact)
        result.append((artifact, destination(artifact['url'], base), local))
    if index is None:
        return result
    rid = release['releaseId']
    if (index['version'] != 1 or index['targetReleaseId'] != rid
            or index['targetPackageSHA256'] != release['package']['sha256']):
        raise ValueError('Delta feed target mismatch')
    eligible = {e['sourceReleaseId'] for e in (policy['edges'] or []) if e['targetReleaseId'] == rid}
    releases = {r['releaseId']: r for r in policy['releases']}
    for sid, entry in index['sources'].items():
        if (sid not in eligible or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}', sid)
                or entry['sourcePackageSHA256'] != releases[sid]['package']['sha256']
                or not re.fullmatch(r'[0-9a-f]{64}', entry['sha256'])
                or type(entry['size']) is not int or not 0 < entry['size'] < release['package']['size']):
            raise ValueError('Delta outside signed upgrade edge')
        local = feed_path.parent / 'deltas' / (sid + '.zip')
        if local.is_symlink() or local.parent.is_symlink() or not local.is_file():
            raise ValueError('Missing or unsafe local delta')
        artifact = {'url': feed['url'].rsplit('/', 1)[0] + '/deltas/' + sid + '.zip',
                    'sha256': entry['sha256'], 'size': entry['size']}
        with local.open('rb') as stream:
            digest(stream, artifact)
        result.append((artifact, destination(artifact['url'], base), local))
    return result


def publish(directory, policy_path, config_path, repo, *, api=None, fetch=None, validate=None, validator=None,
            expected_policy_sha256=None, verified_source_records=None, release_metadata=False):
    if release_metadata and expected_policy_sha256 is None:
        raise ValueError('Release metadata publication requires the planned history digest')
    log.info('Validating publication inputs')
    directory = Path(directory).resolve()
    config = json.loads(Path(config_path).read_text())
    expected_url = os.environ.get('LAZYMIND_EXPECTED_UPDATE_POLICY_URL')
    if expected_url and config.get('policyURL') != expected_url:
        raise ValueError('Update policy destination differs from the selected publication environment')
    if config.get('platform') == 'windows' and config.get('mode') != 'windows-policy':
        raise ValueError('Windows publication requires windows-policy mode')
    envelope = Path(policy_path).read_bytes()
    if len(envelope) > MAX_POLICY_BYTES:
        raise ValueError('Policy too large')
    def check(raw, historical=False, rotation_key=None):
        with tempfile.TemporaryDirectory(prefix='lm-policy-check-') as temp:
            filename = Path(temp) / 'policy.json'
            filename.write_bytes(raw)
            command = [str(validator), 'verify', '--config', str(config_path), '--envelope', str(filename)]
            if historical:
                command.append('--historical')
            if rotation_key:
                command.extend(['--check-shared-key', rotation_key, '--verified-source-records', str(verified_source_records)])
            result = subprocess.run(command,
                                    capture_output=True, text=True, timeout=30)
            if result.returncode:
                raise ValueError('Policy signature or contract verification failed')
            return json.loads(result.stdout)
    if validate is None:
        if not validator:
            raise ValueError('Offline policy validator is required')
        validate = check
        validate_history = lambda raw: check(raw, historical=True)
    else:
        validate_history = validate
    policy = validate(envelope)
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*', repo):
        raise ValueError('Invalid ModelScope repository')
    base = f'https://modelscope.cn/datasets/{repo}/resolve/master/'
    policy_url = config['policyURL']
    policy_destination = destination(policy_url, base)
    trusted = os.environ.get('LAZYMIND_EXPECTED_UPDATE_CONFIG_JSON')
    if trusted:
        template = json.loads(trusted)
        for field in ('trustDomain', 'audience', 'channel', 'mode', 'updaterProtocol', 'policyURL', 'signingIdentity', 'allowedOrigins', 'publicKeys'):
            if config[field] != template[field]:
                raise ValueError('Signed configuration differs from the selected publishing identity')

    if fetch is None:
        opener = build_opener(PinnedRedirects(config['allowedOrigins']))
        fetch = lambda url: opener.open(url, timeout=60)
    def verify_remote_artifact(artifact, *, missing_ok=False):
        try:
            with fetch(artifact['url']) as stream:
                digest(stream, artifact)
            return True
        except HTTPError as error:
            if missing_ok and error.code == 404:
                error.close()
                return False
            raise
    log.info('Checking the published policy')
    old = read_remote_policy(fetch, policy_url)
    if expected_policy_sha256 is not None:
        actual = 'absent' if old is None else hashlib.sha256(old).hexdigest()
        if expected_policy_sha256 != actual:
            raise ValueError('Remote policy does not match the publication plan')
    if old is None:
        log.info('No existing policy; starting the first publication')
    previous = validate_history(old) if old is not None else None
    if config.get('mode') != 'windows-policy':
        check_legacy_windows_history(policy, previous)
    if previous is not None:
        if release_metadata and envelope_key_id(envelope) != envelope_key_id(old):
            raise ValueError('Release metadata cannot prove that installed clients trust a new signing key')
        platforms = {r.get('platform') for p in (previous, policy) for r in p['releases']}
        if len(platforms) > 1:
            next_key = envelope_key_id(envelope)
            if next_key != envelope_key_id(old):
                if not validator or not verified_source_records:
                    raise ValueError('Shared policy key rotation requires verified native source records')
                check(old, historical=True, rotation_key=next_key)
        if envelope != old and policy['policySequence'] <= previous['policySequence']:
            raise ValueError('Policy sequence regression or conflict')
    # Validate every local file and destination before the first remote mutation.
    log.info('Verifying local release artifacts')
    items, seen = [], set()
    for release in policy['releases']:
        rid = release['releaseId']
        if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}', rid):
            raise ValueError('Invalid release ID')
        artifacts = [('package', 'package.zip' if release['platform'] == 'darwin' else 'package.exe'),
                     ('feed', 'feed.json'), ('components', 'components.json')]
        if config.get('mode') == 'windows-policy':
            if not isinstance(release.get('installedManifest'), dict):
                raise ValueError('Missing installed manifest descriptor')
            artifacts.append(('installedManifest', 'installed-manifest.json'))
        for kind, filename in artifacts:
            artifact = release[kind]
            target = destination(artifact['url'], base)
            if trusted and artifact['url'] != policy_url.rsplit('/', 1)[0] + f'/releases/{rid}/{filename}':
                raise ValueError('Signed artifact destination differs from the selected publication directory')
            if not target.endswith(f'/releases/{rid}/{filename}') or target in seen or target == policy_destination:
                raise ValueError('Invalid or duplicate immutable destination')
            seen.add(target)
            files = list(directory.glob(f'**/{rid}/{filename}'))
            if len(files) > 1:
                raise ValueError('Duplicate local release files')
            local = files[0] if files else None
            if local is not None:
                if local.is_symlink() or not local.is_file() or not local.resolve().is_relative_to(directory):
                    raise ValueError('Unsafe local artifact path')
                with local.open('rb') as stream:
                    digest(stream, artifact)
            if kind == 'feed' and local is not None:
                for patch, dest, file in delta_items(local, release, policy, base):
                    if dest in seen:
                        raise ValueError('Duplicate delta destination')
                    seen.add(dest)
                    items.append((patch, dest, file))
            items.append((artifact, target, local))
    if api is None:
        token = os.environ.get('MODELSCOPE_API_TOKEN')
        if not token:
            raise ValueError('MODELSCOPE_API_TOKEN is required')
        from modelscope_hub import HubApi
        api = HubApi(token=token, endpoint='https://modelscope.cn')

    historical_packages = {}
    if (not release_metadata and previous is not None and config.get('mode') == 'windows-policy'
            and policy_url == WINDOWS_TRIAL_BRANCH_POLICY_URL and envelope_key_id(old) == envelope_key_id(envelope)):
        historical_packages = {release['package']['url']: release['package'] for release in previous['releases']
                               if release['platform'] == 'windows'}
    metadata = trial_package_metadata(api, repo, policy_destination) if historical_packages else {}

    def verify_existing(artifact, target):
        historical = historical_packages.get(artifact['url']) == artifact
        if historical and verify_trial_package_metadata(fetch, artifact, metadata.get(target)):
            log.info('Verified historical trial package metadata for %s', target)
            return True
        return verify_remote_artifact(artifact, missing_ok=not historical)

    prior_artifacts = {}
    if release_metadata and previous is not None:
        for release in previous['releases']:
            for kind in ('package', 'feed', 'components', 'installedManifest'):
                if artifact := release.get(kind):
                    prior_artifacts[artifact['url']] = artifact
    log.info('Verifying existing remote release artifacts')
    missing = []
    for artifact, target, local in items:
        if (prior := prior_artifacts.get(artifact['url'])) is not None:
            if prior != artifact:
                raise VerificationError('Immutable historical release artifact differs from signed history')
            continue
        if not verified_read(lambda: verify_existing(artifact, target), target.rsplit('/', 1)[-1]):
            if local is None:
                raise ValueError('Historical artifact missing remotely and locally')
            missing.append((artifact, target, local))

    def upload(source, target):
        api.upload_file(repo_id=repo, repo_type='dataset', path_or_fileobj=str(source), path_in_repo=target,
                        revision='master', commit_message='Publish desktop update artifact')
    for artifact, target, local in missing:
        log.info('Uploading immutable %s', local.name)
        upload(local, target)
        log.info('Reading back immutable %s', local.name)
        verified_read(lambda: verify_remote_artifact(artifact), local.name)
    # Workflows serialize this operation. Detect intervening external publishers too.
    log.info('Rechecking the previous policy')
    if read_remote_policy(fetch, policy_url) != old:
        raise ValueError('Remote policy changed during publication; retry with a new plan')
    if envelope == old:
        return
    with tempfile.TemporaryDirectory(prefix='lm-policy-publish-') as temp:
        snapshot = Path(temp) / 'policy.json'
        snapshot.write_bytes(envelope)
        log.info('Uploading signed policy')
        upload(snapshot, policy_destination)
    log.info('Reading back signed policy')
    if verified_read(lambda: read_remote_policy(fetch, policy_url, missing_ok=False), 'policy.json') != envelope:
        log.error('Read of policy.json failed: signed policy content mismatch')
        raise ValueError('Published policy readback mismatch')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', type=Path, required=True)
    parser.add_argument('--policy', type=Path, required=True)
    parser.add_argument('--config', type=Path, required=True)
    parser.add_argument('--repo', required=True)
    parser.add_argument('--validator', type=Path, required=True)
    parser.add_argument('--verified-source-records', type=Path, help='Current native verification records for shared key rotation')
    parser.add_argument('--expected-policy-sha256', help="Required prior policy SHA-256, or 'absent' for the first release")
    parser.add_argument('--release-metadata', action='store_true', help='Trust unchanged historical artifacts from the signed policy')
    args = parser.parse_args()
    log.setLevel(logging.INFO)
    log.addHandler(logging.StreamHandler())
    try:
        publish(args.directory, args.policy, args.config, args.repo, validator=args.validator.resolve(),
                expected_policy_sha256=args.expected_policy_sha256, verified_source_records=args.verified_source_records, release_metadata=args.release_metadata)
    except Exception:
        # SDK/network errors may contain temporary signed URLs or credentials.
        raise SystemExit('Desktop update publication failed; policy must not be assumed published. Reconcile remote state before retrying.') from None
    print('Desktop update files and signed policy publicly verified.')
