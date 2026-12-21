"""Windows branch publication must prove MS readback before reusing the catalog."""
import io
import json
from pathlib import Path
import runpy
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

fixtures = runpy.run_path(str(Path(__file__).resolve().parents[2] / 'tests/test_desktop_component_publication.py'))
publisher = fixtures['publish']
verify = publisher.verify


class WindowsCatalogTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        build = fixtures['PublicationTests']().fixture
        self.rag = build(self.root)
        self.cluster = build(self.root, component='cluster')
        self.catalog = fixtures['catalog_for'](self.rag)
        self.catalog['components']['cluster'] = self.cluster
        self.path = self.root / 'python-components.json'
        self.path.write_text(json.dumps(self.catalog))

    def test_reuse_contacts_both_tag_catalogs_without_zip_or_upload(self):
        for entry in (self.rag, self.cluster):
            (self.root / entry['filename']).unlink()
        opener = Mock()
        opener.open.side_effect = lambda *a, **kw: io.BytesIO(self.path.read_bytes())
        with patch.object(verify, 'build_opener', return_value=opener):
            publisher.check_windows_catalog(self.root, 'test/repo')
        self.assertCountEqual([call.args[0] for call in opener.open.call_args_list],
                              [self.rag['catalogUrl'], self.cluster['catalogUrl']])

    def test_wrong_destination_or_platform_never_contacts_remote(self):
        for repo, platform in [('other/repo', 'windows'), ('test/repo', 'darwin')]:
            self.catalog['platform'] = platform
            self.path.write_text(json.dumps(self.catalog))
            with self.subTest(repo=repo), patch.object(verify, 'build_opener') as opener:
                with self.assertRaises((ValueError, RuntimeError)):
                    publisher.check_windows_catalog(self.root, repo)
                opener.assert_not_called()

    def test_remote_drift_in_second_component_stops_reuse(self):
        for field, value in [('sha256', '3'*64), ('tag', '4'*64), ('revision', '5'*64), ('sizeBytes', 42),
                             ('filename', 'other.zip'), ('url', 'https://other.invalid/cluster.zip')]:
            opener = Mock()
            self.cluster[field] = value
            opener.open.side_effect = lambda *a, **kw: io.BytesIO(json.dumps(self.catalog).encode())
            with self.subTest(field=field), patch.object(verify, 'build_opener', return_value=opener):
                with self.assertRaises((ValueError, RuntimeError)):
                    publisher.check_windows_catalog(self.root, 'test/repo')
            self.cluster[field] = json.loads(self.path.read_bytes())['components']['cluster'][field]

    def test_ms_producer_rejects_substituted_zip_before_download(self):
        self.rag['url'] = 'https://hf.invalid/rag.zip'
        opener = Mock()
        opener.open.side_effect = lambda *a, **kw: io.BytesIO(json.dumps(self.catalog).encode())
        with patch.object(verify, 'build_opener', return_value=opener):
            with self.assertRaises((ValueError, RuntimeError)):
                publisher.publish(self.root, 'test/repo', api=Mock())
        self.assertEqual([call.args[0] for call in opener.open.call_args_list], [self.rag['catalogUrl']])

    def test_check_cli_requires_raw_remote_tag_and_needs_no_upload_credentials(self):
        # Exercise the exact CLI. Only the HTTP boundary is replaced.
        for missing in (False, True):
            if missing:
                self.cluster.pop('tag')
            opener = Mock()
            opener.open.side_effect = lambda *a, **kw: io.BytesIO(json.dumps(self.catalog).encode())
            argv = [str(fixtures['SCRIPT']), '--check-windows-catalog', '--directory', str(self.root), '--repo', 'test/repo']
            with self.subTest(missing=missing), patch.object(sys, 'argv', argv), patch.dict('os.environ', {}, clear=True), \
                    patch('urllib.request.build_opener', return_value=opener):
                if missing:
                    with self.assertRaises((ValueError, RuntimeError)):
                        runpy.run_path(argv[0], run_name='__main__')
                else:
                    runpy.run_path(argv[0], run_name='__main__')
                self.assertCountEqual([call.args[0] for call in opener.open.call_args_list],
                                      [self.rag['catalogUrl'], self.cluster['catalogUrl']])

    def test_ms_producer_cannot_use_hf_to_prove_ms_download(self):
        self.rag['fallbackUrl'] = 'https://hf.invalid/rag.zip'
        self.path.write_text(json.dumps(self.catalog))
        opener = Mock()
        seen = []

        def respond(url, **kwargs):
            seen.append(url)
            if url.endswith('.json'):
                return io.BytesIO(self.path.read_bytes())
            if url == self.rag['url']:
                raise TimeoutError()
            return io.BytesIO((self.root / Path(url).name).read_bytes())

        opener.open.side_effect = respond
        with patch.object(verify, 'build_opener', return_value=opener), self.assertRaises(OSError):
            publisher.publish(self.root, 'test/repo', api=Mock())
        self.assertEqual(seen, [self.rag['catalogUrl'], self.rag['url']])
