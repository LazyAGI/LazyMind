#!/usr/bin/env python3
"""Register public dataset releases and refresh them from one ModelScope registry."""

import argparse
import hashlib
import json
import re
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.parse import urlsplit
from urllib.request import build_opener

import yaml

from lazymind.parsing.service.prebuilt_publish import PublicationError, _promote_pointer
from lazymind.parsing.service.prebuilt_upstream import _ORIGINS, _source_git, valid_dataset_repo
from publish_market_prebuilt import BRANCH, ITEM_ID, ORIGIN, PILOT_REPO, _SameOrigin, _git_environment, _read_modelscope


_PROVIDERS = {host: provider for provider, host in _ORIGINS.items()}
_TARGET_PREFIX = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]*(?:/[A-Za-z0-9][A-Za-z0-9._-]*)*')
_MARKET_ITEM_ID = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,63}')


def _source_url(value):
    try:
        if not isinstance(value, str):
            raise ValueError
        parsed = urlsplit(value)
    except ValueError:
        raise PublicationError('Invalid source dataset URL') from None
    provider = _PROVIDERS.get(parsed.netloc.lower())
    path = re.fullmatch(r'/datasets/([^/]+/[^/]+)/?', parsed.path)
    if parsed.scheme != 'https' or not provider or not path or parsed.query or parsed.fragment:
        raise PublicationError('Expected a public Hugging Face or ModelScope dataset URL')
    repo = path[1]
    if not valid_dataset_repo(repo):
        raise PublicationError('Invalid source dataset repository')
    return provider, repo, f'https://{_ORIGINS[provider]}/datasets/{repo}'


def _check_source(value, target_repo):
    provider, repo, url = _source_url(value)
    if provider == 'modelscope' and repo.casefold() == target_repo.casefold():
        raise PublicationError('The ModelScope source and target repositories must be different')
    return url


def _target_base(repo):
    return f'{ORIGIN}/datasets/{repo}/resolve/{BRANCH}/'


def _latest_url(repo, target_prefix):
    return _target_base(repo) + f'{target_prefix}/latest.json'


def _generated_item_id(source_url):
    return 'dataset-' + hashlib.sha256(source_url.encode()).hexdigest()[:24]


def _validate_item_id(item_id):
    if not isinstance(item_id, str) or not _MARKET_ITEM_ID.fullmatch(item_id) or item_id == ITEM_ID:
        raise PublicationError('Expected a valid non-pilot knowledge market item ID')


def _catalog_bindings(path):
    if path is None:
        return {}
    try:
        items = yaml.load(path.read_text(encoding='utf-8'), Loader=yaml.BaseLoader)['knowledge_market_items']
        if not isinstance(items, list):
            raise ValueError
        bindings = {}
        item_ids = set()
        for item in items:
            if not isinstance(item, dict):
                raise ValueError
            item_id = item['id']
            if not isinstance(item_id, str) or not item_id.strip():
                raise ValueError
            item_id = item_id.strip()
            if item_id in item_ids:
                raise PublicationError('Duplicate knowledge market item ID in the catalog')
            item_ids.add(item_id)
            if 'prebuilt_source_url' not in item:
                continue
            _, _, url = _source_url(item['prebuilt_source_url'])
            _validate_item_id(item_id)
            if url in bindings:
                raise PublicationError('Duplicate prebuilt source URL in the knowledge market catalog')
            release_url = item.get('prebuilt_release_url') or ''
            if not isinstance(release_url, str):
                raise ValueError
            bindings[url] = (item_id, release_url.strip())
        return bindings
    except (KeyError, OSError, TypeError, ValueError, yaml.YAMLError) as exc:
        raise PublicationError('Could not read knowledge market catalog bindings') from exc


def _entry(source_url, source_ref, repo, prefix, item_id):
    if not isinstance(source_ref, str) or not re.fullmatch(r'refs/heads/[^\s\x00-\x1f\x7f]+', source_ref):
        raise PublicationError('The source dataset default branch could not be determined')
    _validate_item_id(item_id)
    target_prefix = f'{prefix}/{item_id}'
    return {
        'source_url': source_url,
        'source_ref': source_ref,
        'directory': '.',
        'item_id': item_id,
        'target_prefix': target_prefix,
        'latest_url': _latest_url(repo, target_prefix),
    }


def _default_ref(source_url):
    provider, _, url = _source_url(source_url)
    git_url = url + ('.git' if provider == 'modelscope' else '')
    with TemporaryDirectory(prefix='market-source-head-') as checkout:
        lines = _source_git(Path(checkout), 'ls-remote', '--symref', '--', git_url, 'HEAD').decode().splitlines()
        for line in lines:
            prefix, separator, name = line.partition('\t')
            if separator and name == 'HEAD' and prefix.startswith('ref: refs/heads/'):
                ref = prefix.removeprefix('ref: ')
                _source_git(Path(checkout), 'check-ref-format', ref)
                return ref
    raise PublicationError('The source dataset default branch could not be determined')


def _read_registry(repo, path):
    return _read_modelscope(build_opener(_SameOrigin()), _target_base(repo), path)


def _load_registry(raw, repo, prefix):
    if raw is None:
        return {}
    try:
        registry = json.loads(raw)
        if type(registry['schema_version']) is not int or registry['schema_version'] != 1:
            raise ValueError
        datasets = registry['datasets']
        if not isinstance(datasets, list):
            raise ValueError
        entries = {}
        item_ids = set()
        for entry in datasets:
            url = _check_source(entry['source_url'], repo)
            item_id = entry['item_id']
            if entry != _entry(url, entry['source_ref'], repo, prefix, item_id):
                raise ValueError
            if url in entries or item_id in item_ids:
                raise ValueError
            entries[url] = entry
            item_ids.add(item_id)
        return entries
    except (PublicationError, KeyError, TypeError, ValueError) as exc:
        raise PublicationError('The dataset registry does not match the configured ModelScope target') from exc


def _write_registry(repo, path, expected, payload):
    opener = build_opener(_SameOrigin())
    remote = f'{ORIGIN}/datasets/{repo}.git'
    with TemporaryDirectory(prefix='market-dataset-registry-') as directory:
        with _git_environment(opener, Path(directory), remote):
            _promote_pointer(remote, BRANCH, path, expected, payload)
    if _read_modelscope(opener, _target_base(repo), path) != payload:
        raise PublicationError('Anonymous ModelScope readback did not confirm the registry update')


def _publish_dataset(repo, entry):
    provider, source_repo, _ = _source_url(entry['source_url'])
    publisher = Path(__file__).with_name('publish_market_prebuilt.py')
    result = subprocess.run([
        sys.executable, str(publisher),
        '--upstream-provider', provider, '--upstream-repo', source_repo,
        '--upstream-ref', entry['source_ref'], '--upstream-dir', entry['directory'],
        '--item-id', entry['item_id'], '--repo', repo, '--prefix', entry['target_prefix'],
        '--publish',
    ], check=False)
    if result.returncode:
        raise PublicationError('Dataset build or publication failed')


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--repo', required=True, help='Destination ModelScope dataset ID')
    parser.add_argument('--prefix', required=True, help='Prefix containing datasets.json and dataset releases')
    commands = parser.add_subparsers(dest='command', required=True)
    register = commands.add_parser('register', help='Publish one or more public datasets and add them to the registry')
    register.add_argument('--urls', required=True, help='Dataset homepage URLs separated by commas or line breaks')
    register.add_argument('--catalog', type=Path, help='Knowledge market catalog with explicit prebuilt_source_url bindings')
    commands.add_parser('refresh', help='Check all registered datasets and publish their changes')
    args = parser.parse_args(argv)
    try:
        if (not valid_dataset_repo(args.repo) or args.repo.casefold() == PILOT_REPO.casefold()
                or not _TARGET_PREFIX.fullmatch(args.prefix)):
            raise PublicationError('Use a separate ModelScope destination dataset and a valid registry prefix')
        path = f'{args.prefix}/datasets.json'
        failed = 0
        urls = {}
        bindings = {}
        if args.command == 'register':
            bindings = _catalog_bindings(args.catalog)
            for number, value in enumerate(args.urls.replace(',', '\n').splitlines(), 1):
                if not value.strip():
                    continue
                try:
                    url = _check_source(value.strip(), args.repo)
                except PublicationError as exc:
                    failed += 1
                    print(f'Input {number}: {exc}', file=sys.stderr)
                    continue
                urls[url] = None
            if not urls:
                raise PublicationError('At least one valid source dataset URL is required')

        if args.command == 'refresh':
            raw = _read_registry(args.repo, path)
            entries = _load_registry(raw, args.repo, args.prefix)
            urls = entries
            if not urls:
                print(f'No datasets registered in {path}')
        succeeded = 0
        for url in urls:
            try:
                bound_id, bound_latest = bindings.get(url, (None, ''))
                if bound_latest and bound_latest != _latest_url(args.repo, f'{args.prefix}/{bound_id}'):
                    raise PublicationError('The catalog entry already uses a different prebuilt release URL')
                if args.command == 'register':
                    raw = _read_registry(args.repo, path)
                    entries = _load_registry(raw, args.repo, args.prefix)
                entry = entries.get(url)
                if entry is None:
                    item_id = bound_id or _generated_item_id(url)
                    if any(other['item_id'] == item_id for other in entries.values()):
                        raise PublicationError('The knowledge market item ID already belongs to another source')
                    entry = _entry(url, _default_ref(url), args.repo, args.prefix, item_id)
                elif bound_id is not None and entry['item_id'] != bound_id:
                    raise PublicationError('The source is already registered under a different knowledge market item ID')
                _publish_dataset(args.repo, entry)
                if args.command == 'register' and url not in entries:
                    registered = {**entries, url: entry}
                    registry = {'schema_version': 1, 'datasets': [registered[key] for key in sorted(registered)]}
                    payload = (json.dumps(registry, indent=2, sort_keys=True) + '\n').encode('utf-8')
                    _write_registry(args.repo, path, raw, payload)
                    print(f'Registered {url} in {path}')
            except (PublicationError, OSError, ValueError) as exc:
                failed += 1
                print(f'{url}: {exc}', file=sys.stderr)
            else:
                succeeded += 1

        print(f'Datasets processed successfully: {succeeded}; failures: {failed}')
        return int(failed > 0)
    except (PublicationError, OSError, ValueError) as exc:
        print(f'Error: {exc}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
