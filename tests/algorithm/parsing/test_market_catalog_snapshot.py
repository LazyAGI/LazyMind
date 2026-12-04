import importlib.util
import stat
from pathlib import Path
from zipfile import ZipFile, ZipInfo

import pytest


spec = importlib.util.spec_from_file_location(
    'prepare_market_catalog_prebuilt', Path(__file__).parents[3] / 'scripts/prepare_market_catalog_prebuilt.py',
)
prepare = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prepare)


def test_catalog_zip_preserves_unicode_paths_and_counts_shared_parents_once(tmp_path, monkeypatch):
    monkeypatch.setattr(prepare, '_MAX_ARCHIVE_MEMBERS', 4)
    archive = tmp_path / 'catalog.zip'
    folder = 'café/通知'
    with ZipFile(archive, 'w') as bundle:
        bundle.writestr(f'{folder}/reading.md', '# Weekend reading\n\nThe session starts at 14:30.\n')
        bundle.writestr(f'{folder}/hours.md', '# Opening hours\n\nWe close at 17:00.\n')
        bundle.writestr('café/', '')
    snapshot = tmp_path / 'snapshot'
    prepare.extract_snapshot(archive, snapshot)
    assert '14:30' in (snapshot / folder / 'reading.md').read_text()
    assert '17:00' in (snapshot / folder / 'hours.md').read_text()
    assert {path.relative_to(snapshot).as_posix() for path in snapshot.rglob('*.md')} == {
        f'{folder}/reading.md', f'{folder}/hours.md',
    }


@pytest.mark.parametrize('unsafe', [
    'traversal', 'symlink', 'duplicate', 'directory_alias', 'unicode_directory_alias',
    'members', 'implicit_directories', 'file_directory_conflict', 'over_limit',
])
def test_catalog_zip_rejects_invalid_snapshot(tmp_path, monkeypatch, unsafe):
    archive = tmp_path / 'catalog.zip'
    with ZipFile(archive, 'w') as bundle:
        if unsafe == 'traversal':
            bundle.writestr('../escaped.md', 'must stay inside the snapshot')
        elif unsafe == 'symlink':
            link = ZipInfo('note.md')
            link.create_system = 3
            link.external_attr = (stat.S_IFLNK | 0o777) << 16
            bundle.writestr(link, '../escaped.md')
        elif unsafe == 'duplicate':
            bundle.writestr('note.md', 'first')
            bundle.writestr('NOTE.md', 'second')
        elif unsafe == 'directory_alias':
            bundle.writestr('Docs/one.md', 'first')
            bundle.writestr('docs/two.md', 'second')
        elif unsafe == 'unicode_directory_alias':
            bundle.writestr('docs/caf\N{LATIN SMALL LETTER E WITH ACUTE}/one.md', 'first')
            bundle.writestr('docs/cafe\N{COMBINING ACUTE ACCENT}/two.md', 'second')
        elif unsafe == 'members':
            monkeypatch.setattr(prepare, '_MAX_ARCHIVE_MEMBERS', 1)
            bundle.writestr('first/', '')
            bundle.writestr('second/', '')
        elif unsafe == 'implicit_directories':
            monkeypatch.setattr(prepare, '_MAX_ARCHIVE_MEMBERS', 2)
            bundle.writestr('docs/nested/deep/only.md', 'one file with three implicit directories')
        elif unsafe == 'file_directory_conflict':
            bundle.writestr('docs/one.md', 'requires docs to be a directory')
            bundle.writestr('docs', 'this cannot also be a file')
        else:
            monkeypatch.setattr(prepare, '_SNAPSHOT_LIMIT', 2)
            bundle.writestr('note.md', 'larger than 2 bytes')
    with pytest.raises((ValueError, RuntimeError)):
        prepare.extract_snapshot(archive, tmp_path / 'snapshot')
    assert not (tmp_path / 'escaped.md').exists()
    assert not (tmp_path / 'snapshot').exists()
