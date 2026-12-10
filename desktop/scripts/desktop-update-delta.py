"""Build file deltas from explicitly selected, locally staged native releases."""
import base64
import hashlib
import json
import os
from pathlib import Path
import posixpath
import re
import stat
import sys
import unicodedata
import zipfile
import zlib


def require(condition, message):
    if not condition:
        raise ValueError(message)


def stream_hash(source, destination=None):
    digest = hashlib.sha256()
    while block := source.read(1024 * 1024):
        digest.update(block)
        if destination is not None:
            destination.write(block)
    return digest.hexdigest()


def file_hash(path):
    require(stat.S_ISREG(path.lstat().st_mode), 'Expected a regular release file')
    with path.open('rb') as file:
        return stream_hash(file)


def semver(version):
    number = r'(0|[1-9][0-9]*)'
    suffix = r'[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*'
    match = re.fullmatch(rf'{number}\.{number}\.{number}(?:-({suffix}))?(?:\+{suffix})?', version)
    require(match, 'Invalid release version')
    major, minor, patch, pre = match.groups()
    identifiers = []
    for part in pre.split('.') if pre else ():
        if part.isdigit():
            require(str(int(part)) == part, 'Invalid numeric prerelease version')
            identifiers.append((0, int(part)))
        else:
            identifiers.append((1, part))
    return int(major), int(minor), int(patch), pre is None, identifiers


def recent_delta_source_ids(releases):
    newest = sorted(releases, key=lambda release: semver(release['version']), reverse=True)[:5]
    return {release['releaseId'] for release in newest}


def check_tree(tree, windows):
    folded = set()
    for name in tree:
        parts = name.split('/')
        require(all(part not in ('', '.', '..') and not any(c in part for c in '\\:\x00')
                    for part in parts), 'Invalid file path in package')
        if windows:
            require(all(not part.endswith((' ', '.')) and not re.search(r'[<>"|?*\x00-\x1f]', part)
                        and not re.fullmatch(r'(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?', part, re.I)
                        for part in parts), 'Invalid Windows package path')
        key = unicodedata.normalize('NFD', name).casefold()
        require(key not in folded, 'Conflicting package paths')
        folded.add(key)
        parent = posixpath.dirname(name)
        require(not parent or tree.get(parent, {}).get('type') == 'directory', 'Invalid package parent')


def disk_tree(root, windows):
    tree = {}
    def visit(directory):
        for child in directory.iterdir():
            name = child.relative_to(root).as_posix()
            info = child.lstat()
            if windows:
                require(not getattr(info, 'st_file_attributes', 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT,
                        'Windows package contains a reparse point')
            if stat.S_ISLNK(info.st_mode):
                require(not windows and not os.path.isabs(os.readlink(child))
                        and child.resolve().is_relative_to(root), 'Invalid package symlink')
                entry = {'type': 'link', 'target': os.readlink(child)}
            elif stat.S_ISDIR(info.st_mode):
                entry = {'type': 'directory'}
                visit(child)
            else:
                require(stat.S_ISREG(info.st_mode) and (not windows or info.st_nlink == 1),
                        'Invalid package file type or link')
                entry = {'type': 'file', 'sha256': file_hash(child)}
            if not windows and entry['type'] != 'link':
                entry['mode'] = stat.S_IMODE(info.st_mode)
            tree[name] = entry
    visit(root)
    check_tree(tree, windows)
    return tree


def mac_tree(archive, release):
    tree, metadata, members = {}, {}, {}
    prefix = 'LazyMind.app/'
    total = 0
    root_mode = None
    # Protocol 1 did not publish unpackedBytes. Bound total streamed bytes for
    # those trusted historical inputs as well (16 GiB per desktop bundle).
    budget = release['package'].get('unpackedBytes', 16 << 30) + (64 << 20)
    for member in archive.infolist():
        name = member.orig_filename.rstrip('/')
        if not member.flag_bits & 0x800:
            # ditto writes UTF-8 name bytes even when the Info-ZIP UTF-8 flag
            # is clear. zipfile's lookup key then contains CP437 characters.
            try:
                name = name.encode('cp437').decode('utf-8')
            except UnicodeDecodeError:
                pass
        require(name not in members and member.orig_filename == member.filename, 'Duplicate or invalid archive path')
        members[name] = member
        total += member.file_size
        require(total <= budget, 'Archive exceeds package size budget')
        require(all(part not in ('', '.', '..') and not any(c in part for c in '\\:\x00')
                    for part in name.split('/')), 'Invalid archive path')
        # ditto can store AppleDouble records next to the sealed files or
        # under __MACOSX. Preserve the records separately from install paths.
        in_metadata = name == '__MACOSX' or name.startswith('__MACOSX/')
        if in_metadata and member.is_dir():
            continue
        if not member.is_dir() and posixpath.basename(name).startswith('._'):
            with archive.open(member) as file:
                apple_double = file.read(4) == bytes.fromhex('00051607')
            if apple_double:
                with archive.open(member) as file:
                    metadata[name] = stream_hash(file)
                continue
        require(not in_metadata, 'Unknown archive metadata')
        if name == 'LazyMind.app' and member.is_dir():
            root_mode = stat.S_IMODE(member.external_attr >> 16)
            continue
        require(name.startswith(prefix), 'File outside application bundle')
        relative = name[len(prefix):]
        mode = member.external_attr >> 16
        if stat.S_ISLNK(mode):
            require(0 < member.file_size <= 4096, 'Invalid bundle link')
            target = archive.read(member).decode('utf-8')
            resolved = posixpath.normpath(posixpath.join(posixpath.dirname(name), target))
            require(not target.startswith('/') and resolved.startswith(prefix)
                    and not any(c in target for c in '\\:\x00'), 'Link leaves application bundle')
            tree[relative] = {'type': 'link', 'target': target}
        elif member.is_dir():
            tree[relative] = {'type': 'directory', 'mode': stat.S_IMODE(mode)}
        else:
            require(stat.S_IFMT(mode) in (0, stat.S_IFREG), 'Unexpected bundle file type')
            with archive.open(member) as file:
                tree[relative] = {'type': 'file', 'mode': stat.S_IMODE(mode), 'sha256': stream_hash(file)}
    check_tree(tree, False)
    owners = set()
    for name in metadata:
        plain = name.removeprefix('__MACOSX/')
        parent, sidecar = posixpath.split(plain)
        require(sidecar[2:] not in ('', '.', '..'), 'Invalid AppleDouble owner')
        owner = posixpath.join(parent, sidecar[2:])
        require(owner not in owners, 'Duplicate AppleDouble owner')
        owners.add(owner)
        require(owner == 'LazyMind.app' or owner.startswith(prefix) and owner[len(prefix):] in tree,
                'Archive metadata has no owner in application bundle')
    require(root_mode is not None, 'Archive missing application root permissions')
    return tree, metadata, root_mode, members


def windows_tree(files, release, empty_dirs):
    tree = {}
    def add_parents(name):
        parent = posixpath.dirname(name)
        while parent:
            if parent in tree:
                require(tree[parent]['type'] == 'directory', 'Conflicting Windows manifest parent')
                break
            tree[parent] = {'type': 'directory'}
            parent = posixpath.dirname(parent)
    for item in [*files, {'path': 'resources/installed-manifest.json', 'sha256': release['installedManifest']['sha256']}]:
        name = item['path']
        require(name not in tree, 'Conflicting Windows manifest entry')
        tree[name] = {'type': 'file', 'sha256': item['sha256']}
        add_parents(name)
    for name in empty_dirs:
        require(name not in tree, 'Conflicting Windows empty directory in packaging proof')
        tree[name] = {'type': 'directory'}
        add_parents(name)
    check_tree(tree, True)
    return tree


def check_proof(proof, release):
    require(proof['releaseId'] == release['releaseId']
            and proof['packageSHA256'] == release['package']['sha256']
            and proof['installedManifestSHA256'] == release['installedManifest']['sha256'],
            'Windows packaging proof does not match package and installed manifest')


def zip_entry(name):
    entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
    entry.create_system = 3
    entry.external_attr = 0o100644 << 16
    entry.compress_type = zipfile.ZIP_DEFLATED
    return entry


def mac_install_recipe(tree, open_file, metadata, open_metadata, root_mode):
    """Pin a local-only, stored ZIP of the verified target. Only ZIP structure,
    links and AppleDouble data travel in the layout; file bodies come from the
    existing installation or from the normal changed-file ZIP members."""
    class Sink:
        def __init__(self):
            self.layout = bytearray()
            self.hash = hashlib.sha256()
            self.size = 0
            self.capture = True

        def write(self, data):
            self.hash.update(data)
            self.size += len(data)
            if self.capture:
                self.layout.extend(data)
                if len(self.layout) > 64 << 20:
                    raise OverflowError('Mac install layout exceeds its budget')
            return len(data)

        def tell(self):
            return self.size

        def flush(self):
            pass

    sink, files = Sink(), []
    def info(name, mode):
        entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
        entry.create_system = 3
        entry.external_attr = mode << 16
        return entry

    try:
        with zipfile.ZipFile(sink, 'w') as archive:
            archive.writestr(info('LazyMind.app/', stat.S_IFDIR | root_mode), b'')
            for path, item in sorted(tree.items()):
                name = 'LazyMind.app/' + path
                if item['type'] == 'directory':
                    archive.writestr(info(name + '/', stat.S_IFDIR | item['mode']), b'')
                elif item['type'] == 'link':
                    archive.writestr(info(name, stat.S_IFLNK | 0o777), item['target'].encode())
                else:
                    with archive.open(info(name, stat.S_IFREG | item['mode']), 'w', force_zip64=True) as dst, open_file(path) as src:
                        start = sink.size
                        sink.capture = False
                        try:
                            require(stream_hash(src, dst) == item['sha256'], 'Target changed while sealing Mac install layout')
                        finally:
                            sink.capture = True
                        files.append({'path': path, 'at': len(sink.layout), 'size': sink.size - start})
            for name, digest in sorted(metadata.items()):
                with open_metadata(name) as src, archive.open(info(name, stat.S_IFREG | 0o644), 'w', force_zip64=True) as dst:
                    require(stream_hash(src, dst) == digest, 'Target AppleDouble record changed')
    except OverflowError:
        return None
    return {'sha256': sink.hash.hexdigest(), 'size': sink.size, 'files': files,
            'layout': base64.b64encode(zlib.compress(sink.layout)).decode('ascii')}


def write_delta(filename, source, target, before, after, open_file, before_meta, after_meta, open_metadata, root_mode,
                *, install_recipe=None):
    entries = [dict(path=name, **after[name]) for name in sorted(after) if before.get(name) != after[name]]
    delta = {'schemaVersion': 1, 'platform': target['platform'], 'arch': target['arch'],
             'sourceReleaseId': source['releaseId'], 'targetReleaseId': target['releaseId'],
             'sourcePackageSHA256': source['package']['sha256'], 'targetPackageSHA256': target['package']['sha256'],
             'entries': entries, 'remove': sorted(before.keys() - after.keys())}
    if root_mode is not None:
        delta['rootMode'] = root_mode
    changed_meta = {name: after_meta[name] for name in sorted(after_meta) if before_meta.get(name) != after_meta[name]}
    if changed_meta or before_meta.keys() - after_meta.keys():
        delta['appleDouble'] = {'files': changed_meta, 'remove': sorted(before_meta.keys() - after_meta.keys())}
    if target['platform'] == 'darwin' and target['updaterProtocol'] == 2:
        recipe = install_recipe() if install_recipe is not None else mac_install_recipe(after, open_file, after_meta, open_metadata, root_mode)
        if recipe:
            delta['macInstall'] = recipe
            if len(json.dumps(delta, separators=(',', ':')).encode()) > 32 << 20:
                del delta['macInstall']
    with zipfile.ZipFile(filename, 'x') as result:
        result.writestr(zip_entry('delta.json'), json.dumps(delta, separators=(',', ':'), sort_keys=True).encode())
        for entry in entries:
            name = entry['path']
            if entry['type'] == 'file' and before.get(name, {}).get('sha256') != entry['sha256']:
                with open_file(name) as src, result.open(zip_entry('files/' + name), 'w', force_zip64=True) as dst:
                    require(stream_hash(src, dst) == entry['sha256'], 'Package file changed while staging delta')
        for name, digest in changed_meta.items():
            with open_metadata(name) as src, result.open(zip_entry('metadata/' + name), 'w', force_zip64=True) as dst:
                require(stream_hash(src, dst) == digest, 'Archive metadata changed during staging')


def build(request, target_zip):
    directory, app = Path(request['directory']), Path(request['app']).resolve(strict=True)
    target = request['release']
    windows = target['platform'] == 'windows'
    after_meta = {}
    root_mode = open_metadata = None
    after = disk_tree(app, windows)
    if windows:
        from desktop_delta_feed import windows_uninstaller
        require(request.get('packagingProof'), 'Windows delta build needs a packaging proof')
        proof = json.loads(Path(request['packagingProof']).read_text(encoding='utf-8-sig'))
        check_proof(proof, target)
        # Nonempty directories follow from signed paths. Only empty leaves
        # require separate evidence from the NSIS packaging step.
        empty_dirs = proof.get('emptyDirectories', [])
        require(after == windows_tree(request['files'], target, empty_dirs), 'Package tree differs from signed manifest or sealed directories')
        (directory / 'delta-build.json').write_text(json.dumps({
            'releaseId': target['releaseId'], 'packageSHA256': target['package']['sha256'],
            'installedManifestSHA256': target['installedManifest']['sha256'], 'emptyDirectories': empty_dirs,
            **windows_uninstaller(proof),
            **({'windowsFileDelta': 1} if type(proof.get('windowsFileDelta')) is int and proof['windowsFileDelta'] == 1 else {}),
        }), encoding='utf-8')
        def open_file(name):
            return (app / name).open('rb')
    else:
        packed, after_meta, root_mode, members = mac_tree(target_zip, target)
        require(after == packed and root_mode == stat.S_IMODE(app.stat().st_mode), 'Archive differs from the target application bundle')
        def open_file(name):
            return target_zip.open(members['LazyMind.app/' + name])
        def open_metadata(name):
            return target_zip.open(members[name])

    output = directory / 'deltas'
    recent = recent_delta_source_ids(item['release'] for item in request['sources'])
    built = {}
    for item in request['sources']:
        root, source = Path(item['directory']), item['release']
        sid = source['releaseId']
        require(re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}', sid) and sid != target['releaseId']
                and semver(source['version']) < semver(target['version']), 'Invalid delta source release or version')
        package = root / ('package.exe' if windows else 'package.zip')
        require(package.stat().st_size == source['package']['size'] and file_hash(package) == source['package']['sha256'],
                'Source package digest mismatch')
        before_meta = {}
        if windows:
            proof = json.loads((root / 'delta-build.json').read_text(encoding='utf-8'))
            check_proof(proof, source)
            before = windows_tree(item['files'], source, proof['emptyDirectories'])
        else:
            with zipfile.ZipFile(package) as archive:
                before, before_meta, _, _ = mac_tree(archive, source)
                native = json.loads(archive.read('LazyMind.app/Contents/Resources/app-update.yml'))['lazymind']
                require(all(native[key] == source[key] for key in ('releaseId', 'version', 'arch', 'platform', 'signingIdentity')),
                        'Source archive release identity mismatch')
                require(native['mode'] == item['mode'] and native['protocol'] == source['updaterProtocol'],
                        'Source archive update protocol mismatch')
        if sid not in recent:
            continue
        output.mkdir(exist_ok=True)
        write_delta(output / (sid + '.zip'), source, target, before, after, open_file, before_meta, after_meta, open_metadata, root_mode)
        built[sid] = source['package']['sha256']
    return built


if __name__ == '__main__':
    request = json.load(sys.stdin.buffer)
    if request['release']['platform'] == 'darwin':
        with zipfile.ZipFile(Path(request['directory']) / 'package.zip') as target_zip:
            sources = build(request, target_zip)
    else:
        sources = build(request, None)

    if request['release'].get('updaterProtocol') == 2:
        from desktop_delta_feed import make_index, feed_bytes, windows_uninstaller
        directory = Path(request['directory'])
        release = request['release']
        proof = json.loads((directory / 'delta-build.json').read_bytes()) if release['platform'] == 'windows' else None
        feed_path = directory / 'feed.json'
        index = make_index(release, sources, directory / 'deltas', proof)
        feed = json.loads(feed_path.read_bytes())
        if proof is not None:
            feed.update(windows_uninstaller(proof))
        feed_path.write_bytes(feed_bytes(feed, index))
