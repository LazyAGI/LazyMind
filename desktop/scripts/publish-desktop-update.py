#!/usr/bin/env python3
"""Publish verified desktop update files, then one signed policy. No private key is needed."""
import argparse
from collections import deque
from concurrent.futures import ThreadPoolExecutor
import gzip
import hashlib
from http.client import IncompleteRead
import json
import logging
import os
from pathlib import Path
import re
import runpy
import socket
import subprocess
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit, unquote
from urllib.request import HTTPRedirectHandler, Request, build_opener
import zlib


readback = runpy.run_path(str(Path(__file__).with_name('artifact_readback.py')))
PACK_READ_WORKERS = 8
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


def verify_pack(data, spans):
    # An intact historical pack can still be addressed at the wrong offset.
    for offset, length, size, key in spans:
        decoder = zlib.decompressobj()
        try:
            raw = decoder.decompress(data[offset:offset + length], size + 1)
        except zlib.error as error:
            raise ArtifactIntegrityError('Invalid compressed CDC block') from error
        if (len(raw) != size or not decoder.eof or decoder.unused_data or decoder.unconsumed_tail
                or hashlib.sha256(raw).hexdigest() != key):
            raise ArtifactIntegrityError('CDC block differs from its signed inventory')


def descriptor(value, limit):
    return (isinstance(value, dict) and type(value.get('size')) is int and 0 < value['size'] <= limit
            and isinstance(value.get('sha256'), str) and re.fullmatch('[0-9a-f]{64}', value['sha256']))


def verify_windows_source_feed(document, release):
    # Both guarded NSIS and CDC recover ownership from the installed release.
    if release.get('updaterProtocol') != 2:
        raise VerificationError('Unsupported Windows source feed')
    inventory = document.get('windowsInventory')
    if (not isinstance(inventory, dict) or type(inventory.get('version')) is not int
            or not isinstance(inventory.get('emptyDirectories'), list)
            or inventory != dict(version=1, targetReleaseId=release['releaseId'],
                                 targetPackageSHA256=release['package']['sha256'],
                                 emptyDirectories=inventory['emptyDirectories'])):
        raise VerificationError('Windows source inventory differs from signed release')
    directories = set()
    for name in inventory['emptyDirectories']:
        if (not isinstance(name, str) or name.casefold() in directories
                or any(not part or part.endswith((' ', '.')) or re.search(r'[\\:<>"|?*\x00-\x1f]', part)
                       for part in name.split('/'))):
            raise VerificationError('Invalid Windows source directory')
        directories.add(name.casefold())
    for name in directories:
        parent = name.rpartition('/')[0]
        while parent:
            if parent in directories:
                raise VerificationError('Windows empty source directory has children')
            parent = parent.rpartition('/')[0]
    if 'cdc' in document:
        pin = document['cdc']
        if (not descriptor(pin, 32 << 20) or set(pin) != {'version', 'size', 'sha256'}
                or type(pin['version']) is not int or pin['version'] != 1):
            raise VerificationError('Invalid Windows source CDC index')
    python_pin = document.get('windowsPythonSHA256', '')
    if python_pin != '' and ('cdc' not in document or not isinstance(python_pin, str)
                             or not re.fullmatch('[0-9a-f]{64}', python_pin)):
        raise VerificationError('Invalid Windows source Python inventory')
    if 'windowsUninstaller' in document and not descriptor(document['windowsUninstaller'], (1 << 53) - 1):
        raise VerificationError('Invalid Windows source uninstaller')


def decode_cdc_metadata(stream):
    with gzip.GzipFile(fileobj=stream) as compressed:
        raw = compressed.read((128 << 20) + 1)
    if len(raw) > 128 << 20:
        raise ValueError('CDC metadata exceeds its budget')
    return json.loads(raw)


def cdc_manifest(document, release, metadata):
    pin = document['cdc']
    if (not isinstance(pin, dict) or set(pin) != {'version', 'size', 'sha256'}
            or type(pin['version']) is not int or pin['version'] != 1):
        raise ValueError('Invalid CDC feed')
    manifest = metadata('cdc-manifest.json.gz', pin)
    identity = {'version': 1, 'targetReleaseId': release['releaseId'], 'targetPackageSHA256': release['package']['sha256']}
    target = {**identity, 'arch': release['arch'], 'platform': release['platform']}
    if (set(manifest) != target.keys() | {'files', 'chunks'} or any(manifest[k] != v for k, v in target.items())
            or not manifest['files'] or not isinstance(manifest['chunks'], dict)):
        raise ValueError('CDC index differs from native target')
    return manifest, identity


def cdc_items(feed_path, document, release, base, pack_checks):
    # Only the signed feed directory and validated hashes choose destinations.
    folder = feed_path.parent
    prefix = release['feed']['url'].rsplit('/', 1)[0]
    shared = prefix.rsplit('/', 2)[0] + '/packs/'
    result = []

    def metadata(name, pin):
        local = folder / name
        if not descriptor(pin, 32 << 20) or local.is_symlink() or not local.is_file():
            raise ValueError('Missing or invalid CDC metadata')
        artifact = {'url': prefix + '/' + name, 'size': pin['size'], 'sha256': pin['sha256']}
        with local.open('rb') as stream:
            digest(stream, artifact)
            stream.seek(0)
            decoded = decode_cdc_metadata(stream)
        result.append((artifact, destination(artifact['url'], base), local))
        return decoded

    manifest, identity = cdc_manifest(document, release, metadata)
    chunks = manifest['chunks']
    files, used = {}, set()
    for entry in manifest['files']:
        name = entry['path']
        if (name in files or type(entry['size']) is not int or entry['size'] < 0
                or not re.fullmatch('[0-9a-f]{64}', entry['sha256'])
                or any(key not in chunks for key in entry['chunks'])
                or sum(chunks[key]['size'] for key in entry['chunks']) != entry['size']):
            raise ValueError('Invalid CDC file inventory')
        files[name] = entry
        used.update(entry['chunks'])
    if used != chunks.keys() or sum(f['size'] for f in files.values()) > release['package']['unpackedBytes']:
        raise ValueError('CDC chunks or size differ from the target inventory')
    if release['platform'] == 'darwin':
        recipe = metadata('cdc-mac-install.json.gz', document.get('macInstall'))
        if (not descriptor(recipe, release['package']['unpackedBytes'] + (128 << 20))
                or len(recipe['files']) != len(files)
                or {item['path']: item['size'] for item in recipe['files']} != {n: f['size'] for n, f in files.items()}):
            raise ValueError('Mac install layout differs from CDC inventory')
    else:
        inventory = document.get('windowsInventory', {})
        installed = files.get('resources/installed-manifest.json', {})
        if (not descriptor(document.get('windowsUninstaller'), (1 << 53) - 1)
                or not isinstance(inventory.get('emptyDirectories'), list) or any(inventory.get(k) != v for k, v in identity.items())
                or any(installed.get(k) != release['installedManifest'][k] for k in ('size', 'sha256'))):
            raise ValueError('Windows inventory differs from CDC target')

    packs = {}
    for key, span in chunks.items():
        name, size = span['pack'], span['packSize']
        if (not re.fullmatch('[0-9a-f]{64}', key) or not re.fullmatch('[0-9a-f]{64}', name)
                or any(type(span[k]) is not int for k in ('packSize', 'offset', 'length', 'size'))
                or not 0 < size <= 4 << 20 or not 0 < span['size'] <= 128 << 10
                or not 0 < span['length'] <= span['size'] + 1024 or not 0 <= span['offset'] <= size - span['length']):
            raise ValueError('Invalid CDC pack span')
        packs.setdefault(name, []).append((span['offset'], span['length'], size, span['size'], key))
    for name, spans in packs.items():
        end, size = 0, spans[0][2]
        filename = name + '.pack'
        artifact = {'url': shared + filename, 'size': size, 'sha256': name}
        checks = pack_checks.setdefault(artifact['url'], set())
        for offset, length, expected, raw_size, key in sorted(spans):
            if offset < end or size != expected:
                raise ValueError('Inconsistent CDC pack')
            end = offset + length
            checks.add((offset, length, raw_size, key))
        local = folder / 'packs' / filename
        if local.parent.is_symlink() or local.is_symlink():
            raise ValueError('Unsafe CDC pack path')
        if not local.exists():
            local = None  # Reused packs must already exist and match on the server.
        elif not local.is_file():
            raise ValueError('Invalid local CDC pack')
        result.append((artifact, destination(artifact['url'], base), local))
    return result, manifest


def delivery_items(feed_path, release, base, pack_checks):
    # The signed feed hash authenticates the index; addressing is derived from
    # the signed feed directory and release IDs, never from a local filename in it.
    if release.get('updaterProtocol') != 2:
        return []
    if (feed_path.parent / 'deltas').exists():
        raise ValueError('Unsupported pair delta archives')
    feed = release['feed']
    if feed['size'] > 1024 * 1024:
        return []  # Legacy opaque feed.
    raw = feed_path.read_bytes()
    if len(raw) > 1024 * 1024 or len(raw) != feed['size'] or hashlib.sha256(raw).hexdigest() != feed['sha256']:
        raise ValueError('Invalid update feed bytes')
    if not raw.lstrip().startswith(b'{'):
        return []  # Older feeds can be YAML.
    document = json.loads(raw)
    if 'fileDelta' in document:
        raise ValueError('Unsupported pair delta release')
    if 'cdc' in document:
        items, _ = cdc_items(feed_path, document, release, base, pack_checks)
        return items
    return []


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
    unstaged_feeds = set()
    pack_checks = {}

    def verify_remote_artifact(artifact, *, missing_ok=False):
        try:
            url = artifact['url']
            if url.endswith(('/package.exe', '/package.zip')) and artifact['size'] >= readback['RANGE_THRESHOLD']:
                hashed = hashlib.sha256()
                for chunk in readback['read_artifact'](fetch, url, artifact['size'], retry=verified_read):
                    hashed.update(chunk)
                if hashed.hexdigest() != artifact['sha256']:
                    raise ArtifactIntegrityError('Artifact SHA-256 hash mismatch')
                return True
            with fetch(url) as stream:
                spans = pack_checks.get(url)
                raw = bytearray()
                digest(stream, artifact, write=raw.extend if spans or url in unstaged_feeds or url in required_feeds else None)
                if spans:
                    verify_pack(raw, spans)
                elif raw:
                    document = json.loads(raw) if raw.lstrip().startswith(b'{') else {}
                    if 'fileDelta' in document:
                        raise VerificationError('Unsupported pair delta feed')
                    if url in unstaged_feeds and 'cdc' in document:
                        raise VerificationError('New CDC publication requires a staged feed and index')
                    if url in required_feeds:
                        verify_windows_source_feed(document, required_feeds[url])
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
    items, seen, shared_packs = [], set(), {}
    windows_targets = set()
    historical_feeds = {r['releaseId']: r.get('feed') for r in previous['releases']} if previous else {}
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
            if kind == 'feed' and release.get('updaterProtocol') == 2:
                new_feed = historical_feeds.get(rid) != artifact
                if release['platform'] == 'windows' and (new_feed or local is not None):
                    windows_targets.add(rid)
                if new_feed and local is None and artifact['size'] <= MAX_POLICY_BYTES:
                    unstaged_feeds.add(artifact['url'])
            if kind == 'feed' and local is not None:
                for item, dest, file in delivery_items(local, release, base, pack_checks):
                    if dest.endswith('.pack'):
                        prior, paths = shared_packs.setdefault(dest, (item, []))
                        if prior != item:
                            raise ValueError('Conflicting shared CDC pack')
                        if file is not None:
                            paths.append(file)
                        continue
                    if dest in seen:
                        raise ValueError('Duplicate CDC destination')
                    seen.add(dest)
                    items.append((item, dest, file))
            items.append((artifact, target, local))
    packs = []
    for target, (artifact, paths) in shared_packs.items():
        for local in paths:
            data = bytearray()
            with local.open('rb') as stream:
                digest(stream, artifact, write=data.extend)
            verify_pack(data, pack_checks[artifact['url']])
        packs.append((artifact, target, paths[0] if paths else None))
    # A cold Windows client must recover the installed version's directory
    # and uninstaller proof even when metadata-only publication skips old EXEs.
    sources = {edge['sourceReleaseId'] for edge in policy.get('edges') or []
               if edge['targetReleaseId'] in windows_targets}
    required_feeds = {r['feed']['url']: r for r in policy['releases'] if r['releaseId'] in sources}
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

    prior_artifacts = {}
    if release_metadata and previous is not None:
        for release in previous['releases']:
            for kind in ('package', 'feed', 'components', 'installedManifest'):
                if artifact := release.get(kind):
                    prior_artifacts[artifact['url']] = artifact

    def check_existing(item):
        artifact, target, local = item
        required = artifact['url'] in required_feeds
        if required and not 0 < artifact['size'] <= MAX_POLICY_BYTES:
            raise VerificationError('Invalid Windows source feed size')
        if (prior := prior_artifacts.get(artifact['url'])) is not None:
            if prior != artifact:
                raise VerificationError('Immutable historical release artifact differs from signed history')
            if not required:
                return
        historical = historical_packages.get(artifact['url']) == artifact
        first_probe = True

        def probe():
            # Only a direct 404 on the initial lookup permits creation. A later
            # 404 after a timeout cannot prove the immutable object was absent.
            nonlocal first_probe
            missing_ok = first_probe and not historical
            first_probe = False
            if historical and verify_trial_package_metadata(fetch, artifact, metadata.get(target)):
                log.info('Verified historical trial package metadata for %s', target)
                return True
            return verify_remote_artifact(artifact, missing_ok=missing_ok)

        if not verified_read(probe, target.rsplit('/', 1)[-1]):
            if required:
                raise VerificationError('Missing Windows source feed for update')
            if local is None:
                raise ValueError('Historical artifact missing remotely and locally')
            return item

    # Finish every preflight before the first write. Keep large package reads
    # outside the pack pool so the two concurrency limits never stack.
    log.info('Verifying existing remote release artifacts')
    missing = [item for item in items if check_existing(item)]
    with ThreadPoolExecutor(max_workers=PACK_READ_WORKERS) as pool:
        missing_packs = [item for item in pool.map(check_existing, packs) if item]
    log.info('CDC packs: %d checked, %d to upload', len(packs), len(missing_packs))

    def upload(source, target):
        api.upload_file(repo_id=repo, repo_type='dataset', path_or_fileobj=str(source), path_in_repo=target,
                        revision='master', commit_message='Publish desktop update artifact')

    def read_back(artifact, filename):
        log.info('Reading back immutable %s', filename)
        verified_read(lambda: verify_remote_artifact(artifact), filename)

    for artifact, target, local in missing:
        log.info('Uploading immutable %s', local.name)
        upload(local, target)
        read_back(artifact, local.name)

    # The SDK writes one revision at a time. Only independent GETs overlap.
    with ThreadPoolExecutor(max_workers=PACK_READ_WORKERS) as pool:
        pending = deque()
        for artifact, target, local in missing_packs:
            if len(pending) == PACK_READ_WORKERS:
                pending.popleft().result()
            upload(local, target)
            pending.append(pool.submit(read_back, artifact, local.name))
        for result in pending:
            result.result()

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
