"""Online metadata and publication gates; never upload to a real account."""
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch
from urllib.error import HTTPError
import zipfile

SCRIPT = Path(__file__).resolve().parents[1] / 'desktop/scripts/publish-python-components.py'
spec = importlib.util.spec_from_file_location('publish_components', SCRIPT)
publish = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publish)
verify = publish.verify
V3_REPO = 'sunjh2222/lazymind-updates'
V3_BASE = f'https://modelscope.cn/datasets/{V3_REPO}/resolve/master/'
V3_PREFIX = 'updates/windows-policy-validation/v3/RAG'


def entry_fixture():
    tag = 'a' * 64
    base = f'https://modelscope.cn/datasets/test/repo/resolve/master/RAG/tags/{tag}/'
    return dict(id='rag', platform='windows', arch='amd64', pythonAbi='cp311', tag=tag,
                revision=tag, baseFingerprint='b' * 64, sha256='c' * 64,
                filename='rag.zip', url=base + 'rag.zip', catalogUrl=base + 'python-components.json',
                sizeBytes=1, unpackedBytes=100, packages={'orjson': '3.11.3'})


def catalog_for(entry):
    return dict(schemaVersion=1, platform=entry['platform'], arch=entry['arch'], components={entry['id']: entry})


class OnlineCatalogTests(unittest.TestCase):
    def resolve(self, pinned, catalog):
        opener = Mock()
        opener.open.return_value = io.BytesIO(json.dumps(catalog).encode())
        with patch.object(verify, 'build_opener', return_value=opener):
            return verify.resolve_catalog_entry(pinned)

    def test_resigned_revision_and_hash_replace_embedded_hints(self):
        pinned = entry_fixture()
        updated = {**pinned, 'revision': 'd' * 64, 'sha256': 'e' * 64, 'filename': 'signed.zip',
                   'url': pinned['url'].replace('rag.zip', 'signed.zip'), 'catalogUrl': 'https://other.example/catalog'}
        updated.pop('tag')  # Compatible with the supplied schema-1 repair catalog.
        resolved = self.resolve(pinned, catalog_for(updated))
        self.assertEqual(resolved['sha256'], updated['sha256'])
        self.assertEqual(resolved['revision'], updated['revision'])
        self.assertEqual(resolved['tag'], pinned['tag'])
        self.assertEqual(resolved['catalogUrl'], pinned['catalogUrl'])

    def test_bad_remote_metadata_is_rejected(self):
        pinned = entry_fixture()
        for field, value in [('platform', 'darwin'), ('arch', 'arm64'), ('pythonAbi', 'cp312'),
                             ('baseFingerprint', 'd' * 64), ('packages', {}), ('tag', 'e' * 64),
                             ('revision', '../escape'), ('sha256', 'bad'), ('sizeBytes', 0),
                             ('filename', '../escape.zip'), ('url', 'http://example.org/rag.zip')]:
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                self.resolve(pinned, catalog_for({**pinned, field: value}))

    def test_oversize_catalog_is_rejected(self):
        opener = Mock()
        opener.open.return_value = io.BytesIO(b'x' * (1024 * 1024 + 1))
        with patch.object(verify, 'build_opener', return_value=opener), self.assertRaisesRegex(RuntimeError, 'exceeds'):
            verify.resolve_catalog_entry(entry_fixture())

    def test_legacy_catalog_does_not_contact_network(self):
        entry = entry_fixture()
        entry.pop('catalogUrl')
        with patch.object(verify, 'build_opener') as opener:
            self.assertEqual(verify.resolve_catalog_entry(entry), entry)
            opener.assert_not_called()


class PublicationTests(unittest.TestCase):
    def test_hf_uses_main_and_verifies_its_own_catalog_without_changing_local_catalog(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root)
            original = (root / 'python-components.json').read_bytes()
            api = Mock()
            with patch.object(verify, 'resolve_catalog_entry', side_effect=lambda value: value) as resolve, \
                    patch.object(verify, 'acquire_bundle'):
                publish.publish(root, 'test/mirror', api=api, host='hf')
            self.assertTrue(resolve.call_args.args[0]['catalogUrl'].startswith(
                'https://huggingface.co/datasets/test/mirror/resolve/main/RAG/tags/'))
            self.assertEqual((root / 'python-components.json').read_bytes(), original)
            self.assertEqual(api.upload_file.call_count, 3)
            for call in api.upload_file.call_args_list:
                self.assertEqual(call.kwargs['revision'], 'main')

    def test_adhoc_requires_label_and_checks_actual_signatures(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root, 'darwin')
            api = Mock()
            with self.assertRaisesRegex(RuntimeError, 'labelled'):
                publish.publish(root, 'test/repo', python=Path('/python'), api=api, signing_mode='adhoc')
            api.upload_file.assert_not_called()
            old = entry['filename']
            entry.update(filename='rag-adhoc-test.zip', signingMode='adhoc')
            entry['url'] = entry['url'].replace(old, entry['filename'])
            (root / old).rename(root / entry['filename'])
            (root / 'python-components.json').write_text(json.dumps(catalog_for(entry)))
            with patch.object(verify, 'verify_macos_team_id') as signatures, \
                    patch.object(verify, 'resolve_catalog_entry', return_value=entry), \
                    patch.object(verify, 'acquire_bundle'):
                publish.publish(root, 'test/repo', python=Path('/python'), api=api, signing_mode='adhoc')
            self.assertEqual(signatures.call_args.kwargs, {'adhoc': True})

    def test_isolated_adhoc_components_are_confined_to_the_test_prefix(self):
        prefix = 'updates/unsigned-test/fork/RAG'
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root, 'darwin')
            old = entry['filename']
            entry.update(filename='rag-adhoc-test.zip', signingMode='adhoc')
            entry['url'] = entry['url'].replace('/RAG/', f'/{prefix}/').replace(old, entry['filename'])
            entry['catalogUrl'] = entry['catalogUrl'].replace('/RAG/', f'/{prefix}/')
            (root / old).rename(root / entry['filename'])
            (root / 'python-components.json').write_text(json.dumps(catalog_for(entry)))
            api = Mock()
            for invalid in ('updates/official/RAG', 'updates/unsigned-test/../RAG'):
                with self.subTest(prefix=invalid), self.assertRaisesRegex(RuntimeError, 'isolated'):
                    publish.publish(root, 'test/repo', api=api, signing_mode='adhoc', prefix=invalid)
            with self.assertRaisesRegex(RuntimeError, 'isolated'):
                publish.publish(root, 'test/repo', api=api, prefix=prefix)
            api.upload_file.assert_not_called()
            with patch.object(verify, 'verify_macos_overlay_identity') as signatures, \
                    patch.object(verify, 'resolve_catalog_entry', return_value=entry), \
                    patch.object(verify, 'acquire_bundle'):
                publish.publish(root, 'test/repo', api=api, signing_mode='adhoc', prefix=prefix)
            self.assertEqual(signatures.call_args.args[1], 'adhoc')
            self.assertEqual([call.kwargs['path_in_repo'] for call in api.upload_file.call_args_list], [
                f'{prefix}/tags/{entry["tag"]}/{name}'
                for name in (entry['filename'], 'SHA256SUMS', 'python-components.json')
            ])

    def fixture(self, directory, platform='windows', component='rag'):
        entry = entry_fixture()
        entry['platform'] = platform
        if component != 'rag':
            tag = 'f' * 64
            url = entry['catalogUrl'].replace(entry['tag'], tag)
            entry.update(id=component, tag=tag, revision=tag, filename=f'{component}.zip',
                         catalogUrl=url, url=url.replace('python-components.json', f'{component}.zip'))
        with zipfile.ZipFile(directory / entry['filename'], 'w') as archive:
            archive.writestr('bundle-manifest.json', json.dumps(entry))
            archive.writestr('site-packages/orjson/__init__.py', '# fixture')
        payload = (directory / entry['filename']).read_bytes()
        entry.update(sha256=hashlib.sha256(payload).hexdigest(), sizeBytes=len(payload))
        (directory / 'python-components.json').write_text(json.dumps(catalog_for(entry)))
        return entry

    def test_cluster_and_rag_publish_their_own_verified_tag_channels(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            rag = self.fixture(root)
            cluster = self.fixture(root, component='cluster')
            catalog = catalog_for(rag)
            catalog['components']['cluster'] = cluster
            (root / 'python-components.json').write_text(json.dumps(catalog))
            api = Mock()
            with patch.object(verify, 'resolve_catalog_entry', side_effect=lambda value: value) as resolve, \
                    patch.object(verify, 'acquire_bundle'):
                publish.publish(root, 'test/repo', api=api)
            self.assertEqual([call.args[0]['id'] for call in resolve.call_args_list], ['rag', 'cluster'])
            self.assertEqual([call.kwargs['path_in_repo'] for call in api.upload_file.call_args_list], [
                f'RAG/tags/{entry["tag"]}/{filename}'
                for entry in (rag, cluster)
                for filename in (entry['filename'], 'SHA256SUMS', 'python-components.json')
            ])

    def test_zip_and_checksums_precede_catalog_then_download_verification(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root)
            order = []
            api = Mock()
            api.upload_file.side_effect = lambda **kw: order.append(Path(kw['path_in_repo']).name)
            with patch.object(verify, 'resolve_catalog_entry', return_value=entry) as resolve, \
                    patch.object(verify, 'acquire_bundle', side_effect=lambda *args: order.append('download')):
                publish.publish(root, 'test/repo', api=api)
            self.assertEqual(order, ['rag.zip', 'SHA256SUMS', 'python-components.json', 'download'])
            resolve.assert_called_once_with(entry)
            for call in api.upload_file.call_args_list:
                self.assertEqual(call.kwargs['repo_type'], 'dataset')
                self.assertTrue(call.kwargs['path_in_repo'].startswith('RAG/tags/' + entry['tag'] + '/'))

    def test_mac_signatures_checked_against_explicit_host_before_upload(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root, 'darwin')
            api = Mock()
            with patch.object(verify, 'verify_macos_team_id', side_effect=RuntimeError('TeamIdentifier mismatch')) as signed:
                with self.assertRaisesRegex(RuntimeError, 'TeamIdentifier'):
                    publish.publish(root, 'test/repo', python=Path('/signed/python'), api=api)
                self.assertEqual(signed.call_args.args[1], Path('/signed/python'))
                api.upload_file.assert_not_called()
            with self.assertRaisesRegex(RuntimeError, 'signed bundled Python'):
                publish.publish(root, 'test/repo', api=api)

    def test_corruption_or_wrong_destination_never_uploads(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entry = self.fixture(root)
            api = Mock()
            with self.assertRaisesRegex(RuntimeError, 'destination'):
                publish.publish(root, 'wrong/repo', api=api)
            (root / entry['filename']).write_bytes(b'corrupt')
            with self.assertRaisesRegex(RuntimeError, 'size'):
                publish.publish(root, 'test/repo', api=api)
            api.upload_file.assert_not_called()

    def test_failed_zip_upload_never_publishes_catalog(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self.fixture(root)
            api = Mock()
            api.upload_file.side_effect = RuntimeError('upload failed')
            with self.assertRaisesRegex(RuntimeError, 'upload failed'):
                publish.publish(root, 'test/repo', api=api)
            self.assertEqual(api.upload_file.call_count, 1)

    def windows_v3_fixture(self, directory):
        entries = {component: self.fixture(directory, component=component) for component in ('rag', 'cluster')}
        for entry in entries.values():
            base = f'{V3_BASE}{V3_PREFIX}/tags/{entry["tag"]}/'
            entry.update(url=base + entry['filename'], catalogUrl=base + 'python-components.json')
        catalog = {**catalog_for(entries['rag']), 'components': entries}
        (directory / 'python-components.json').write_text(json.dumps(catalog))
        return catalog

    def windows_v3_remote(self, objects, events):
        def read(url, **options):
            events.append(('read', url))
            if url not in objects:
                raise HTTPError(url, 404, 'Missing test object', {}, None)
            return io.BytesIO(objects[url])

        def upload(**kwargs):
            self.assertEqual(kwargs['repo_id'], V3_REPO)
            self.assertEqual(kwargs['revision'], 'master')
            url = V3_BASE + kwargs['path_in_repo']
            self.assertNotIn(url, objects)
            events.append(('upload', url))
            objects[url] = Path(kwargs['path_or_fileobj']).read_bytes()

        return Mock(open=Mock(side_effect=read)), Mock(upload_file=Mock(side_effect=upload))

    def test_windows_v3_adds_exact_zips_and_keeps_existing_tag_catalogs(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            catalog = self.windows_v3_fixture(root)
            entries = catalog['components']
            old = json.loads(json.dumps(catalog))
            for entry in old['components'].values():
                filename = 'prior-' + entry['filename']
                entry.update(url=entry['url'].replace(entry['filename'], filename), filename=filename)
            old_raw = json.dumps(old).encode()
            remote = {}
            for name, entry in old['components'].items():
                remote[entry['catalogUrl']] = old_raw
                remote[entry['url']] = (root / entries[name]['filename']).read_bytes()
            old_sums_url = entries['rag']['catalogUrl'].replace('python-components.json', 'SHA256SUMS')
            remote[old_sums_url] = f'{entries["rag"]["sha256"]}  prior-rag.zip\n'.encode()
            originals = remote.copy()
            events = []
            opener, api = self.windows_v3_remote(remote, events)
            with patch.object(publish, 'build_opener', return_value=opener):
                publish.publish(root, V3_REPO, api=api, windows_v3=True)
                publish.publish(root, V3_REPO, api=api, windows_v3=True)
            self.assertEqual([url for action, url in events if action == 'upload'],
                             [entry['url'] for entry in entries.values()])
            for entry in old['components'].values():
                self.assertIn(('read', entry['url']), events)
            for entry in entries.values():
                url = entry['url']
                self.assertIn(('read', url), events[events.index(('upload', url)) + 1:])
            self.assertEqual({url: remote[url] for url in originals}, originals)

    def test_windows_v3_rejects_different_existing_zip_before_any_upload(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cluster = self.windows_v3_fixture(root)['components']['cluster']
            payload = (root / cluster['filename']).read_bytes()
            remote = {cluster['url']: b'x' + payload[1:]}
            opener, api = self.windows_v3_remote(remote, [])
            with patch.object(publish, 'build_opener', return_value=opener), \
                    self.assertRaisesRegex(ValueError, 'hash mismatch'):
                publish.publish(root, V3_REPO, api=api, windows_v3=True)
            api.upload_file.assert_not_called()

    def test_windows_v3_reads_back_new_zips_before_publishing_new_tag_indexes(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            entries = self.windows_v3_fixture(root)['components'].values()
            events, objects = [], {}
            opener, api = self.windows_v3_remote(objects, events)
            with patch.object(publish, 'build_opener', return_value=opener):
                publish.publish(root, V3_REPO, api=api, windows_v3=True)
            writes = [url for action, url in events if action == 'upload']
            self.assertEqual(writes[:2], [entry['url'] for entry in entries])
            first_index_write = events.index(('upload', writes[2]))
            for url in writes[:2]:
                self.assertIn(('read', url), events[events.index(('upload', url)) + 1:first_index_write])
            for entry in entries:
                self.assertEqual(objects[entry['catalogUrl']], (root / 'python-components.json').read_bytes())
            for url in writes[2:]:
                self.assertIn(('read', url), events[events.index(('upload', url)) + 1:])

    def test_windows_v3_rejects_mirrors_and_misplaced_catalogs_before_contacting_remote(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            catalog = self.windows_v3_fixture(root)
            rag = catalog['components']['rag']
            api = Mock()
            with patch.object(publish, 'build_opener') as opener:
                for field, value in [('fallbackUrl', rag['url']), ('platform', 'darwin'),
                                     ('url', rag['url'].replace('/v3/', '/v2/'))]:
                    with self.subTest(field=field), self.assertRaisesRegex(RuntimeError, 'destination or identity'):
                        catalog['components']['rag'] = {**rag, field: value}
                        (root / 'python-components.json').write_text(json.dumps(catalog))
                        publish.publish(root, V3_REPO, api=api, windows_v3=True)
            opener.assert_not_called()
            api.upload_file.assert_not_called()


if __name__ == '__main__':
    unittest.main()
