import gzip
import json

import pytest
from pypdf import PdfWriter
from pypdf.generic import DecodedStreamObject, DictionaryObject, NameObject

from lazymind.parsing.service import prebuilt_catalog


def _write_pdf(path, with_text):
    writer = PdfWriter()
    page = writer.add_blank_page(width=100, height=100)
    if with_text:
        font = DictionaryObject({NameObject('/Type'): NameObject('/Font'),
                                 NameObject('/Subtype'): NameObject('/Type1'),
                                 NameObject('/BaseFont'): NameObject('/Helvetica')})
        page[NameObject('/Resources')] = DictionaryObject({
            NameObject('/Font'): DictionaryObject({NameObject('/F1'): font}),
        })
        stream = DecodedStreamObject()
        stream.set_data(b'BT /F1 12 Tf 10 20 Td (PDF reader count is four.) Tj ET')
        page[NameObject('/Contents')] = writer._add_object(stream)
    writer.write(path)


def _release(batch):
    pointer = json.loads((batch / 'latest.json').read_bytes())
    manifest = batch / pointer['manifest_path']
    return manifest, {doc['id']: doc for doc in json.loads(manifest.read_bytes())['documents']}


def _build(source, manifest, batch, previous=None):
    return prebuilt_catalog.build_catalog_package(
        source, manifest, batch, item_id='catalog-fixture', source_revision=batch.name, previous_manifest=previous,
    )


def test_catalog_documents_use_stable_identity_and_real_text_slices(tmp_path):
    source = tmp_path / 'source'
    source.mkdir()
    files = {
        'first.md': ('# Reading room\nOpen from noon to dusk.\n', 'Open from noon'),
        'rules.txt': ('Reference books stay on the shelf.\n', 'Reference books stay'),
        'inventory.csv': ('item,count\nlamps,3\n', 'lamps,3'),
        'schedule.json': ('{"slot": "morning reading"}', 'morning reading'),
        'reference.html': ('<p>Catalog notes are public.</p><script>exclude-this-script</script>', 'Catalog notes'),
        'parquet-row.md': ('# Archive notice\nThe records start on Monday.\n', 'records start on Monday'),
    }
    for name, (content, _) in files.items():
        (source / name).write_text(content, encoding='utf-8')
    _write_pdf(source / 'reference.pdf', with_text=True)
    documents = [{'path': name, 'source_path': 'edition/' + name, 'title': 'Shelf/' + name} for name in files]
    documents[-1]['source_path'] = 'tables/archive.parquet'
    documents.append({'path': 'reference.pdf', 'source_path': 'edition/reference.pdf', 'title': 'Reference copy.pdf'})
    manifest = tmp_path / 'adapter.json'
    manifest.write_text(json.dumps({'documents': documents}), encoding='utf-8')

    v1 = tmp_path / 'v1'
    assert _build(source, manifest, v1)
    baseline, entries = _release(v1)
    assert set(entries) == {doc['path'] for doc in documents}
    assert entries['first.md']['title'] == 'first'
    assert entries['reference.pdf']['title'] == 'Reference copy'
    assert entries['parquet-row.md']['source_path'] == 'tables/archive.parquet'
    expected = {name: marker for name, (_, marker) in files.items()} | {'reference.pdf': 'PDF reader count is four.'}
    for name, entry in entries.items():
        payload = gzip.decompress((v1 / entry['object_path']).read_bytes())
        nodes = [json.loads(line) for line in payload.splitlines()]
        assert any(expected[name] in node['text'] for node in nodes)
        assert {node['group'] for node in nodes} == {'__lazyllm_root__', 'block', 'line'}
        assert {node['metadata']['source_path'] for node in nodes} == {entry['source_path']}
        assert b'exclude-this-script' not in payload and all('embedding' not in node for node in nodes)

    reversed_manifest = {'documents': list(reversed(documents))}
    unchanged = tmp_path / 'unchanged'
    assert not _build(source, reversed_manifest, unchanged, baseline)
    assert not unchanged.exists()

    (source / 'rules.txt').write_text('Reference books move to the desk.\n', encoding='utf-8')
    v2 = tmp_path / 'v2'
    assert _build(source, reversed_manifest, v2, baseline)
    second_manifest, updated = _release(v2)
    assert set(updated) == set(entries)
    assert all(updated[name] == entries[name] for name in entries if name != 'rules.txt')
    assert list((v2 / 'objects').iterdir()) == [v2 / updated['rules.txt']['object_path']]
    assert b'move to the desk' in gzip.decompress((v2 / updated['rules.txt']['object_path']).read_bytes())

    # A source adapter can strip front matter after extracting its display title.
    # Core applies changed objects, so a pure title change must update its object.
    documents[0]['title'] = 'Listing for the weekend'
    v3 = tmp_path / 'v3'
    assert _build(source, {'documents': documents}, v3, second_manifest)
    _, renamed = _release(v3)
    first = renamed['first.md']
    assert first['title'] == 'Listing for the weekend'
    assert first['source_sha256'] == updated['first.md']['source_sha256']
    assert first['object_sha256'] != updated['first.md']['object_sha256']
    assert list((v3 / 'objects').iterdir()) == [v3 / first['object_path']]


@pytest.mark.parametrize(('name', 'content', 'error'), [
    ('../outside.md', None, 'relative path'),
    ('script.zip', b'not an extracted document', 'unsupported'),
    ('empty.txt', b'\n  ', 'no text'),
    ('broken.json', b'{"item":', 'JSON'),
    ('nonstandard.json', b'{"quantity": NaN}', 'JSON'),
    ('huge.md', b'x' * 65, 'size limit'),
    ('scan.pdf', None, 'no text'),
])
def test_catalog_rejects_invalid_document_before_creating_batch(name, content, error, tmp_path, monkeypatch):
    source = tmp_path / 'source'
    source.mkdir()
    (tmp_path / 'outside.md').write_text('This outside file must not be read.', encoding='utf-8')
    if content is not None:
        (source / name).write_bytes(content)
    elif name == 'scan.pdf':
        _write_pdf(source / name, with_text=False)
    if name == 'huge.md':
        monkeypatch.setattr(prebuilt_catalog, '_DOCUMENT_LIMIT', 64)
    (source / 'valid.md').write_text('# Valid\nThis entry cannot publish on its own.\n', encoding='utf-8')
    manifest = {'documents': [{'path': 'valid.md', 'source_path': 'valid.md', 'title': 'Valid'},
                              {'path': name, 'source_path': 'origin/' + name, 'title': 'Fixture'}]}
    batch = tmp_path / 'batch'

    with pytest.raises(ValueError, match=error):
        _build(source, manifest, batch)
    assert not batch.exists()


def test_catalog_rejects_symlinked_source_directory_and_missing_or_duplicate_entries(tmp_path):
    source = tmp_path / 'source'
    source.mkdir()
    external = tmp_path / 'external'
    external.mkdir()
    (external / 'notes.md').write_text('# Private notes\nThis file is outside the source.\n', encoding='utf-8')
    (source / 'linked').symlink_to(external, target_is_directory=True)
    document = {'path': 'linked/notes.md', 'source_path': 'notes.md', 'title': 'Notes'}
    batch = tmp_path / 'batch'

    with pytest.raises(ValueError, match='symlink'):
        _build(source, {'documents': [document]}, batch)
    for entries in ([], [document, document]):
        with pytest.raises(ValueError, match='documents|duplicate'):
            _build(source, {'documents': entries}, batch)
    assert not batch.exists()
