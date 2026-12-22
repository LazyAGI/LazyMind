"""Preserve signed full-package and CDC metadata through native verification."""
import argparse
from functools import cache
import hashlib
import json
from pathlib import Path
import re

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


def windows_inventory(release, proof):
    if (not proof or proof['releaseId'] != release['releaseId'] or proof['packageSHA256'] != release['package']['sha256']
            or proof['installedManifestSHA256'] != release['installedManifest']['sha256']
            or not isinstance(proof.get('emptyDirectories'), list)):
        raise ValueError('Windows build proof differs from target release')
    return {'version': 1, 'targetReleaseId': release['releaseId'],
            'targetPackageSHA256': release['package']['sha256'], 'emptyDirectories': proof['emptyDirectories']}


def read_feed(raw):
    def unique_fields(pairs):
        if len({key.casefold() for key, _ in pairs}) != len(pairs):
            raise ValueError('Ambiguous feed fields')
        return dict(pairs)

    feed = json.loads(raw, object_pairs_hook=unique_fields)
    check_feed_keys(feed)
    return feed


def check_feed_keys(feed):
    # Go's JSON struct decoder also recognizes case variants such as "CDC".
    fields = ('cdc', 'windowsCDC', 'windowsPythonSHA256', 'macInstall', 'fileDelta',
              'windowsInventory', 'windowsUninstaller')
    reserved = {name.casefold() for name in fields}
    if not isinstance(feed, dict) or any(key not in fields and key.casefold() in reserved for key in feed):
        raise ValueError('Noncanonical delivery field')


def feed_bytes(feed):
    check_feed_keys(feed)
    if 'fileDelta' in feed:
        raise ValueError('Unsupported pair delta feed')
    raw = (json.dumps(feed, separators=(',', ':'), sort_keys=True) + '\n').encode()
    if len(raw) > MAX_FEED:
        raise ValueError('Update feed exceeds metadata budget')
    return raw


def cdc_index(feed, platform):
    """Return the original signed descriptor so repacking updates the right format."""
    check_feed_keys(feed)
    if 'windowsCDC' in feed:
        ext = feed['windowsCDC']
        if (platform != 'windows' or {'cdc', 'windowsPythonSHA256', 'macInstall'} & feed.keys()
                or not isinstance(ext, dict) or set(ext) not in ({'index'}, {'index', 'pythonSHA256'})):
            raise ValueError('Invalid Windows CDC extension')
        if 'pythonSHA256' in ext and (not isinstance(ext['pythonSHA256'], str) or not HASH.fullmatch(ext['pythonSHA256'])):
            raise ValueError('Invalid Windows CDC Python inventory')
        pin = ext['index']
    elif 'cdc' in feed:
        pin = feed['cdc']
    else:
        return None
    if (not isinstance(pin, dict) or set(pin) != {'version', 'size', 'sha256'}
            or type(pin['version']) is not int or pin['version'] != 1
            or type(pin['size']) is not int or not 0 < pin['size'] <= 32 << 20
            or not isinstance(pin['sha256'], str) or not HASH.fullmatch(pin['sha256'])):
        raise ValueError('Invalid CDC index')
    return pin


def validate_feed_extension(original, updated, release):
    if 'fileDelta' in original or 'fileDelta' in updated:
        raise ValueError('Unsupported pair delta feed')
    expected = original.copy()
    if release['platform'] == 'darwin' and 'releaseMetadata' not in expected and 'releaseMetadata' in updated:
        expected['releaseMetadata'] = updated['releaseMetadata']
    if expected != updated:
        raise ValueError('Native verification changed full-package feed metadata')


def finalize(current, verification, platform, *, windows_trial_metadata=False, mac_metadata=None):
    # Only the feed descriptor may change after verifying compatibility.
    record_file, = current.glob('*/release.json')
    record = json.loads(record_file.read_bytes())
    release = record['release']
    rid = release['releaseId']
    if not ID.fullmatch(rid) or record_file.parent.name != rid:
        raise ValueError('Invalid target directory')
    output = verification / 'delta' / rid
    if (output / 'deltas').exists():
        raise ValueError('Unsupported pair delta archives')
    proof = None
    if release['platform'] == 'windows':
        path = record_file.parent / 'delta-build.json'
        if path.is_file():
            proof = json.loads(path.read_bytes())
        elif windows_trial_metadata:
            raise ValueError('Missing Windows build proof')
    original = (record_file.parent / 'feed.json').read_bytes()
    if hashlib.sha256(original).hexdigest() != release['feed']['sha256'] or len(original) != release['feed']['size']:
        raise ValueError('Original feed differs from build')
    if not original.lstrip().startswith(b'{') and proof is None:
        return record
    feed = read_feed(original)
    if proof is not None and windows_uninstaller(proof) != windows_uninstaller(feed):
        raise ValueError('Windows uninstaller evidence differs from original native feed')
    if 'fileDelta' in feed:
        raise ValueError('Unsupported pair delta feed')
    index = cdc_index(feed, release['platform'])
    if release['platform'] == 'windows' and (proof is not None or index is not None):
        if feed.get('windowsInventory') != windows_inventory(release, proof):
            raise ValueError('Signed inventory differs from Windows build proof')
    if mac_metadata is not None:
        updated = {**feed, 'releaseMetadata': mac_metadata}
        validate_feed_extension(feed, updated, release)
        raw = feed_bytes(updated)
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
    if (source / 'deltas').exists():
        raise ValueError('Unsupported pair delta archives')
    if (source / 'feed.json').is_file():
        raw = (source / 'feed.json').read_bytes()
        if len(raw) > MAX_FEED:
            raise ValueError('Updated feed exceeds metadata budget')
        updated_feed = read_feed(raw)
        original_raw = (original.parent / 'feed.json').read_bytes()
        if hashlib.sha256(original_raw).hexdigest() != record['release']['feed']['sha256']:
            raise ValueError('Original native build feed mismatch')
        validate_feed_extension(read_feed(original_raw), updated_feed, record['release'])
        record['release']['feed'].update(size=len(raw), sha256=hashlib.sha256(raw).hexdigest())
        if record != verified:
            raise ValueError('Native evidence differs from this target build')
        if metadata := updated_feed.get('releaseMetadata'):
            if (platform != 'macos' or metadata.get('formatProfile') != record['formatProfile']
                    or metadata.get('manifestSHA256') != record['manifestSHA256']):
                raise ValueError('Mac publication metadata does not match the current build')
            if set(metadata) != {'formatProfile', 'manifestSHA256'}:
                raise ValueError('Unexpected Mac publication metadata')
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
