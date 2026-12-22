#!/usr/bin/env python3
"""Publish verified Python components and their tag catalogs to MS or HF."""
import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import tempfile

spec = importlib.util.spec_from_file_location('verify_components', Path(__file__).with_name('verify-python-components.py'))
verify = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify)


def check_windows_catalog(directory, repo):
    """Recheck the public tag pointers after the MS job has verified the ZIPs."""
    catalog = json.loads((directory / 'python-components.json').read_bytes())
    entries = catalog['components']
    verify.require(type(catalog.get('schemaVersion')) is int and catalog['schemaVersion'] == 1
                   and catalog.get('platform') == 'windows' and catalog.get('arch') == 'amd64',
                   'Expected a Windows x64 catalog')
    verify.require('rag' in entries and entries.keys() <= {'rag', 'cluster'}, 'Invalid component list')
    verify.require(re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*', repo),
                   'Invalid ModelScope repository')
    for name, entry in entries.items():
        tag = entry['tag']
        base = f'https://modelscope.cn/datasets/{repo}/resolve/master/RAG/tags/{tag}/'
        verify.require(entry['id'] == name and entry['platform'] == 'windows' and entry['arch'] == 'amd64'
                       and re.fullmatch(r'[a-f0-9]{64}', tag) and entry['url'] == base + entry['filename']
                       and entry['catalogUrl'] == base + 'python-components.json', 'Wrong component destination')
        # The ordinary client resolver can repair missing tag metadata. Publication
        # must see the original entry, including its tag and exact download URL.
        with verify.build_opener(verify.HTTPSRedirects()).open(entry['catalogUrl'], timeout=30) as response:
            verify.require(getattr(response, 'status', 200) == 200, 'Expected a complete HTTP 200 catalog')
            data = response.read(1024 * 1024 + 1)
            verify.require(not getattr(response, 'length', 0), 'Incomplete catalog response')
        verify.require(len(data) <= 1024 * 1024, 'Catalog exceeds 1 MiB')
        online = json.loads(data)
        # The Go client decodes the whole catalog into typed structs. Python
        # equality alone would equate true with 1 and integer sizes with floats.
        verify.require(type(online.get('schemaVersion')) is int and all(
            type(item.get(key)) is int and 0 < item[key] < 1 << 63
            for item in online['components'].values() for key in ('sizeBytes', 'unpackedBytes')),
            'Invalid Windows component catalog integers')
        verify.require(all(online.get(key) == catalog[key] for key in ('schemaVersion', 'platform', 'arch'))
                       and online['components'][name] == entry, 'Published Windows catalog changed')


def publish(directory, repo, python=None, api=None, host='ms', signing_mode='developer-id', verified_macos_catalog_sha256=None):
    verify.require(host in ('ms', 'hf'), 'Invalid publication host')
    verify.require(signing_mode in ('developer-id', 'adhoc'), 'Invalid component signing mode')
    catalog_path = directory / 'python-components.json'
    raw = catalog_path.read_bytes()
    if verified_macos_catalog_sha256 is not None:
        verify.require(hashlib.sha256(raw).hexdigest() == verified_macos_catalog_sha256,
                       'Publication catalog differs from the catalog verified on macOS')
    catalog = json.loads(raw)
    entries = catalog['components']
    verify.require('rag' in entries and entries.keys() <= {'rag', 'cluster'}, 'Invalid component list')
    with tempfile.TemporaryDirectory(prefix='python-component-publish-') as temporary:
        temp = Path(temporary)
        archives = {}
        for component_id in sorted(entries, key=lambda name: name != 'rag'):
            entry = entries[component_id]
            tag = entry.get('tag', '')
            verify.require(entry.get('id') == component_id and re.fullmatch(r'[a-f0-9]{64}', tag),
                           'Invalid component ID or tag')
            verify.require(Path(entry['filename']).name == entry['filename'], 'Invalid ZIP filename')
            tag_path = f'RAG/tags/{tag}'
            base = (f'https://modelscope.cn/datasets/{repo}/resolve/master/{tag_path}/' if host == 'ms'
                    else f'https://huggingface.co/datasets/{repo}/resolve/main/{tag_path}/')
            verify.require(host == 'hf' or (entry['url'] == base + entry['filename'] and
                           entry['catalogUrl'] == base + 'python-components.json'),
                           'Catalog URLs do not match the ModelScope upload destination')
            archive = directory / entry['filename']
            verify.check_archive(archive, entry)
            if verified_macos_catalog_sha256 is None:
                overlay = verify.extract_bundle(archive, temp / component_id, entry)
                if entry['platform'] == 'darwin':
                    verify.require(python is not None, 'Mac publication requires the signed bundled Python')
                    verify.verify_component_signature(overlay, python, entry, signing_mode)
            else:
                verify.require(entry['platform'] == 'darwin', 'Expected a verified macOS catalog')
                (temp / component_id).mkdir()
            if host == 'hf':
                entry.update(url=base + entry['filename'], catalogUrl=base + 'python-components.json')
                entry.pop('fallbackUrl', None)
            archives[component_id] = (tag_path, archive)
        if host == 'hf':
            catalog_path = temp / 'python-components.json'
            catalog_path.write_text(json.dumps(catalog), encoding='utf-8')
        if api is None:
            token_name = 'MODELSCOPE_API_TOKEN' if host == 'ms' else 'HF_TOKEN'
            token = os.environ.get(token_name)
            verify.require(token, f'{token_name} is required')
            if host == 'ms':
                from modelscope_hub import HubApi
                api = HubApi(token=token)
            else:
                from huggingface_hub import HfApi
                api = HfApi(token=token)
        for component_id, (tag_path, archive) in archives.items():
            entry = entries[component_id]
            sums = temp / component_id / 'SHA256SUMS'
            sums.write_text(f'{entry["sha256"]}  {entry["filename"]}\n', encoding='utf-8')
            # Make the payload available before changing its channel pointer.
            for source in (archive, sums, catalog_path):
                api.upload_file(repo_id=repo, repo_type='dataset', path_or_fileobj=str(source),
                                path_in_repo=f'{tag_path}/{source.name}', revision='master' if host == 'ms' else 'main',
                                commit_message=f'Publish {component_id} {entry["tag"]}: {source.name}')
            published = verify.resolve_catalog_entry(entry)
            verify.require(published['sha256'] == entry['sha256'] and published['revision'] == entry['revision'],
                           'Published catalog does not match this build')
            if host == 'ms' and entry['platform'] == 'windows':
                verify.require(published == entry, 'Published Windows component differs from this build')
                published = dict(published)
                published.pop('fallbackUrl', None)
            verify.acquire_bundle(published, temp, None)
            print(f'Published and downloaded/verified {entry["catalogUrl"]}', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', type=Path, required=True)
    parser.add_argument('--repo', required=True)
    parser.add_argument('--python', type=Path)
    parser.add_argument('--host', choices=('ms', 'hf'), default='ms')
    parser.add_argument('--signing-mode', choices=('developer-id', 'adhoc'), default='developer-id')
    parser.add_argument('--verified-macos-catalog-sha256', help='Digest exported by the native DMG verification job')
    parser.add_argument('--check-windows-catalog', action='store_true', help='Only compare verified MS tag catalogs')
    args = parser.parse_args()
    if args.check_windows_catalog:
        check_windows_catalog(args.directory, args.repo)
    else:
        publish(args.directory, args.repo, args.python, host=args.host, signing_mode=args.signing_mode,
                verified_macos_catalog_sha256=args.verified_macos_catalog_sha256)
