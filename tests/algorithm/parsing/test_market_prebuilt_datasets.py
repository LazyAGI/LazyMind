"""Exercise the dataset registry CLI without reaching either public provider."""

import hashlib
import importlib.util
import json
from pathlib import Path
import socket
import subprocess
import sys

import pytest

from lazymind.parsing.service.prebuilt_publish import PublicationConflict


REPO = 'owner/cache'
PREFIX = 'knowledge-market'
REGISTRY = f'{PREFIX}/datasets.json'
SOURCE_HF = 'https://huggingface.co/datasets/public/notes'
SOURCE_MS = 'https://modelscope.cn/datasets/public/notes'
FAILED_SOURCE = 'https://huggingface.co/datasets/public/unavailable'
REF = 'refs/heads/main'
OFFICIAL_ID = 'official-notes'


@pytest.fixture
def cli(monkeypatch):
    script = Path(__file__).resolve().parents[3] / 'scripts' / 'run_market_prebuilt_datasets.py'
    monkeypatch.syspath_prepend(str(script.parent))
    spec = importlib.util.spec_from_file_location('market_prebuilt_datasets_cli_test', script)
    module = importlib.util.module_from_spec(spec)
    monkeypatch.setitem(sys.modules, spec.name, module)
    spec.loader.exec_module(module)

    def unexpected_external_call(*args, **kwargs):
        pytest.fail('Unexpected HTTP or Git call outside the substituted CLI boundaries')

    monkeypatch.setattr(socket.socket, 'connect', unexpected_external_call)
    monkeypatch.setattr(subprocess, 'Popen', unexpected_external_call)
    return module


def _entry(source_url, item_id=None):
    if item_id is None:
        item_id = 'dataset-' + hashlib.sha256(source_url.encode()).hexdigest()[:24]
    target_prefix = f'{PREFIX}/{item_id}'
    return {
        'source_url': source_url, 'source_ref': REF, 'directory': '.',
        'item_id': item_id, 'target_prefix': target_prefix,
        'latest_url': f'https://modelscope.cn/datasets/{REPO}/resolve/master/{target_prefix}/latest.json',
    }


def _run(cli, *args):
    return cli.main(['--repo', REPO, '--prefix', PREFIX, *args])


def _write_catalog(tmp_path, release_url=None):
    catalog = tmp_path / 'knowledge_market_catalog.yaml'
    release = f'    prebuilt_release_url: {release_url}\n' if release_url else ''
    catalog.write_text(
        'knowledge_market_items:\n'
        f'  - id: {OFFICIAL_ID}\n'
        f'    prebuilt_source_url: {SOURCE_HF}\n'
        f'{release}'
        '  - id: legacy-notes\n'
        f'    package_url: {SOURCE_MS}\n'
        f'    online_access_url: {SOURCE_MS}\n',
        encoding='utf-8',
    )
    return str(catalog)


def test_register_and_refresh_reuse_only_explicit_catalog_binding(cli, monkeypatch, tmp_path):
    registry = None
    published = []

    def read(repo, path):
        assert (repo, path) == (REPO, REGISTRY)
        return registry

    def write(repo, path, expected, payload):
        nonlocal registry
        assert (repo, path, expected) == (REPO, REGISTRY, registry)
        registry = payload

    def publish(repo, entry):
        assert repo == REPO
        published.append(entry)

    monkeypatch.setattr(cli, '_read_registry', read)
    monkeypatch.setattr(cli, '_write_registry', write)
    monkeypatch.setattr(cli, '_default_ref', lambda url: REF)
    monkeypatch.setattr(cli, '_publish_dataset', publish)

    expected = [_entry(SOURCE_HF, OFFICIAL_ID), _entry(SOURCE_MS)]
    catalog = _write_catalog(tmp_path, expected[0]['latest_url'])
    assert _run(cli, 'register', '--urls', f'{SOURCE_HF},{SOURCE_MS}', '--catalog', catalog) == 0
    assert published == expected
    assert json.loads(registry) == {'schema_version': 1, 'datasets': expected}
    bound_registry = registry

    def reject(*args):
        pytest.fail('Refresh must use persisted entries without writing or resolving a default ref')

    published.clear()
    monkeypatch.setattr(cli, '_write_registry', reject)
    monkeypatch.setattr(cli, '_default_ref', reject)
    assert _run(cli, 'refresh') == 0
    assert published == expected
    assert registry == bound_registry


@pytest.mark.parametrize('existing', [
    _entry(SOURCE_HF),
    _entry(SOURCE_MS, OFFICIAL_ID),
], ids=['same-source-auto-id', 'same-id-other-source'])
def test_register_rejects_catalog_binding_conflict_before_publishing(cli, monkeypatch, tmp_path, existing):
    registry = json.dumps({'schema_version': 1, 'datasets': [existing]}).encode()
    reads = []

    def read(repo, path):
        reads.append((repo, path))
        return registry

    def reject(*args):
        pytest.fail('A conflicting binding must not publish or write the registry')

    monkeypatch.setattr(cli, '_read_registry', read)
    monkeypatch.setattr(cli, '_default_ref', lambda url: REF)
    monkeypatch.setattr(cli, '_publish_dataset', reject)
    monkeypatch.setattr(cli, '_write_registry', reject)

    assert _run(cli, 'register', '--urls', SOURCE_HF, '--catalog', _write_catalog(tmp_path)) == 1
    assert reads == [(REPO, REGISTRY)]
    assert json.loads(registry)['datasets'] == [existing]


@pytest.mark.parametrize('items', [
    [
        {'id': OFFICIAL_ID, 'prebuilt_source_url': SOURCE_HF,
         'prebuilt_release_url': f'https://modelscope.cn/datasets/{REPO}/resolve/master/old/{OFFICIAL_ID}/latest.json'},
    ],
    [
        {'id': OFFICIAL_ID, 'package_url': SOURCE_MS},
        {'id': OFFICIAL_ID, 'prebuilt_source_url': SOURCE_HF},
    ],
], ids=['configured-release-path-differs', 'duplicate-id-includes-unbound-item'])
def test_register_rejects_unsafe_catalog_targets(cli, monkeypatch, tmp_path, items):
    catalog = tmp_path / 'knowledge_market_catalog.yaml'
    catalog.write_text(json.dumps({'knowledge_market_items': items}), encoding='utf-8')

    def reject(*args):
        pytest.fail('An unsafe catalog target must be rejected before reading, publishing, or writing remotely')

    monkeypatch.setattr(cli, '_read_registry', reject)
    monkeypatch.setattr(cli, '_default_ref', reject)
    monkeypatch.setattr(cli, '_publish_dataset', reject)
    monkeypatch.setattr(cli, '_write_registry', reject)

    assert _run(cli, 'register', '--urls', SOURCE_HF, '--catalog', str(catalog)) == 1


def test_register_keeps_successes_and_deduplicates_canonical_sources(cli, monkeypatch):
    resolved, published, writes = [], [], []
    registry = None

    def read(repo, path):
        assert (repo, path) == (REPO, REGISTRY)
        return registry

    def write(repo, path, expected, payload):
        nonlocal registry
        assert (repo, path, expected) == (REPO, REGISTRY, registry)
        assert isinstance(payload, bytes)
        registry = payload
        writes.append(json.loads(payload))

    def default_ref(source_url):
        resolved.append(source_url)
        return REF

    def publish(repo, entry):
        assert repo == REPO
        assert entry == _entry(entry['source_url'])
        published.append(entry['source_url'])
        if entry['source_url'] == FAILED_SOURCE:
            assert registry is not None
            assert json.loads(registry)['datasets'] == [_entry(SOURCE_HF)]
            raise cli.PublicationError('test publication failed')

    monkeypatch.setattr(cli, '_read_registry', read)
    monkeypatch.setattr(cli, '_write_registry', write)
    monkeypatch.setattr(cli, '_default_ref', default_ref)
    monkeypatch.setattr(cli, '_publish_dataset', publish)

    urls = f' {SOURCE_HF}/, https://[broken/datasets/public/notes, {FAILED_SOURCE}, {SOURCE_MS}, {SOURCE_HF} '
    assert _run(cli, 'register', '--urls', urls) == 1
    assert sorted(resolved) == sorted([SOURCE_HF, FAILED_SOURCE, SOURCE_MS])
    assert sorted(published) == sorted([SOURCE_HF, FAILED_SOURCE, SOURCE_MS])
    assert writes
    for written in writes:
        assert written['schema_version'] == 1
        assert all(entry['source_url'] != FAILED_SOURCE for entry in written['datasets'])
    expected_entries = [_entry(SOURCE_HF), _entry(SOURCE_MS)]
    assert sorted(writes[-1]['datasets'], key=lambda entry: entry['source_url']) == expected_entries


def test_register_reloads_registry_for_next_source_after_conflict(cli, monkeypatch):
    concurrent = _entry('https://huggingface.co/datasets/public/concurrent')
    latest = json.dumps({'schema_version': 1, 'datasets': [concurrent]}).encode()
    registry = None
    writes, published = [], []

    def write(repo, path, expected, payload):
        nonlocal registry
        assert (repo, path) == (REPO, REGISTRY)
        writes.append(expected)
        if len(writes) == 1:
            registry = latest
        if registry != expected:
            raise PublicationConflict('A concurrent writer advanced the registry')
        registry = payload

    monkeypatch.setattr(cli, '_read_registry', lambda repo, path: registry)
    monkeypatch.setattr(cli, '_write_registry', write)
    monkeypatch.setattr(cli, '_default_ref', lambda source_url: REF)
    monkeypatch.setattr(cli, '_publish_dataset', lambda repo, entry: published.append(entry['source_url']))

    assert _run(cli, 'register', '--urls', f'{SOURCE_HF},{SOURCE_MS}') == 1
    assert published == [SOURCE_HF, SOURCE_MS]
    assert writes == [None, latest]
    assert json.loads(registry)['datasets'] == [concurrent, _entry(SOURCE_MS)]


@pytest.mark.parametrize(('failed_source', 'status'), [(None, 0), (SOURCE_HF, 1)])
def test_refresh_publishes_registered_sources_without_changing_registry(cli, monkeypatch, failed_source, status):
    entries = [_entry(SOURCE_HF), _entry(SOURCE_MS)]
    raw = json.dumps({'schema_version': 1, 'datasets': entries}).encode()
    reads, published = [], []

    def read(repo, path):
        reads.append((repo, path))
        return raw

    def write(*args):
        pytest.fail('Refresh must not write the registry')

    def default_ref(*args):
        pytest.fail('Refresh must use the registered source reference')

    def publish(repo, entry):
        assert repo == REPO
        published.append(entry)
        if entry['source_url'] == failed_source:
            raise cli.PublicationError('test refresh publication failed')

    monkeypatch.setattr(cli, '_read_registry', read)
    monkeypatch.setattr(cli, '_write_registry', write)
    monkeypatch.setattr(cli, '_default_ref', default_ref)
    monkeypatch.setattr(cli, '_publish_dataset', publish)

    assert _run(cli, 'refresh') == status
    assert reads and set(reads) == {(REPO, REGISTRY)}
    assert sorted(published, key=lambda entry: entry['source_url']) == entries


@pytest.mark.parametrize('source_url', [
    'https://example.invalid/datasets/public/notes',
    'https://modelscope.cn.example.invalid/datasets/public/notes',
    f'https://modelscope.cn/datasets/{REPO}/',
])
def test_register_rejects_unofficial_or_destination_sources(cli, monkeypatch, source_url):
    def reject(*args):
        pytest.fail('Invalid sources must not resolve Git refs, publish, or write the registry')

    monkeypatch.setattr(cli, '_read_registry', lambda *args: None)
    monkeypatch.setattr(cli, '_write_registry', reject)
    monkeypatch.setattr(cli, '_default_ref', reject)
    monkeypatch.setattr(cli, '_publish_dataset', reject)

    assert _run(cli, 'register', '--urls', source_url) == 1


def test_default_ref_uses_the_public_git_head_symbolic_reference(cli, monkeypatch):
    commands = []
    branch = 'refs/heads/edition-2026'

    def git(checkout, *args):
        assert checkout.is_dir()
        commands.append(args)
        if args[0] == 'ls-remote':
            return f'ref: {branch}\tHEAD\n{"a" * 40}\tHEAD\n'.encode()
        return b''

    monkeypatch.setattr(cli, '_source_git', git)

    assert cli._default_ref(SOURCE_MS) == branch
    assert commands == [
        ('ls-remote', '--symref', '--', SOURCE_MS + '.git', 'HEAD'),
        ('check-ref-format', branch),
    ]
