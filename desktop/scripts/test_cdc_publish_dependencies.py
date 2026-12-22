"""A signed Windows edge needs both the old feed and the exact referenced blocks."""
import gzip
import json
from pathlib import Path
import runpy
import unittest
import zlib

fixture = runpy.run_path(str(Path(__file__).with_name('test_cdc_publication.py')))
sha, pin = fixture['sha'], fixture['pin']


class WindowsPublicationDependencies(unittest.TestCase):
    def test_guarded_windows_index_still_gates_publication(self):
        for fault in ('valid', 'swapped spans', 'two indexes', 'bad python pin'):
            with self.subTest(fault=fault):
                self.check_edge(fault, guarded=True)

    def test_cold_start_dependencies(self):
        for fault in ('missing feed', 'damaged feed', 'swapped spans', 'trailing bytes', 'oversize block', 'valid'):
            with self.subTest(fault=fault):
                self.check_edge(fault)

    def check_edge(self, fault, *, guarded=False):
        f = fixture['existing']['PublicationTests']()
        self.addCleanup(f.doCleanups)
        f.setUp()
        f.config.update(platform='windows', mode='windows-policy')
        f.config_path.write_text(json.dumps(f.config))
        base = f.base + 'updates/'
        folder = f.root / 'r2'
        (folder / 'package.zip').rename(folder / 'package.exe')
        installed, other = b'AAAA', b'BBBB'
        (folder / 'installed-manifest.json').write_bytes(installed)
        blocks = [zlib.compress(raw) for raw in (installed, other)]
        if fault == 'trailing bytes':
            blocks[0] += b'!'
        if fault == 'oversize block':
            blocks[0] = zlib.compress(installed * 100000)
        pack = b''.join(blocks)
        url = base + 'packs/' + sha(pack) + '.pack'
        f.remote[url] = pack  # No local copy. The whole pack always matches.
        chunks, files = {}, []
        for i, (path, raw) in enumerate([('resources/installed-manifest.json', installed), ('app', other)]):
            position = 1 - i if fault == 'swapped spans' else i
            chunks[sha(raw)] = dict(pack=sha(pack), packSize=len(pack), offset=len(blocks[0]) * position,
                                    length=len(blocks[position]), size=len(raw))
            files.append(dict(path=path, chunks=[sha(raw)], **pin(raw)))
        package = pin((folder / 'package.exe').read_bytes())
        identity = dict(version=1, targetReleaseId='r2', targetPackageSHA256=package['sha256'])
        index = gzip.compress(json.dumps(dict(**identity, platform='windows', arch='amd64', files=files, chunks=chunks)).encode())
        (folder / 'cdc-manifest.json.gz').write_bytes(index)
        feed = dict(cdc=dict(version=1, **pin(index)), windowsInventory=dict(**identity, emptyDirectories=[]),
                    windowsUninstaller=pin(b'uninstaller'))
        if guarded:
            feed['windowsCDC'] = {'index': feed.pop('cdc')}
            if fault == 'two indexes':
                feed['cdc'] = feed['windowsCDC']['index']
            if fault == 'bad python pin':
                feed['windowsCDC']['pythonSHA256'] = 'invalid'
        (folder / 'feed.json').write_bytes(json.dumps(feed).encode())
        releases = []
        for rid in ('r1', 'r2'):
            release = dict(releaseId=rid, platform='windows', arch='amd64', updaterProtocol=2)
            for key, name in [('package', 'package.exe'), ('components', 'components.json'),
                              ('installedManifest', 'installed-manifest.json'), ('feed', 'feed.json')]:
                address = base + 'releases/' + rid + '/' + name
                body = (folder / name).read_bytes() if rid == 'r2' else ('old ' + name).encode()
                if rid == 'r1' and key == 'feed':
                    inventory = dict(version=1, targetReleaseId=rid, targetPackageSHA256=release['package']['sha256'],
                                     emptyDirectories=[])
                    body = json.dumps(dict(cdc=dict(version=1, **pin(b'old index')), windowsInventory=inventory,
                                           windowsUninstaller=pin(b'old uninstaller'))).encode()
                release[key] = dict(url=address, **pin(body))
                if rid == 'r1':
                    f.remote[address] = body
            release['package']['unpackedBytes'] = 1024
            releases.append(release)
        source = releases[0]['feed']['url']
        if fault == 'missing feed':
            del f.remote[source]
        if fault == 'damaged feed':
            f.remote[source] = fixture['damaged'](f.remote[source])
        previous = b'{"keyId":"fixture","v":1}'
        f.remote[f.config['policyURL']] = previous
        f.policy_path.write_bytes(b'{"keyId":"fixture","v":2}')
        old = dict(policySequence=1, releases=releases[:1], edges=[])
        new = dict(policySequence=2, releases=releases, edges=[dict(sourceReleaseId='r1', targetReleaseId='r2')])
        f.validate = lambda raw: old if raw == previous else new

        def publish():
            f.publish(release_metadata=True, expected_policy_sha256=sha(previous))

        if fault == 'valid':
            publish()
            self.assertIn(('upload', 'updates/stable.json'), f.events)
        else:
            with self.assertRaises(ValueError):
                publish()
            self.assertFalse(any(kind == 'upload' for kind, _ in f.events))
        self.assertNotIn(('fetch', releases[0]['package']['url']), f.events)
        if fault in ('two indexes', 'bad python pin'):
            return  # Local rejection may precede either remote read.
        self.assertIn(('fetch', source), f.events)
        if 'feed' not in fault:
            self.assertEqual(f.events.count(('fetch', url)), 1)
