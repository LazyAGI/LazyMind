"""Prepare upgrade evidence from the verified publication plan."""

import argparse
import base64
from contextlib import nullcontext
from functools import cache
import gzip
import hashlib
import json
import re
import runpy
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace
from urllib.error import HTTPError
from urllib.request import build_opener
import zipfile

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


def published_source_classes(edges, profile, target_components):
    # The updater supports RAG and Cluster. With both present, the signed
    # same-format edges already describe which RAG class older clients use.
    if not {'rag', 'cluster'} <= set(target_components):
        return {}
    classes = {}
    for edge in edges:
        if profile not in edge['sourceDataProfiles']:
            continue
        for source_class in edge.get('componentTransitions', {}).get('rag', {}).get('sourceClasses', []):
            sid = edge['sourceReleaseId']
            if classes.setdefault(sid, source_class) != source_class:
                classes[sid] = None
    return {sid: {'id': 'rag', **value} for sid, value in classes.items() if value is not None}


def write_source_record(tools, output, platform, config, release, profile, component, manifest_sha256=''):
    identity = {key: release[key] for key in ('releaseId', 'version', 'platform', 'arch', 'signingIdentity', 'updaterProtocol')}
    record = output / 'records' / platform / release['releaseId'] / 'release.json'
    record.parent.mkdir(parents=True)
    tools['write_json'](record, {'config': {**config, **identity}, 'release': release, 'formatProfile': profile,
                                 'manifestSHA256': manifest_sha256, 'componentDescriptor': component})


def verify_core_published_pair(tools, output, platform, target_dir, old, scratch, unsigned_test,
                               target_components_dir, core_proof_cache):
    sid = old['releaseId']
    published = scratch / 'source.json'
    tools['write_json'](published, old)
    record = output / 'records' / platform / sid / 'release.json'
    evidence = output / 'evidence' / platform / (sid + '.json')
    record.parent.mkdir(parents=True, exist_ok=True)
    evidence.parent.mkdir(parents=True, exist_ok=True)
    tools['generate_evidence'](SimpleNamespace(
        source=None, target=target_dir, output=evidence, published_source=published, source_record_output=record,
        source_components_dir=None, target_components_dir=target_components_dir, unsigned_test=unsigned_test,
        core_forward=True, core_proof_cache=core_proof_cache,
    ))
    source, report = tools['load_json'](record), tools['load_json'](evidence)
    if source['release'] != old or report.get('passed') is not True or not report.get('coreMigration'):
        raise ValueError(f'{sid} did not pass native compatibility verification')
    return source, report


def windows_metadata_pairs(tools, plan, output, target_dir, target, target_components, resources, temp, core_forward,
                           defer_format_change):
    delta = tools['load_script']('desktop-update-delta.py')
    config, release = target['config'], target['release']
    target_files = {item['path']: item['sha256'] for item in tools['windows_manifest_inventory'](resources, release)}
    recipe = 'resources/runtime/config/update-format-v2.json'
    runtime = 'resources/runtime/python-runtime.zip'
    if tools['format_profile'](resources / 'runtime') != target['formatProfile'] or not target_files.get(recipe):
        raise ValueError('Windows build data format differs from the sealed application')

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
    profile = target['formatProfile']
    older_classes = published_source_classes(edges, profile, target_components)
    direct_trial = defer_format_change and config['policyURL'] == tools['load_script'](
        'publish-desktop-update.py').WINDOWS_TRIAL_BRANCH_POLICY_URL
    groups = {}
    for pair in pairs:
        old = pair['sourceRelease']
        sid = old['releaseId']
        if sid not in recent and (component := older_classes.get(sid)) is not None:
            write_source_record(tools, output, 'windows', config, old, profile, component)
            continue
        scratch = temp / sid
        scratch.mkdir()
        _, catalog = tools['download_source'](old, target, scratch, include_feed=sid in recent,
                                             include_package=False)
        files = {item['path']: item['sha256'] for item in tools['windows_manifest_inventory'](scratch, old)}
        old_components, component = tools['release_catalog'](catalog, old)
        known_profile = any(
            (edge['sourceReleaseId'] == sid and profile in edge['sourceDataProfiles'])
            or (edge['targetReleaseId'] == sid and profile == edge['targetDataProfile'])
            for edge in edges
        )
        matching_format = files.get(recipe) == target_files[recipe] or known_profile
        if defer_format_change and not matching_format and (pair['baseline'] or direct_trial):
            print(f'Windows update publication deferred: {sid} has a different data format.', flush=True)
            return None
        if not set(old_components) <= set(target_components) or (not matching_format and not core_forward):
            if pair['baseline'] or core_forward:
                raise ValueError('Cannot verify Windows source against the new data format and components')
            continue
        if matching_format:
            write_source_record(tools, output, 'windows', config, old, profile, component,
                                files['resources/runtime/manifest.json'])
        else:
            migrations = tuple(sorted((path, sha) for path, sha in files.items() if path.startswith(
                'resources/runtime/app/backend/core/migrations/') and path.endswith('.sql')))
            if not files.get(recipe) or not files.get(runtime) or not migrations:
                raise ValueError('Windows source lacks signed Core or Python inputs')
            key = (files[recipe], migrations, files[runtime], json.dumps(old_components, sort_keys=True))
            groups.setdefault(key, []).append((old, scratch, component, files['resources/runtime/manifest.json']))
        if sid in recent and files.get(runtime) == target_files[runtime]:
            archives = output / 'delta' / release['releaseId'] / 'deltas'
            tools['build_windows_pair_delta'](archives, scratch, old, release, resources, target_dir)
            archive = archives / (sid + '.zip')
            if archive.is_file() and archive.stat().st_size >= release['package']['size']:
                archive.unlink()
    return groups


def prepare_windows_trial_pairs(plan, current, output, app, *, core_forward=False, target_components_dir=None,
                                defer_format_change=False):
    tools = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
    delta = tools['load_script']('desktop-update-delta.py')
    target_dir, = (record.parent for record in current.glob('*/release.json'))
    target, package, _, target_components = tools['release_inputs'](target_dir, False)
    config, release = target['config'], target['release']
    if config['mode'] != 'windows-policy':
        raise ValueError('Windows publication requires a sealed policy installer')

    with tempfile.TemporaryDirectory(prefix='lm-windows-publication-') as temp:
        temp = Path(temp).resolve()
        installed = (nullcontext(app.resolve(strict=True) / 'resources') if app is not None
                     else tools['materialized_app'](package, release, temp / 'target-app', False,
                                                     mode=config['mode'], windows_metadata=True))
        with installed as resources:
            groups = windows_metadata_pairs(tools, plan, output, target_dir, target, target_components, resources, temp,
                                            core_forward, defer_format_change)
        if groups is None:
            return

        core_proof_cache = {}
        for group in groups.values():
            representative, scratch, _, _ = max(group, key=lambda item: delta.semver(item[0]['version']))
            source, report = verify_core_published_pair(tools, output, 'windows', target_dir, representative, scratch,
                                                        False, target_components_dir, core_proof_cache)
            for old, _, component, manifest in group:
                sid = old['releaseId']
                if old == representative:
                    continue
                write_source_record(tools, output, 'windows', config, old, source['formatProfile'], component, manifest)
                proof = {**report['coreMigration'], 'sourcePackageSHA256': old['package']['sha256'],
                         'proofSourcePackageSHA256': representative['package']['sha256']}
                tools['write_json'](output / 'evidence' / 'windows' / (sid + '.json'),
                                    {**report, 'sourceReleaseId': sid, 'coreMigration': proof})

    shutil.copyfile(plan / 'expected-policy-sha256', output / 'windows-policy-sha256')
    target_record = tools['load_script']('desktop_delta_feed.py').finalize(current, output, 'windows', windows_trial_metadata=True)
    tools['write_json'](output / 'windows-target.json', target_record)


def prepare_macos_metadata(plan, current, output, unsigned_test, *, core_forward=False, target_components_dir=None):
    tools = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
    delta = tools['load_script']('desktop-update-delta.py')
    publisher = tools['load_script']('publish-desktop-update.py')
    target_dir, = (path.parent for path in current.glob('*/release.json'))
    target, package, _, target_components = tools['release_inputs'](target_dir, unsigned_test)
    config, release = target['config'], target['release']
    pairs = tools['load_json'](plan / 'pairs.json')
    previous = {}
    if pairs:
        envelope = tools['load_json'](plan / 'previous-envelope.json')
        previous = json.loads(base64.b64decode(envelope['payload'], validate=True))
    edges = previous.get('edges') or []
    profile = target['formatProfile']
    older_classes = published_source_classes(edges, profile, target_components)
    recent = delta.recent_delta_source_ids(
        old for old in previous.get('releases', [])
        if old['platform'] == release['platform'] and old['arch'] == release['arch']
        and delta.semver(old['version']) < delta.semver(release['version'])
    )
    out = output / 'delta' / release['releaseId']
    out.mkdir(parents=True)
    origins = {origin.rstrip('/') for origin in config['allowedOrigins']}
    opener = build_opener(publisher.PinnedRedirects(origins))
    with zipfile.ZipFile(package) as archive, tempfile.TemporaryDirectory() as temp:
        after, after_meta, root_mode, members = delta.mac_tree(archive, release)
        runtime = Path(temp) / 'target' / 'runtime'
        recipe = runtime / 'config' / 'update-format-v2.json'
        recipe.parent.mkdir(parents=True)
        member = members['LazyMind.app/Contents/Resources/runtime/config/' + recipe.name]
        if member.file_size > tools['MAX_METADATA']:
            raise ValueError('Mac package data format recipe exceeds size limit')
        recipe.write_bytes(archive.read(member))
        if tools['format_profile'](runtime) != profile:
            raise ValueError('Mac package data format differs from the build record')

        def open_file(name):
            return archive.open(members['LazyMind.app/' + name])

        def open_metadata(name):
            return archive.open(members[name])

        @cache
        def install_recipe():
            return delta.mac_install_recipe(after, open_file, after_meta, open_metadata, root_mode)

        raw_inventory = json.dumps({'files': after, 'appleDouble': after_meta},
                                   separators=(',', ':'), sort_keys=True).encode()
        if len(raw_inventory) > 64 << 20:
            raise ValueError('Mac package inventory exceeds size limit')
        inventory = gzip.compress(raw_inventory, mtime=0)
        if len(inventory) > 16 << 20:
            raise ValueError('Mac package inventory exceeds size limit')
        (out / 'package-inventory.json.gz').write_bytes(inventory)
        metadata = {'formatProfile': profile, 'manifestSHA256': target['manifestSHA256'],
                    'macInventory': {'size': len(inventory), 'sha256': hashlib.sha256(inventory).hexdigest()}}
        for pair in pairs:
            old = pair['sourceRelease']
            sid = old['releaseId']
            if sid not in recent and (component := older_classes.get(sid)) is not None:
                write_source_record(tools, output, 'macos', config, old, profile, component)
                continue
            scratch = Path(temp) / sid
            scratch.mkdir()
            _, catalog = tools['download_source'](old, target, scratch, include_feed=True, include_package=False)
            old_components, component = tools['release_catalog'](catalog, old)
            feed = scratch / 'feed.json'
            raw = feed.read_bytes() if feed.exists() else b''
            prior = json.loads(raw).get('releaseMetadata') if raw.lstrip().startswith(b'{') else None
            compatible = (prior.get('formatProfile') == profile if prior is not None else any(
                (edge['sourceReleaseId'] == sid and profile in edge['sourceDataProfiles'])
                or (edge['targetReleaseId'] == sid and profile == edge['targetDataProfile'])
                for edge in edges
            ))
            if not set(old_components) <= set(target_components):
                if pair['baseline']:
                    raise ValueError('The latest macOS release has no trusted evidence for the new data format and components')
                continue
            if compatible:
                write_source_record(tools, output, 'macos', config, old, profile, component,
                                    (prior or {}).get('manifestSHA256', ''))
            elif pair['baseline'] and core_forward:
                verify_core_published_pair(tools, output, 'macos', target_dir, old, scratch, unsigned_test,
                                           target_components_dir, {})
            elif pair['baseline']:
                raise ValueError('The latest macOS release has no trusted evidence for the new data format and components')
            else:
                continue  # Older Mac releases keep their signed compatibility routes.
            if sid not in recent or not prior or 'macInventory' not in prior:
                continue
            descriptor = prior['macInventory']
            if (type(descriptor.get('size')) is not int or not 0 < descriptor['size'] <= 16 << 20
                    or not re.fullmatch(r'[0-9a-f]{64}', descriptor.get('sha256', ''))):
                raise ValueError('Invalid historical macOS inventory descriptor')
            url = old['feed']['url'].rsplit('/', 1)[0] + '/package-inventory.json.gz'
            path = scratch / 'package-inventory.json.gz'
            try:
                tools['download_source_artifact'](publisher, opener, path, {**descriptor, 'url': url})
            except HTTPError as error:
                if error.code != 404:
                    raise
                continue  # Compatibility still permits a full update.
            with gzip.open(path, 'rb') as stream:
                data = stream.read((64 << 20) + 1)
            if len(data) > 64 << 20:
                raise ValueError('Historical Mac package inventory exceeds size limit')
            before = json.loads(data)
            delta.check_tree(before['files'], False)
            deltas = out / 'deltas'
            deltas.mkdir(exist_ok=True)
            destination = deltas / (sid + '.zip')
            delta.write_delta(destination, old, release, before['files'], after, open_file,
                              before['appleDouble'], after_meta, open_metadata, root_mode, install_recipe=install_recipe)
            if destination.stat().st_size >= release['package']['size']:
                destination.unlink()
    shutil.copyfile(plan / 'expected-policy-sha256', output / 'macos-policy-sha256')
    target_record = tools['load_script']('desktop_delta_feed.py').finalize(current, output, 'macos', mac_metadata=metadata)
    tools['write_json'](output / 'macos-target.json', target_record)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ['plan', 'current', 'output']:
        parser.add_argument('--' + name, required=True, type=Path)
    parser.add_argument('--platform', required=True, choices=['macos', 'windows'])
    parser.add_argument('--target-components-dir', type=Path)
    parser.add_argument('--unsigned-test', action='store_true')
    parser.add_argument('--windows-trial-app', type=Path)
    parser.add_argument('--windows-metadata', action='store_true')
    parser.add_argument('--macos-metadata', action='store_true')
    parser.add_argument('--core-forward', action='store_true')
    parser.add_argument('--defer-windows-format-change', action='store_true')
    arguments = vars(parser.parse_args())
    app = arguments.pop('windows_trial_app')
    windows_metadata = arguments.pop('windows_metadata')
    mac_metadata = arguments.pop('macos_metadata')
    core_forward = arguments.pop('core_forward')
    defer_format_change = arguments.pop('defer_windows_format_change')
    if defer_format_change and (arguments['platform'] != 'windows' or app is None or core_forward or mac_metadata):
        parser.error('Deferring a format change requires Windows build metadata')
    options = {'core_forward': core_forward, 'target_components_dir': arguments['target_components_dir']}
    if mac_metadata and not windows_metadata and app is None and arguments['platform'] == 'macos':
        prepare_macos_metadata(arguments['plan'], arguments['current'], arguments['output'], arguments['unsigned_test'], **options)
    elif app is None and not mac_metadata and not windows_metadata and not core_forward:
        verify_pairs(**arguments)
    elif not mac_metadata and (app is not None or windows_metadata) and arguments['platform'] == 'windows' and not arguments['unsigned_test']:
        prepare_windows_trial_pairs(arguments['plan'], arguments['current'], arguments['output'], app,
                                    defer_format_change=defer_format_change, **options)
    else:
        parser.error('Expected macOS package metadata or a sealed Windows build')
