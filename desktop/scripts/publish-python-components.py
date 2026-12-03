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
    args = parser.parse_args()
    publish(args.directory, args.repo, args.python, host=args.host, signing_mode=args.signing_mode,
            verified_macos_catalog_sha256=args.verified_macos_catalog_sha256)
