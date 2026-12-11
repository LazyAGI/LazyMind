"""Verify both component archives against the catalog and signing identity in the mounted DMG."""
import argparse
from contextlib import redirect_stdout
import hashlib
import json
from pathlib import Path
import runpy
import sys
import tempfile

verify = runpy.run_path(str(Path(__file__).with_name('verify-python-components.py')))


def verified_macos_catalog(runtime, directory, signing_mode):
    raw = (runtime / 'config/python-components.json').read_bytes()
    verify['require'](raw == (directory / 'python-components.json').read_bytes(), 'DMG and publication catalogs differ')
    entries = json.loads(raw)['components']
    verify['require']('rag' in entries and entries.keys() <= {'rag', 'cluster'}, 'Invalid component list')
    with tempfile.TemporaryDirectory() as temp:
        for name, entry in entries.items():
            verify['require'](entry['id'] == name and entry['platform'] == 'darwin' and
                              Path(entry['filename']).name == entry['filename'], 'Invalid macOS component')
            archive = directory / entry['filename']
            verify['check_archive'](archive, entry)
            overlay = verify['extract_bundle'](archive, Path(temp) / name, entry)
            verify['verify_component_signature'](overlay, runtime / 'deps/python/algorithm/bin/python', entry, signing_mode)
    return hashlib.sha256(raw).hexdigest()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--runtime', type=Path, required=True)
    parser.add_argument('--directory', type=Path, required=True)
    parser.add_argument('--signing-mode', choices=('adhoc', 'developer-id'), required=True)
    with redirect_stdout(sys.stderr):
        digest = verified_macos_catalog(**vars(parser.parse_args()))
    print(digest)
