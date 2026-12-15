"""The v2 policy authenticates the bytes of feed.json, including its optional file deltas."""
import argparse
from functools import cache
import hashlib
import json
from pathlib import Path
import re
import shutil
import zipfile

MAX_FEED = 1 << 20
ID = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z')
HASH = re.compile(r'[0-9a-f]{64}\Z')


@cache
def windows_formats():
    # Generated with update-format-v2.json. The offline signer embeds this same file.
    path = Path(__file__).resolve().parents[2] / 'local/local-runtime-manager/cmd/update-publisher/windows-formats.json'
    return json.loads(path.read_bytes())


def windows_core_change(source, target):
    formats = windows_formats()
    other = formats.get(source, {}).get('nonCoreSHA256', '')
    return bool(source != target and HASH.fullmatch(other) and other == formats.get(target, {}).get('nonCoreSHA256'))


def file_digest(path):
    with path.open('rb') as stream:
        digest = hashlib.sha256()
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
        return digest.hexdigest()


def check_delta_header(archive, source_id, source_hash, target):
    with zipfile.ZipFile(archive) as contents:
        headers = [entry for entry in contents.infolist() if entry.filename == 'delta.json']
        if len(headers) != 1 or headers[0].file_size > 32 << 20:
            raise ValueError('Invalid delta header')
        header = json.loads(contents.read(headers[0]))
    expected = {'schemaVersion': 1, 'sourceReleaseId': source_id, 'sourcePackageSHA256': source_hash,
                'targetReleaseId': target['releaseId'], 'targetPackageSHA256': target['package']['sha256'],
                'platform': target['platform'], 'arch': target['arch']}
    if any(header.get(key) != value for key, value in expected.items()):
        raise ValueError('Delta archive identity mismatch')
    return header


def windows_uninstaller(metadata):
    # Older releases have no attestation for their generated NSIS uninstaller.
    if 'windowsUninstaller' not in metadata:
        return {}
    item = metadata['windowsUninstaller']
    if (not isinstance(item, dict) or set(item) != {'size', 'sha256'} or type(item['size']) is not int
            or not 0 < item['size'] <= (1 << 53) - 1 or not isinstance(item['sha256'], str)
            or not HASH.fullmatch(item['sha256'])):
        raise ValueError('Invalid native Windows uninstaller descriptor')
    return {'windowsUninstaller': item}


def make_index(release, sources, directory, proof=None):
    index = {'version': 1, 'targetReleaseId': release['releaseId'],
             'targetPackageSHA256': release['package']['sha256'], 'sources': {}}
    if proof is not None:
        if (proof['releaseId'] != release['releaseId'] or proof['packageSHA256'] != release['package']['sha256']
                or proof['installedManifestSHA256'] != release['installedManifest']['sha256']):
            raise ValueError('Windows delta build proof differs from target release')
        index['emptyDirectories'] = proof['emptyDirectories']
        if type(proof.get('windowsFileDelta')) is int and proof['windowsFileDelta'] == 1:
            index['windowsFileDelta'] = 1
    for sid, source_hash in sorted(sources.items()):
        if not ID.fullmatch(sid) or not HASH.fullmatch(source_hash):
            raise ValueError('Invalid delta source identity')
        archive = directory / (sid + '.zip')
        size = archive.stat().st_size
        if size <= 0 or archive.is_symlink():
            raise ValueError('Invalid delta archive')
        if size < release['package']['size']:
            header = check_delta_header(archive, sid, source_hash, release)
            if release['platform'] == 'windows':
                # Replacing the expanded Python environment needs the full installer.
                changed = [entry['path'] for entry in header['entries']] + header['remove']
                if any(path.casefold() == 'resources/runtime/python-runtime.zip' for path in changed):
                    continue
            index['sources'][sid] = {'sourcePackageSHA256': source_hash, 'sha256': file_digest(archive), 'size': size}
            if release['platform'] == 'darwin' and header.get('macInstall'):
                recipe = header['macInstall']
                if not HASH.fullmatch(recipe['sha256']) or not 0 < recipe['size'] <= release['package']['unpackedBytes'] + (128 << 20):
                    raise ValueError('Invalid prepared Mac package')
                index['sources'][sid]['macPackage'] = {k: recipe[k] for k in ('sha256', 'size')}
    return index


def feed_bytes(feed, index):
    raw = (json.dumps({**feed, 'fileDelta': index}, separators=(',', ':'), sort_keys=True) + '\n').encode()
    if len(raw) > MAX_FEED:
        raise ValueError('Delta feed exceeds metadata budget')
    return raw


def validate_feed_extension(original, updated, release):
    # Verification may add or replace the admitted source list. Everything
    # else comes from the immutable feed of this exact native build.
    if release['platform'] == 'windows':
        windows_uninstaller(original)
        windows_uninstaller(updated)
    mutable = {'fileDelta'}
    if release['platform'] == 'darwin' and 'releaseMetadata' not in original:
        mutable.add('releaseMetadata')
    if {k: v for k, v in original.items() if k not in mutable} != {k: v for k, v in updated.items() if k not in mutable}:
        raise ValueError('Native verification changed full-package feed metadata')
    identity = {'version': 1, 'targetReleaseId': release['releaseId'], 'targetPackageSHA256': release['package']['sha256']}
    before = original.get('fileDelta', identity)
    after = updated.get('fileDelta', identity)
    for index in (before, after):
        if not isinstance(index, dict) or any(index.get(k) != v for k, v in identity.items()):
            raise ValueError('Delta feed differs from native target identity')
    if {k: v for k, v in before.items() if k != 'sources'} != {k: v for k, v in after.items() if k != 'sources'}:
        raise ValueError('Native verification changed immutable delta build metadata')


def finalize(current, verification, platform, *, windows_trial_metadata=False, mac_metadata=None):
    # Only the feed descriptor may change after verifying compatibility.
    record_file, = current.glob('*/release.json')
    record = json.loads(record_file.read_bytes())
    release = record['release']
    rid = release['releaseId']
    if not ID.fullmatch(rid) or record_file.parent.name != rid:
        raise ValueError('Invalid target directory')
    output = verification / 'delta' / rid
    archives = output / 'deltas'
    sources = {}
    for archive in archives.glob('*.zip'):
        sid = archive.stem
        if not ID.fullmatch(sid):
            raise ValueError('Invalid source directory')
        source_record = json.loads((verification / 'records' / platform / sid / 'release.json').read_bytes())
        source = source_record['release']
        if source['releaseId'] != sid:
            raise ValueError('Delta source differs from its verified release record')
        metadata_only = windows_trial_metadata or mac_metadata is not None
        changed = source_record['formatProfile'] != record['formatProfile']
        if windows_trial_metadata and changed:
            if platform != 'windows' or not windows_core_change(source_record['formatProfile'], record['formatProfile']):
                raise ValueError('Windows delta has an unsupported format change')
        elif not metadata_only or changed:
            report = json.loads((verification / 'evidence' / platform / (sid + '.json')).read_bytes())
            if report['passed'] is not True or report['sourceReleaseId'] != sid or report['targetReleaseId'] != rid:
                raise ValueError('Delta is outside an admitted native pair')
            if metadata_only:
                proof = report.get('packagePair', {})
                if (report.get('sourceDataProfile') != source_record['formatProfile']
                        or report.get('dataProfile') != record['formatProfile']
                        or proof.get('sourcePackageSHA256') != source['package']['sha256']
                        or proof.get('targetPackageSHA256') != release['package']['sha256']):
                    raise ValueError('Delta is outside the verified RAG package pair')
        sources[sid] = source['package']['sha256']
    proof = None
    if release['platform'] == 'windows':
        path = record_file.parent / 'delta-build.json'
        if path.is_file():
            proof = json.loads(path.read_bytes())
        elif sources:
            raise ValueError('Missing Windows delta build proof')
    original = (record_file.parent / 'feed.json').read_bytes()
    if hashlib.sha256(original).hexdigest() != release['feed']['sha256'] or len(original) != release['feed']['size']:
        raise ValueError('Original feed differs from build')
    if not original.lstrip().startswith(b'{') and not sources and proof is None:
        return record
    feed = json.loads(original)
    if proof is not None and windows_uninstaller(proof) != windows_uninstaller(feed):
        raise ValueError('Windows uninstaller evidence differs from original native feed')
    if sources or proof is not None or 'fileDelta' in feed or mac_metadata is not None:
        index = make_index(release, sources, archives, proof)
        updated = feed if mac_metadata is None else {**feed, 'releaseMetadata': mac_metadata}
        validate_feed_extension(feed, {**updated, 'fileDelta': index}, release)
        raw = feed_bytes(updated, index)
        output.mkdir(parents=True, exist_ok=True)
        (output / 'feed.json').write_bytes(raw)
        release['feed'].update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
    return record


def overlay(current, verification, platform):
    original, = current.glob('*/release.json')
    record = json.loads(original.read_bytes())
    verified = json.loads((verification / (platform + '-target.json')).read_bytes())
    rid = record['release']['releaseId']
    if not ID.fullmatch(rid) or original.parent.name != rid:
        raise ValueError('Invalid release directory')
    source = verification / 'delta' / rid
    if (source / 'feed.json').is_file():
        raw = (source / 'feed.json').read_bytes()
        if len(raw) > MAX_FEED:
            raise ValueError('Updated delta feed exceeds metadata budget')
        updated_feed = json.loads(raw)
        index = updated_feed['fileDelta']
        original_raw = (original.parent / 'feed.json').read_bytes()
        if hashlib.sha256(original_raw).hexdigest() != record['release']['feed']['sha256']:
            raise ValueError('Original native build feed mismatch')
        validate_feed_extension(json.loads(original_raw), updated_feed, record['release'])
        record['release']['feed'].update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
        if record != verified:
            raise ValueError('Native evidence differs from this target build')
        for sid, item in index['sources'].items():
            if not ID.fullmatch(sid):
                raise ValueError('Invalid source release')
            src = source / 'deltas' / (sid + '.zip')
            if src.is_symlink() or src.stat().st_size != item['size'] or file_digest(src) != item['sha256']:
                raise ValueError('Delta archive differs from verified feed')
            dest = original.parent / 'deltas' / src.name
            dest.parent.mkdir(exist_ok=True)
            shutil.copyfile(src, dest)
        if metadata := updated_feed.get('releaseMetadata'):
            if (platform != 'macos' or metadata.get('formatProfile') != record['formatProfile']
                    or metadata.get('manifestSHA256') != record['manifestSHA256']):
                raise ValueError('Mac publication metadata does not match the current build')
            descriptor = metadata['macInventory']
            inventory = source / 'package-inventory.json.gz'
            if (inventory.is_symlink() or not inventory.is_file() or not 0 < inventory.stat().st_size <= 16 << 20
                    or inventory.stat().st_size != descriptor['size'] or file_digest(inventory) != descriptor['sha256']):
                raise ValueError('Mac package inventory does not match the publication feed')
            shutil.copyfile(inventory, original.parent / inventory.name)
        (original.parent / 'feed.json').write_bytes(raw)
        original.write_text(json.dumps(record, indent=2) + '\n', encoding='utf-8')
    elif record != verified:
        raise ValueError('Missing updated feed')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--current', required=True, type=Path)
    parser.add_argument('--verification', required=True, type=Path)
    parser.add_argument('--platform', required=True, choices=('macos', 'windows'))
    overlay(**vars(parser.parse_args()))
