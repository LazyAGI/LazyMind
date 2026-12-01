#!/usr/bin/env python3
"""Publish verified Python components and their tag catalogs to MS or HF."""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import re
import runpy
import tempfile
import time
from urllib.error import HTTPError
from urllib.request import build_opener

spec = importlib.util.spec_from_file_location('verify_components', Path(__file__).with_name('verify-python-components.py'))
verify = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify)


MODELSCOPE_ORIGIN = 'https://modelscope.cn'
WINDOWS_V3_REPO = 'sunjh2222/lazymind-updates'
WINDOWS_V3_PREFIX = 'updates/windows-policy-validation/v3/RAG'
WINDOWS_V3_BASE = f'{MODELSCOPE_ORIGIN}/datasets/{WINDOWS_V3_REPO}/resolve/master/'


def windows_v3_entries(catalog):
    verify.require(catalog.get('schemaVersion') == 1 and catalog.get('platform') == 'windows'
                   and catalog.get('arch') == 'amd64', 'Windows v3 requires a Windows amd64 component catalog')
    entries = catalog['components']
    verify.require('rag' in entries and entries.keys() <= {'rag', 'cluster'}, 'Invalid component list')
    for component_id, entry in entries.items():
        tag, filename = entry.get('tag', ''), entry.get('filename', '')
        base = f'{WINDOWS_V3_BASE}{WINDOWS_V3_PREFIX}/tags/{tag}/'
        verify.require(entry.get('id') == component_id and entry.get('platform') == 'windows'
                       and entry.get('arch') == 'amd64' and 'fallbackUrl' not in entry
                       and tag == entry.get('revision') and re.fullmatch(r'[a-f0-9]{64}', tag)
                       and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._-]*\.zip', filename)
                       and entry.get('url') == base + filename
                       and entry.get('catalogUrl') == base + 'python-components.json',
                       'Invalid Windows v3 component destination or identity')
    return entries


def publish_windows_v3(api, entries, archives, catalog_path, temp):
    publisher = runpy.run_path(str(Path(__file__).with_name('publish-desktop-update.py')))
    opener = build_opener(publisher['PinnedRedirects']((MODELSCOPE_ORIGIN, 'https://cdn-lfs-cn-1.modelscope.cn')))

    def fetch(url):
        return opener.open(url, timeout=60)

    def verify_zip(entry):
        try:
            with fetch(entry['url']) as stream:
                publisher['digest'](stream, {'sha256': entry['sha256'], 'size': entry['sizeBytes']})
        except HTTPError as error:
            if error.code == 404:
                return False
            raise
        return True

    def read_metadata(url):
        return publisher['read_remote_policy'](fetch, url)

    def verify_metadata(url, expected):
        data = read_metadata(url)
        if data is None:
            return False
        verify.require(data == expected, 'Windows v3 component metadata changed during publication')
        return True

    def upload_if_missing(source, url, check):
        if check():
            return
        api.upload_file(repo_id=WINDOWS_V3_REPO, repo_type='dataset', path_or_fileobj=str(source),
                        path_in_repo=publisher['destination'](url, WINDOWS_V3_BASE), revision='master',
                        commit_message=f'Publish Windows v3 component: {source.name}')
        for delay in (1, 2, 4, 8, 15, 30, 30):
            if check():
                return
            time.sleep(delay)
        verify.require(check(), f'Windows v3 component is missing after upload: {source.name}')

    missing_zips, missing_metadata = [], []
    identity_fields = ('tag', 'revision', 'sha256', 'sizeBytes', 'unpackedBytes', 'pythonAbi', 'baseFingerprint', 'packages')
    for component_id, (_, archive) in archives.items():
        entry = entries[component_id]
        zip_exists = verify_zip(entry)
        if not zip_exists:
            missing_zips.append((archive, entry))
        catalog_url = entry['catalogUrl']
        old_catalog = read_metadata(catalog_url)
        if old_catalog is not None:
            old_entry = windows_v3_entries(json.loads(old_catalog)).get(component_id, {})
            verify.require(all(old_entry.get(field) == entry[field] for field in identity_fields),
                           'Existing Windows v3 component tag is incompatible with this build')
            verify.require(zip_exists if old_entry['url'] == entry['url'] else verify_zip(old_entry),
                           'Existing Windows v3 tag ZIP is missing')
        else:
            old_entry = entry
        sums_url = catalog_url.removesuffix('python-components.json') + 'SHA256SUMS'
        expected_sum = f'{old_entry["sha256"]}  {old_entry["filename"]}'.encode('ascii')
        old_sums = read_metadata(sums_url)
        if old_sums is not None:
            verify.require(old_sums.splitlines() == [expected_sum], 'Existing Windows v3 component checksum differs')
        elif old_catalog is None:
            sums = temp / component_id / 'SHA256SUMS'
            sums.write_bytes(expected_sum + b'\n')
            missing_metadata.append((sums, sums_url))
        if old_catalog is None:
            missing_metadata.append((catalog_path, catalog_url))

    for archive, entry in missing_zips:
        upload_if_missing(archive, entry['url'], lambda: verify_zip(entry))
    for source, url in missing_metadata:
        expected = source.read_bytes()
        upload_if_missing(source, url, lambda: verify_metadata(url, expected))
    for entry in entries.values():
        print(f'Published and downloaded/verified {entry["url"]}', flush=True)


def publish(directory, repo, python=None, api=None, host='ms', signing_mode='developer-id', prefix='RAG', windows_v3=False):
    verify.require(host in ('ms', 'hf'), 'Invalid publication host')
    verify.require(signing_mode in ('developer-id', 'adhoc'), 'Invalid component signing mode')
    if windows_v3:
        verify.require(host == 'ms' and repo == WINDOWS_V3_REPO and signing_mode == 'developer-id'
                       and prefix in ('RAG', WINDOWS_V3_PREFIX), 'Invalid Windows v3 publication destination')
        prefix = WINDOWS_V3_PREFIX
    isolated_test = not windows_v3 and prefix != 'RAG'
    if isolated_test:
        verify.require(host == 'ms' and signing_mode == 'adhoc' and
                       re.fullmatch(r'updates/unsigned-test(?:/[A-Za-z0-9_-][A-Za-z0-9._-]*)*/RAG', prefix),
                       'Test components require the isolated ad-hoc ModelScope prefix')
    catalog_path = directory / 'python-components.json'
    catalog = json.loads(catalog_path.read_text(encoding='utf-8'))
    entries = windows_v3_entries(catalog) if windows_v3 else catalog['components']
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
            tag_path = f'{prefix}/tags/{tag}'
            base = (f'https://modelscope.cn/datasets/{repo}/resolve/master/{tag_path}/' if host == 'ms'
                    else f'https://huggingface.co/datasets/{repo}/resolve/main/{tag_path}/')
            verify.require(host == 'hf' or (entry['url'] == base + entry['filename'] and
                           entry['catalogUrl'] == base + 'python-components.json'),
                           'Catalog URLs do not match the ModelScope upload destination')
            archive = directory / entry['filename']
            verify.check_archive(archive, entry)
            overlay = verify.extract_bundle(archive, temp / component_id, entry)
            if entry['platform'] == 'darwin':
                verify.require(python is not None or isolated_test, 'Mac publication requires the signed bundled Python')
                signature_options = ({'required_binary': verify.MACOS_CLUSTER_LIBRARY}
                                     if component_id == 'cluster' else {})
                if signing_mode == 'adhoc':
                    verify.require(entry.get('signingMode') == 'adhoc' and '-adhoc-' in entry['filename'],
                                   'Ad-hoc publication requires a labelled ad-hoc bundle')
                    if isolated_test:
                        verify.verify_macos_overlay_identity(overlay, 'adhoc', adhoc=True, **signature_options)
                    else:
                        verify.verify_macos_team_id(overlay, python, adhoc=True, **signature_options)
                else:
                    verify.verify_macos_team_id(overlay, python, **signature_options)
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
                api = HubApi(token=token, endpoint=MODELSCOPE_ORIGIN) if windows_v3 else HubApi(token=token)
            else:
                from huggingface_hub import HfApi
                api = HfApi(token=token)
        if windows_v3:
            return publish_windows_v3(api, entries, archives, catalog_path, temp)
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
    parser.add_argument('--prefix', default='RAG')
    parser.add_argument('--windows-v3', action='store_true')
    args = parser.parse_args()
    publish(args.directory, args.repo, args.python, host=args.host, signing_mode=args.signing_mode, prefix=args.prefix,
            windows_v3=args.windows_v3)
